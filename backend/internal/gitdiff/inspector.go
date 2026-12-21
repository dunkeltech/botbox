// SPDX-License-Identifier: AGPL-3.0-only

package gitdiff

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/google/uuid"
)

// DiscoverRepos finds Git repositories inside /home/bot (bounded depth and count)
// and collects branch, commit, and dirty-file counts for each.
func DiscoverRepos(ctx context.Context, exec ExecRunner, envID compute.EnvID) ([]RepoSummary, error) {
	return discoverRepos(ctx, exec, envID, false)
}

// DiscoverReposWithBranches finds Git repositories inside /home/bot and also
// populates available local and remote-tracking branch names for each repository.
func DiscoverReposWithBranches(ctx context.Context, exec ExecRunner, envID compute.EnvID) ([]RepoSummary, error) {
	return discoverRepos(ctx, exec, envID, true)
}

func discoverRepoPaths(ctx context.Context, exec ExecRunner, envID compute.EnvID) ([]string, error) {
	if exec == nil || envID == "" {
		return nil, compute.ErrEnvironmentNotRunning
	}
	cmd := []string{
		"find", ".", "-maxdepth", "4",
		"(",
		"-name", "node_modules", "-o",
		"-name", ".cache", "-o",
		"-name", ".local", "-o",
		"-name", ".npm", "-o",
		"-name", ".cargo", "-o",
		"-name", ".venv", "-o",
		"-name", ".nix-profile",
		")", "-prune", "-o",
		"-name", ".git", "-print",
	}
	res, err := runExec(ctx, exec, envID, SandboxHomeDir, cmd)
	if err != nil && strings.TrimSpace(res.Stdout) == "" {
		return nil, err
	}

	seen := make(map[string]struct{})
	repoPaths := make([]string, 0)
	for _, rawLine := range strings.Split(res.Stdout, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		repoPath := mapFoundGitDirToRepoPath(line)
		valid, valErr := ValidateRepoPath(repoPath)
		if valErr != nil {
			continue
		}
		if _, ok := seen[valid]; ok {
			continue
		}
		seen[valid] = struct{}{}
		repoPaths = append(repoPaths, valid)
		if len(repoPaths) >= MaxRepos {
			break
		}
	}
	sort.Strings(repoPaths)
	return repoPaths, nil
}

func discoverRepos(ctx context.Context, exec ExecRunner, envID compute.EnvID, includeBranches bool) ([]RepoSummary, error) {
	repoPaths, err := discoverRepoPaths(ctx, exec, envID)
	if err != nil {
		return nil, err
	}

	repos := make([]RepoSummary, 0, len(repoPaths))
	for _, repoPath := range repoPaths {
		branch, headSHA := readHeadInfo(ctx, exec, envID, repoPath)
		entries, statusErr := readStatusEntries(ctx, exec, envID, repoPath)
		if statusErr != nil && branch == "" && headSHA == "" {
			continue
		}
		dirty := 0
		untracked := 0
		for _, entry := range entries {
			if entry.Code == "??" {
				untracked++
			} else {
				dirty++
			}
		}
		var branches []string
		if includeBranches {
			branches, _ = ListBranches(ctx, exec, envID, repoPath)
		}
		if branches == nil {
			branches = []string{}
		}
		repos = append(repos, RepoSummary{
			Path:           repoPath,
			Name:           RepoDisplayName(repoPath),
			Branch:         branch,
			HeadSHA:        headSHA,
			DirtyFiles:     dirty,
			UntrackedFiles: untracked,
			Branches:       branches,
		})
	}
	return repos, nil
}

// ListBranches returns bounded local and remote-tracking branch refs in repoPath,
// ordered with local branches first followed by remote-tracking branches.
func ListBranches(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath string) ([]string, error) {
	validRepo, err := ValidateRepoPath(repoPath)
	if err != nil {
		return nil, err
	}
	res, err := runGit(ctx, exec, envID, validRepo,
		"for-each-ref", "--format=%(refname)", "--sort=-committerdate", "refs/heads", "refs/remotes",
	)
	if err != nil {
		return nil, err
	}
	localBranches := make([]string, 0)
	remoteBranches := make([]string, 0)
	for _, rawLine := range strings.Split(res.Stdout, "\n") {
		line := strings.TrimSpace(rawLine)
		switch {
		case strings.HasPrefix(line, "refs/heads/"):
			name := strings.TrimPrefix(line, "refs/heads/")
			if valid, valErr := ValidateGitRef(name); valErr == nil {
				localBranches = append(localBranches, valid)
			}
		case strings.HasPrefix(line, "refs/remotes/"):
			name := strings.TrimPrefix(line, "refs/remotes/")
			if name == "HEAD" || strings.HasSuffix(name, "/HEAD") {
				continue
			}
			if valid, valErr := ValidateGitRef(name); valErr == nil {
				remoteBranches = append(remoteBranches, valid)
			}
		}
	}
	seen := make(map[string]struct{}, len(localBranches)+len(remoteBranches))
	out := make([]string, 0, len(localBranches)+len(remoteBranches))
	for _, name := range append(localBranches, remoteBranches...) {
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
		if len(out) >= MaxBranchesPerRepo {
			break
		}
	}
	return out, nil
}

// CaptureBaseline records pre-turn repository heads and dirty/untracked object hashes
// in a single pass per repository. Any failure fails closed with Captured=false so
// post-turn capture never mistakes a pre-existing repository for a newly created one.
func CaptureBaseline(ctx context.Context, exec ExecRunner, envID compute.EnvID) (Baseline, error) {
	repoPaths, err := discoverRepoPaths(ctx, exec, envID)
	if err != nil {
		return Baseline{}, err
	}
	out := Baseline{Repos: make(map[string]RepoBaseline, len(repoPaths))}
	for _, repoPath := range repoPaths {
		if err := ctx.Err(); err != nil {
			return Baseline{}, err
		}
		branch, headSHA := readHeadInfo(ctx, exec, envID, repoPath)
		if err := ctx.Err(); err != nil {
			return Baseline{}, err
		}
		entries, statusErr := readStatusEntries(ctx, exec, envID, repoPath)
		if statusErr != nil {
			return Baseline{}, statusErr
		}
		state := make(map[string]string, len(entries))
		for i, entry := range entries {
			if i >= MaxFilesPerSnapshot {
				break
			}
			// git status -uall emits a trailing slash only for untracked nested
			// git repositories, which discoverRepoPaths tracks independently.
			if entry.Code == "??" && strings.HasSuffix(entry.Path, "/") {
				continue
			}
			validPath, valErr := ValidateRelativeFilePath(entry.Path)
			if valErr != nil {
				continue
			}
			state[validPath] = hashEntryState(ctx, exec, envID, repoPath, entry.Code, validPath)
		}
		out.Repos[repoPath] = RepoBaseline{
			RepoPath:   repoPath,
			HeadSHA:    headSHA,
			Branch:     branch,
			EntryState: state,
		}
	}
	out.Captured = true
	return out, nil
}

// CaptureTurnSnapshots compares the current sandbox repositories against baseline
// and returns one bounded, secret-redacted snapshot per repository modified during the turn.
// An uncaptured baseline returns no snapshots so pre-existing dirty repos are never emitted.
func CaptureTurnSnapshots(ctx context.Context, exec ExecRunner, envID compute.EnvID, baseline Baseline, secretValues []string) ([]TurnSnapshot, error) {
	if !baseline.Captured {
		return nil, nil
	}
	repos, err := DiscoverRepos(ctx, exec, envID)
	if err != nil {
		return nil, err
	}
	snapshots := make([]TurnSnapshot, 0)
	for _, repo := range repos {
		before, existed := baseline.Repos[repo.Path]
		var res *ChangesResult
		var capErr error
		switch {
		case existed && before.HeadSHA != "" && repo.HeadSHA != "" && repo.HeadSHA != before.HeadSHA:
			// Capture commits created during the turn plus any remaining uncommitted edits.
			res, capErr = inspectDiffAgainstRef(ctx, exec, envID, repo.Path, before.HeadSHA, "", "", secretValues, &before.EntryState)
		case existed:
			res, capErr = inspectIncrementalSinceBaseline(ctx, exec, envID, repo.Path, before, secretValues)
		default:
			// Newly initialized or cloned repos only emit a snapshot when dirty/untracked work exists
			// so a clean `git clone` does not flood chat with thousands of upstream files.
			if repo.DirtyFiles > 0 || repo.UntrackedFiles > 0 {
				res, capErr = InspectWorkingTree(ctx, exec, envID, repo.Path, "", secretValues)
			}
		}
		if capErr != nil || res == nil || (res.FilesChanged == 0 && len(res.UntrackedFiles) == 0) {
			continue
		}
		baseSHA := ""
		if existed {
			baseSHA = before.HeadSHA
		}
		snapshots = append(snapshots, TurnSnapshot{
			ID:             uuid.New(),
			RepoPath:       res.RepoPath,
			RepoName:       res.RepoName,
			Branch:         res.Branch,
			HeadSHA:        res.HeadSHA,
			BaseSHA:        baseSHA,
			FilesChanged:   res.FilesChanged,
			Additions:      res.Additions,
			Deletions:      res.Deletions,
			Files:          res.Files,
			UntrackedFiles: res.UntrackedFiles,
			DiffText:       res.DiffText,
			Truncated:      res.Truncated,
		})
	}
	return snapshots, nil
}

// InspectWorkingTree returns uncommitted staged, unstaged, and untracked changes for repoPath.
func InspectWorkingTree(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath, fileFilter string, secretValues []string) (*ChangesResult, error) {
	validRepo, err := ValidateRepoPath(repoPath)
	if err != nil {
		return nil, err
	}
	validFilter, err := validateOptionalFilter(fileFilter)
	if err != nil {
		return nil, err
	}
	_, headSHA := readHeadInfo(ctx, exec, envID, validRepo)
	ref := "HEAD"
	if headSHA == "" {
		ref = ""
	}
	return inspectDiffAgainstRef(ctx, exec, envID, validRepo, ref, "", validFilter, secretValues, nil)
}

// InspectBranchDiff compares the current repository state against baseRef
// (or the auto-resolved default base branch when baseRef is empty).
func InspectBranchDiff(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath, baseRef, fileFilter string, secretValues []string) (*ChangesResult, error) {
	validRepo, err := ValidateRepoPath(repoPath)
	if err != nil {
		return nil, err
	}
	validFilter, err := validateOptionalFilter(fileFilter)
	if err != nil {
		return nil, err
	}

	var resolvedBaseRef string
	var mergeBase string
	if strings.TrimSpace(baseRef) != "" {
		validRef, refErr := ValidateGitRef(baseRef)
		if refErr != nil {
			return nil, refErr
		}
		revRes, revErr := runGit(ctx, exec, envID, validRepo, "rev-parse", "--verify", "--quiet", validRef+"^{commit}")
		if revErr != nil || strings.TrimSpace(revRes.Stdout) == "" {
			return nil, ErrBaseRefNotFound
		}
		resolvedBaseRef = validRef
		mergeBase = resolveCommitAgainstBase(ctx, exec, envID, validRepo, validRef, strings.TrimSpace(revRes.Stdout))
	} else {
		resolvedBaseRef, mergeBase = resolveBaseRef(ctx, exec, envID, validRepo)
	}

	branches, _ := ListBranches(ctx, exec, envID, validRepo)
	if mergeBase == "" {
		res, diffErr := inspectDiffAgainstRef(ctx, exec, envID, validRepo, "HEAD", "", validFilter, secretValues, nil)
		if diffErr != nil {
			return nil, diffErr
		}
		res.AvailableBaseRefs = branches
		return res, nil
	}
	res, err := inspectDiffAgainstRef(ctx, exec, envID, validRepo, mergeBase, "", validFilter, secretValues, nil)
	if err != nil {
		return nil, err
	}
	res.BaseRef = resolvedBaseRef
	res.BaseSHA = mergeBase
	res.AvailableBaseRefs = branches
	return res, nil
}

func inspectIncrementalSinceBaseline(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath string, before RepoBaseline, secretValues []string) (*ChangesResult, error) {
	entries, err := readStatusEntries(ctx, exec, envID, repoPath)
	if err != nil {
		return nil, err
	}
	changedTracked := make([]string, 0)
	changedUntracked := make([]string, 0)
	for _, entry := range entries {
		// git status -uall emits a trailing slash only for untracked nested
		// git repositories, which discoverRepoPaths tracks independently.
		if entry.Code == "??" && strings.HasSuffix(entry.Path, "/") {
			continue
		}
		validPath, valErr := ValidateRelativeFilePath(entry.Path)
		if valErr != nil {
			continue
		}
		currState := hashEntryState(ctx, exec, envID, repoPath, entry.Code, validPath)
		prevState, hadPrev := before.EntryState[validPath]
		if hadPrev && prevState == currState {
			continue
		}
		if entry.Code == "??" {
			changedUntracked = append(changedUntracked, validPath)
		} else {
			changedTracked = append(changedTracked, validPath)
		}
	}
	// If a previously dirty file was committed/reverted without advancing HEAD, ignore.
	if len(changedTracked) == 0 && len(changedUntracked) == 0 {
		return nil, nil
	}
	return buildDiffResult(ctx, exec, envID, repoPath, before.HeadSHA, "", changedTracked, changedUntracked, false, secretValues)
}

func inspectDiffAgainstRef(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath, ref, _ string, fileFilter string, secretValues []string, baselineUntracked *map[string]string) (*ChangesResult, error) {
	entries, err := readStatusEntries(ctx, exec, envID, repoPath)
	if err != nil {
		return nil, err
	}
	untracked := make([]string, 0)
	for _, entry := range entries {
		if entry.Code != "??" || strings.HasSuffix(entry.Path, "/") {
			continue
		}
		validPath, valErr := ValidateRelativeFilePath(entry.Path)
		if valErr != nil {
			continue
		}
		if fileFilter != "" && validPath != fileFilter {
			continue
		}
		if baselineUntracked != nil {
			currState := hashEntryState(ctx, exec, envID, repoPath, entry.Code, validPath)
			if prev, ok := (*baselineUntracked)[validPath]; ok && prev == currState {
				continue
			}
		}
		untracked = append(untracked, validPath)
	}
	var trackedFilter []string
	if fileFilter != "" {
		trackedFilter = []string{fileFilter}
	}
	return buildDiffResult(ctx, exec, envID, repoPath, ref, fileFilter, trackedFilter, untracked, true, secretValues)
}

func buildDiffResult(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath, ref, fileFilter string, trackedPaths, untrackedPaths []string, diffAllTracked bool, secretValues []string) (*ChangesResult, error) {
	branch, headSHA := readHeadInfo(ctx, exec, envID, repoPath)
	summaries := make([]FileSummary, 0)
	sections := make([]diffSection, 0)
	truncated := false

	shouldDiffTracked := len(trackedPaths) > 0 || (diffAllTracked && (fileFilter != "" || len(untrackedPaths) == 0 || trackedFilterEmpty(trackedPaths, untrackedPaths)))
	if ref != "" && shouldDiffTracked {
		trackedFiles, trackedSections, trackedTrunc, err := readTrackedDiff(ctx, exec, envID, repoPath, ref, trackedPaths)
		if err != nil {
			return nil, err
		}
		summaries = append(summaries, trackedFiles...)
		sections = append(sections, trackedSections...)
		if trackedTrunc {
			truncated = true
		}
	} else if ref == "" && (diffAllTracked || len(trackedPaths) > 0) {
		// Unborn repo (0 commits): read staged changes via --cached.
		trackedFiles, trackedSections, trackedTrunc, err := readTrackedDiff(ctx, exec, envID, repoPath, "--cached", trackedPaths)
		if err == nil {
			summaries = append(summaries, trackedFiles...)
			sections = append(sections, trackedSections...)
			if trackedTrunc {
				truncated = true
			}
		}
	}

	seenPaths := make(map[string]bool, len(summaries))
	for _, f := range summaries {
		seenPaths[f.Path] = true
	}

	untrackedOut := make([]string, 0, len(untrackedPaths))
	for _, uPath := range untrackedPaths {
		untrackedOut = append(untrackedOut, uPath)
		if seenPaths[uPath] {
			continue
		}
		if len(summaries) >= MaxFilesPerSnapshot {
			truncated = true
			continue
		}
		summary, sec := buildUntrackedFileDiff(ctx, exec, envID, repoPath, uPath)
		summaries = append(summaries, summary)
		if sec.Text != "" {
			sections = append(sections, sec)
		}
		seenPaths[uPath] = true
	}

	if fileFilter != "" {
		filtered := make([]FileSummary, 0, 1)
		for _, f := range summaries {
			if path.Clean(f.Path) == fileFilter {
				filtered = append(filtered, f)
			}
		}
		summaries = filtered
		filteredSecs := make([]diffSection, 0, 1)
		for _, sec := range sections {
			if path.Clean(sec.Path) == fileFilter {
				filteredSecs = append(filteredSecs, sec)
			}
		}
		sections = filteredSecs
	}

	if len(summaries) > MaxFilesPerSnapshot {
		summaries = summaries[:MaxFilesPerSnapshot]
		truncated = true
	}

	diffText, sizeTruncated := boundDiffSections(sections, summaries)
	if sizeTruncated {
		truncated = true
	}

	totalAdd, totalDel := 0, 0
	for _, f := range summaries {
		totalAdd += f.Additions
		totalDel += f.Deletions
	}

	res := &ChangesResult{
		RepoPath:       repoPath,
		RepoName:       RepoDisplayName(repoPath),
		Branch:         branch,
		HeadSHA:        headSHA,
		FilesChanged:   len(summaries),
		Additions:      totalAdd,
		Deletions:      totalDel,
		Files:          summaries,
		UntrackedFiles: untrackedOut,
		DiffText:       diffText,
		Truncated:      truncated,
		CapturedAt:     time.Now().UTC(),
	}
	RedactChanges(res, secretValues)
	return res, nil
}

func trackedFilterEmpty(trackedPaths, untrackedPaths []string) bool {
	return len(trackedPaths) == 0 && len(untrackedPaths) > 0
}

func readTrackedDiff(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath, ref string, paths []string) ([]FileSummary, []diffSection, bool, error) {
	statusArgs := []string{"diff", "--no-ext-diff", "--no-color", "--name-status", "-z", ref}
	numstatArgs := []string{"diff", "--no-ext-diff", "--no-color", "--numstat", "-z", ref}
	diffArgs := []string{"diff", "--no-ext-diff", "--no-color", "-U3", ref}
	if len(paths) > 0 {
		statusArgs = append(statusArgs, "--")
		statusArgs = append(statusArgs, paths...)
		numstatArgs = append(numstatArgs, "--")
		numstatArgs = append(numstatArgs, paths...)
		diffArgs = append(diffArgs, "--")
		diffArgs = append(diffArgs, paths...)
	}

	statusRes, err := runGit(ctx, exec, envID, repoPath, statusArgs...)
	if err != nil {
		return nil, nil, false, err
	}
	nameEntries := parseNameStatusZ(statusRes.Stdout)
	if len(nameEntries) == 0 {
		return nil, nil, false, nil
	}

	numstatRes, err := runGit(ctx, exec, envID, repoPath, numstatArgs...)
	if err != nil {
		return nil, nil, false, err
	}
	numEntries := parseNumstatZ(numstatRes.Stdout)
	numByPath := make(map[string]numstatEntry, len(numEntries))
	for _, n := range numEntries {
		numByPath[path.Clean(n.Path)] = n
	}

	truncated := false
	if len(nameEntries) > MaxFilesPerSnapshot {
		nameEntries = nameEntries[:MaxFilesPerSnapshot]
		truncated = true
	}

	// Re-run unified diff bounded to selected paths if truncated so large diffs stay fast.
	if truncated && len(paths) == 0 {
		boundedPaths := make([]string, 0, len(nameEntries))
		for _, ne := range nameEntries {
			boundedPaths = append(boundedPaths, ne.Path)
		}
		diffArgs = append(diffArgs, "--")
		diffArgs = append(diffArgs, boundedPaths...)
	}

	diffRes, err := runGit(ctx, exec, envID, repoPath, diffArgs...)
	if err != nil {
		return nil, nil, false, err
	}

	summaries := make([]FileSummary, 0, len(nameEntries))
	for _, ne := range nameEntries {
		n := numByPath[path.Clean(ne.Path)]
		summaries = append(summaries, FileSummary{
			Path:      ne.Path,
			OldPath:   ne.OldPath,
			Status:    ne.Status,
			Additions: n.Additions,
			Deletions: n.Deletions,
			Binary:    n.Binary,
		})
	}
	sections := SplitDiffByFile(diffRes.Stdout)
	return summaries, sections, truncated, nil
}

func buildUntrackedFileDiff(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath, filePath string) (FileSummary, diffSection) {
	summary := FileSummary{
		Path:   filePath,
		Status: StatusAdded,
	}
	// git diff --no-index returns exit code 1 whenever differences exist, so inspect Stdout directly.
	res, _ := runGitAllowExit1(ctx, exec, envID, repoPath,
		"diff", "--no-index", "--no-ext-diff", "--no-color", "-U3", "--", "/dev/null", filePath,
	)
	raw := res.Stdout
	if strings.TrimSpace(raw) == "" {
		return summary, diffSection{}
	}
	// Normalize --no-index header so SplitDiffByFile and frontend parser see standard relative paths.
	normalized := normalizeNoIndexDiff(raw, filePath)
	adds, dels, binary := countDiffFileLines(normalized)
	summary.Additions = adds
	summary.Deletions = dels
	summary.Binary = binary
	if len(normalized) > MaxUntrackedPreviewBytes {
		normalized = truncateUTF8(normalized, MaxUntrackedPreviewBytes) + "\n... diff truncated ...\n"
		summary.Truncated = true
	}
	return summary, diffSection{Path: filePath, Text: normalized}
}

func normalizeNoIndexDiff(raw, filePath string) string {
	lines := strings.SplitAfter(raw, "\n")
	var sb strings.Builder
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			fmt.Fprintf(&sb, "diff --git a/%s b/%s\n", filePath, filePath)
		case strings.HasPrefix(line, "+++ "):
			fmt.Fprintf(&sb, "+++ b/%s\n", filePath)
		default:
			sb.WriteString(line)
		}
	}
	return sb.String()
}

func resolveCommitAgainstBase(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath, baseRef, fallbackSHA string) string {
	mbRes, mbErr := runGit(ctx, exec, envID, repoPath, "merge-base", baseRef, "HEAD")
	targetSHA := strings.TrimSpace(mbRes.Stdout)
	if mbErr != nil || targetSHA == "" {
		targetSHA = fallbackSHA
	}
	shortRes, shortErr := runGit(ctx, exec, envID, repoPath, "rev-parse", "--short", targetSHA)
	if shortErr == nil && strings.TrimSpace(shortRes.Stdout) != "" {
		return strings.TrimSpace(shortRes.Stdout)
	}
	return targetSHA
}

func resolveBaseRef(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath string) (string, string) {
	candidates := make([]string, 0, 6)
	if symRes, symErr := runGit(ctx, exec, envID, repoPath, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); symErr == nil {
		if symRef, valErr := ValidateGitRef(strings.TrimSpace(symRes.Stdout)); valErr == nil {
			candidates = append(candidates, symRef)
		}
	}
	candidates = append(candidates, "origin/main", "main", "origin/master", "master", "HEAD~1")

	seen := make(map[string]struct{}, len(candidates))
	for _, ref := range candidates {
		if _, dup := seen[ref]; dup {
			continue
		}
		seen[ref] = struct{}{}
		res, err := runGit(ctx, exec, envID, repoPath, "rev-parse", "--verify", "--quiet", ref)
		if err != nil || strings.TrimSpace(res.Stdout) == "" {
			continue
		}
		if ref == "HEAD~1" {
			mbRes, mbErr := runGit(ctx, exec, envID, repoPath, "rev-parse", "--short", ref)
			if mbErr == nil {
				return ref, strings.TrimSpace(mbRes.Stdout)
			}
			continue
		}
		mbRes, mbErr := runGit(ctx, exec, envID, repoPath, "merge-base", ref, "HEAD")
		if mbErr == nil && strings.TrimSpace(mbRes.Stdout) != "" {
			shortRes, _ := runGit(ctx, exec, envID, repoPath, "rev-parse", "--short", strings.TrimSpace(mbRes.Stdout))
			sha := strings.TrimSpace(shortRes.Stdout)
			if sha == "" {
				sha = strings.TrimSpace(mbRes.Stdout)
			}
			return ref, sha
		}
	}
	return "", ""
}

func readHeadInfo(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath string) (branch, headSHA string) {
	bRes, bErr := runGit(ctx, exec, envID, repoPath, "rev-parse", "--abbrev-ref", "HEAD")
	if bErr == nil {
		branch = strings.TrimSpace(bRes.Stdout)
	}
	if branch == "" || branch == "HEAD" {
		symRes, symErr := runGit(ctx, exec, envID, repoPath, "symbolic-ref", "--short", "HEAD")
		if symErr == nil && strings.TrimSpace(symRes.Stdout) != "" {
			branch = strings.TrimSpace(symRes.Stdout)
		}
	}
	shaRes, shaErr := runGit(ctx, exec, envID, repoPath, "rev-parse", "--short", "HEAD")
	if shaErr == nil {
		headSHA = strings.TrimSpace(shaRes.Stdout)
	}
	return branch, headSHA
}

func readStatusEntries(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath string) ([]statusEntry, error) {
	res, err := runGit(ctx, exec, envID, repoPath, "status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return nil, err
	}
	return parsePorcelainZ(res.Stdout), nil
}

func hashEntryState(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath, code, relPath string) string {
	if strings.Contains(code, "D") {
		return code + ":deleted"
	}
	res, err := runGit(ctx, exec, envID, repoPath, "hash-object", "--", relPath)
	if err != nil {
		return code + ":stat"
	}
	return code + ":" + strings.TrimSpace(res.Stdout)
}

func validateOptionalFilter(fileFilter string) (string, error) {
	if strings.TrimSpace(fileFilter) == "" {
		return "", nil
	}
	return ValidateRelativeFilePath(fileFilter)
}

func mapFoundGitDirToRepoPath(found string) string {
	trimmed := strings.TrimSpace(found)
	trimmed = strings.TrimSuffix(trimmed, "/.git")
	if trimmed == "." || trimmed == ".git" || trimmed == SandboxHomeDir {
		return SandboxHomeDir
	}
	trimmed = strings.TrimPrefix(trimmed, "./")
	if strings.HasPrefix(trimmed, "/") {
		return path.Clean(trimmed)
	}
	return path.Clean(SandboxHomeDir + "/" + trimmed)
}

func runGit(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath string, args ...string) (compute.ExecResult, error) {
	res, err := runExec(ctx, exec, envID, SandboxHomeDir, HardenedGitArgs(repoPath, args...))
	if err != nil {
		return res, err
	}
	if res.ExitCode != 0 {
		return res, fmt.Errorf("git %s exited with %d", firstArg(args), res.ExitCode)
	}
	return res, nil
}

func runGitAllowExit1(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath string, args ...string) (compute.ExecResult, error) {
	res, err := runExec(ctx, exec, envID, SandboxHomeDir, HardenedGitArgs(repoPath, args...))
	if err != nil {
		return res, err
	}
	if res.ExitCode != 0 && res.ExitCode != 1 {
		return res, fmt.Errorf("git %s exited with %d", firstArg(args), res.ExitCode)
	}
	return res, nil
}

func runExec(ctx context.Context, exec ExecRunner, envID compute.EnvID, workdir string, cmd []string) (compute.ExecResult, error) {
	if exec == nil || envID == "" {
		return compute.ExecResult{}, compute.ErrEnvironmentNotRunning
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultGitTimeout)
		defer cancel()
	}
	return exec.ExecCommand(ctx, envID, workdir, cmd)
}

// RepoMatchesRemote reports whether repoPath has a Git remote matching the
// given host origin and project path (for example a build line's repository).
func RepoMatchesRemote(ctx context.Context, exec ExecRunner, envID compute.EnvID, repoPath, gitOrigin, projectPath string) bool {
	validRepo, err := ValidateRepoPath(repoPath)
	if err != nil {
		return false
	}
	if res, err := runGit(ctx, exec, envID, validRepo, "remote", "get-url", "origin"); err == nil {
		if RemoteURLMatchesRepo(strings.TrimSpace(res.Stdout), gitOrigin, projectPath) {
			return true
		}
	}
	res, err := runGit(ctx, exec, envID, validRepo, "remote", "-v")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(res.Stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[2] != "(fetch)" {
			continue
		}
		if RemoteURLMatchesRepo(fields[1], gitOrigin, projectPath) {
			return true
		}
	}
	return false
}

// RemoteURLMatchesRepo compares a Git remote URL (HTTPS, HTTP, SSH, or SCP-style)
// against a build line's origin and project path.
func RemoteURLMatchesRepo(remoteURL, gitOrigin, projectPath string) bool {
	wantScheme, wantHost, wantPort, ok := parseOriginHostPort(gitOrigin)
	if !ok {
		return false
	}
	wantPath := normalizeRepoPath(projectPath)
	if wantPath == "" {
		return false
	}
	gotScheme, gotHost, gotPort, gotPath, ok := parseRemoteURL(remoteURL)
	if !ok || !strings.EqualFold(gotHost, wantHost) || !strings.EqualFold(gotPath, wantPath) {
		return false
	}
	if isHTTPScheme(gotScheme) && isHTTPScheme(wantScheme) && gotPort != wantPort {
		return false
	}
	return true
}

func isHTTPScheme(scheme string) bool {
	return scheme == "http" || scheme == "https"
}

func parseOriginHostPort(raw string) (scheme, host, port string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "", "", "", false
	}
	scheme = strings.ToLower(u.Scheme)
	return scheme, u.Hostname(), normalizeDefaultPort(scheme, u.Port()), true
}

func parseRemoteURL(raw string) (scheme, host, port, repoPath string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "", "", false
	}
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil || u.Hostname() == "" {
			return "", "", "", "", false
		}
		scheme = strings.ToLower(u.Scheme)
		return scheme, u.Hostname(), normalizeDefaultPort(scheme, u.Port()), normalizeRepoPath(u.Path), true
	}
	// SCP-style SSH remote: [user@]host:group/project[.git]
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 0 || colon >= len(trimmed)-1 {
		return "", "", "", "", false
	}
	hostPart := trimmed[:colon]
	if at := strings.LastIndexByte(hostPart, '@'); at >= 0 {
		hostPart = hostPart[at+1:]
	}
	if hostPart == "" || strings.ContainsAny(hostPart, "/ \t") {
		return "", "", "", "", false
	}
	return "", hostPart, "", normalizeRepoPath(trimmed[colon+1:]), true
}

func normalizeDefaultPort(scheme, port string) string {
	switch strings.ToLower(scheme) {
	case "https":
		if port == "443" {
			return ""
		}
	case "http":
		if port == "80" {
			return ""
		}
	case "ssh":
		if port == "22" {
			return ""
		}
	}
	return port
}

func normalizeRepoPath(raw string) string {
	p := strings.TrimSpace(raw)
	p = strings.Trim(p, "/")
	p = strings.TrimSuffix(p, ".git")
	p = strings.Trim(p, "/")
	return p
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}
