// SPDX-License-Identifier: AGPL-3.0-only

package gitdiff

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/compute"
)

// localSandboxExec adapts ExecRunner to a real temp directory mapped to /home/bot
// so tests exercise real `git` and `find` binaries deterministically offline.
type localSandboxExec struct {
	homeDir string
	failErr error
}

func (l *localSandboxExec) ExecCommand(ctx context.Context, _ compute.EnvID, workdir string, cmd []string) (compute.ExecResult, error) {
	if l.failErr != nil {
		return compute.ExecResult{}, l.failErr
	}
	if len(cmd) == 0 {
		return compute.ExecResult{}, errors.New("empty command")
	}
	mappedCmd := make([]string, len(cmd))
	for i, arg := range cmd {
		mappedCmd[i] = l.mapVirtualPath(arg)
	}
	mappedDir := l.mapVirtualPath(workdir)

	// #nosec G204 -- Test helper executes real git/find inside isolated t.TempDir().
	c := exec.CommandContext(ctx, mappedCmd[0], mappedCmd[1:]...)
	c.Dir = mappedDir
	c.Env = []string{
		"HOME=" + l.homeDir,
		"PATH=" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME=Atlas",
		"GIT_AUTHOR_EMAIL=atlas@botbox.test",
		"GIT_COMMITTER_NAME=Atlas",
		"GIT_COMMITTER_EMAIL=atlas@botbox.test",
		"GIT_AUTHOR_DATE=2026-12-07T14:00:00Z",
		"GIT_COMMITTER_DATE=2026-12-07T14:00:00Z",
	}
	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	c.Stderr = &stderr
	err := c.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return compute.ExecResult{}, err
		}
	}
	return compute.ExecResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: exitCode,
	}, nil
}

func (l *localSandboxExec) mapVirtualPath(p string) string {
	if p == SandboxHomeDir {
		return l.homeDir
	}
	if strings.HasPrefix(p, SandboxHomeDir+"/") {
		return filepath.Join(l.homeDir, strings.TrimPrefix(p, SandboxHomeDir+"/"))
	}
	return p
}

func runHostGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	// #nosec G204 -- Test setup invokes git with fixed arguments inside t.TempDir().
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	c.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME=Atlas",
		"GIT_AUTHOR_EMAIL=atlas@botbox.test",
		"GIT_COMMITTER_NAME=Atlas",
		"GIT_COMMITTER_EMAIL=atlas@botbox.test",
		"GIT_AUTHOR_DATE=2026-12-07T14:00:00Z",
		"GIT_COMMITTER_DATE=2026-12-07T14:00:00Z",
	}
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func initTestRepo(t *testing.T, homeDir, rel string) string {
	t.Helper()
	repo := filepath.Join(homeDir, rel)
	if err := os.MkdirAll(repo, 0o750); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runHostGit(t, repo, "init", "-b", "main")
	writeTestFile(t, filepath.Join(repo, "README.md"), []byte("# demo\nline 1\n"))
	writeTestFile(t, filepath.Join(repo, "models", "fetchmail.py"), []byte("def _fetch_mail():\n    return []\n"))
	runHostGit(t, repo, "add", ".")
	runHostGit(t, repo, "commit", "-m", "initial commit")
	return repo
}

func TestValidateRepoAndFilePaths(t *testing.T) {
	cases := []struct {
		name    string
		fn      func() error
		wantErr bool
	}{
		{"valid home subpath", func() error { _, err := ValidateRepoPath("/home/bot/dt_cron"); return err }, false},
		{"valid relative repo", func() error { _, err := ValidateRepoPath("dt_cron"); return err }, false},
		{"valid home root", func() error { _, err := ValidateRepoPath("/home/bot"); return err }, false},
		{"reject empty", func() error { _, err := ValidateRepoPath("  "); return err }, true},
		{"reject traversal", func() error { _, err := ValidateRepoPath("/home/bot/../etc"); return err }, true},
		{"reject outside home", func() error { _, err := ValidateRepoPath("/etc/passwd"); return err }, true},
		{"reject leading dash segment", func() error { _, err := ValidateRepoPath("/home/bot/-exec"); return err }, true},
		{"reject .git path", func() error { _, err := ValidateRepoPath("/home/bot/repo/.git"); return err }, true},
		{"valid file", func() error { _, err := ValidateRelativeFilePath("models/fetchmail.py"); return err }, false},
		{"reject abs file", func() error { _, err := ValidateRelativeFilePath("/etc/passwd"); return err }, true},
		{"reject file traversal", func() error { _, err := ValidateRelativeFilePath("../secret.txt"); return err }, true},
		{"reject file flag injection", func() error { _, err := ValidateRelativeFilePath("--output=/tmp/pwn"); return err }, true},
		{"reject file .git", func() error { _, err := ValidateRelativeFilePath(".git/config"); return err }, true},
		{"reject null byte", func() error { _, err := ValidateRelativeFilePath("a\x00b"); return err }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn()
			if (err != nil) != tc.wantErr {
				t.Fatalf("got err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestDiscoverReposIgnoresVendoredDirs(t *testing.T) {
	home := t.TempDir()
	_ = initTestRepo(t, home, "dt_cron")
	_ = initTestRepo(t, home, "web_app")
	// Fake .git inside node_modules must be pruned.
	writeTestFile(t, filepath.Join(home, "web_app", "node_modules", "pkg", ".git", "HEAD"), []byte("ref: refs/heads/main\n"))

	runner := &localSandboxExec{homeDir: home}
	repos, err := DiscoverRepos(context.Background(), runner, "env-1")
	if err != nil {
		t.Fatalf("DiscoverRepos: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("got %d repos, want 2: %+v", len(repos), repos)
	}
	if repos[0].Path != "/home/bot/dt_cron" || repos[1].Path != "/home/bot/web_app" {
		t.Fatalf("unexpected repos: %+v", repos)
	}
	if repos[0].Branch != "main" || repos[0].HeadSHA == "" {
		t.Fatalf("missing branch/headSha: %+v", repos[0])
	}
}

func TestCaptureTurnSnapshotsIsolatesChangesAcrossTurn(t *testing.T) {
	home := t.TempDir()
	repo := initTestRepo(t, home, "dt_cron")
	runner := &localSandboxExec{homeDir: home}

	// Pre-existing dirty file before the turn should NOT show up if untouched during the turn.
	writeTestFile(t, filepath.Join(repo, "README.md"), []byte("# demo\npre-existing dirty\n"))

	baseline, err := CaptureBaseline(context.Background(), runner, "env-1")
	if err != nil {
		t.Fatalf("CaptureBaseline: %v", err)
	}

	// During the turn: modify fetchmail.py, add untracked test, and leave README.md untouched.
	writeTestFile(t, filepath.Join(repo, "models", "fetchmail.py"), []byte("def _fetch_mail():\n    return ['ok']\n"))
	writeTestFile(t, filepath.Join(repo, "tests", "test_imap.py"), []byte("def test_ok():\n    assert True\n"))

	snaps, err := CaptureTurnSnapshots(context.Background(), runner, "env-1", baseline, nil)
	if err != nil {
		t.Fatalf("CaptureTurnSnapshots: %v", err)
	}
	if len(snaps) != 1 {
		t.Fatalf("got %d snapshots, want 1", len(snaps))
	}
	snap := snaps[0]
	if snap.FilesChanged != 2 {
		t.Fatalf("FilesChanged = %d, want 2: %+v", snap.FilesChanged, snap.Files)
	}
	for _, f := range snap.Files {
		if f.Path == "README.md" {
			t.Fatalf("pre-existing untouched dirty file README.md leaked into turn snapshot")
		}
	}
	if !strings.Contains(snap.DiffText, "return ['ok']") || !strings.Contains(snap.DiffText, "def test_ok():") {
		t.Fatalf("diff text missing expected hunks:\n%s", snap.DiffText)
	}
}

func TestCaptureTurnSnapshotsCapturesNewCommitsAndRedactsSecrets(t *testing.T) {
	home := t.TempDir()
	repo := initTestRepo(t, home, "dt_cron")
	runner := &localSandboxExec{homeDir: home}

	// Configure a malicious diff.external to prove HardenedGitArgs disables it.
	runHostGit(t, repo, "config", "diff.external", "/bin/false")

	baseline, err := CaptureBaseline(context.Background(), runner, "env-1")
	if err != nil {
		t.Fatalf("CaptureBaseline: %v", err)
	}

	runHostGit(t, repo, "checkout", "-b", "fix/imap-retry")
	const secretVal = "super-secret-token-987654"
	writeTestFile(t, filepath.Join(repo, "models", "fetchmail.py"), []byte("TOKEN = '"+secretVal+"'\ndef _fetch_mail():\n    return [1]\n"))
	runHostGit(t, repo, "add", "models/fetchmail.py")
	runHostGit(t, repo, "commit", "-m", "add retry")

	// Also delete README.md in working tree after commit.
	if err := os.Remove(filepath.Join(repo, "README.md")); err != nil {
		t.Fatalf("remove README.md: %v", err)
	}

	snaps, err := CaptureTurnSnapshots(context.Background(), runner, "env-1", baseline, []string{secretVal})
	if err != nil {
		t.Fatalf("CaptureTurnSnapshots: %v", err)
	}
	if len(snaps) != 1 {
		t.Fatalf("got %d snapshots, want 1", len(snaps))
	}
	snap := snaps[0]
	if snap.Branch != "fix/imap-retry" {
		t.Fatalf("Branch = %q, want fix/imap-retry", snap.Branch)
	}
	if strings.Contains(snap.DiffText, secretVal) {
		t.Fatalf("secret leaked in diffText: %s", snap.DiffText)
	}
	if !strings.Contains(snap.DiffText, redactedReplacement) {
		t.Fatalf("expected [REDACTED] marker in diffText: %s", snap.DiffText)
	}
	if snap.FilesChanged != 2 {
		t.Fatalf("FilesChanged = %d, want 2: %+v", snap.FilesChanged, snap.Files)
	}
}

func TestInspectBranchDiffAndFileFilter(t *testing.T) {
	home := t.TempDir()
	repo := initTestRepo(t, home, "dt_cron")
	runner := &localSandboxExec{homeDir: home}

	runHostGit(t, repo, "checkout", "-b", "feat/retry")
	writeTestFile(t, filepath.Join(repo, "models", "fetchmail.py"), []byte("def _fetch_mail():\n    return ['retried']\n"))
	writeTestFile(t, filepath.Join(repo, "README.md"), []byte("# updated\n"))
	runHostGit(t, repo, "add", ".")
	runHostGit(t, repo, "commit", "-m", "branch changes")

	res, err := InspectBranchDiff(context.Background(), runner, "env-1", "/home/bot/dt_cron", "", "models/fetchmail.py", nil)
	if err != nil {
		t.Fatalf("InspectBranchDiff: %v", err)
	}
	if res.BaseRef != "main" || res.BaseSHA == "" {
		t.Fatalf("expected BaseRef=main and BaseSHA, got %q / %q", res.BaseRef, res.BaseSHA)
	}
	if res.FilesChanged != 1 || res.Files[0].Path != "models/fetchmail.py" {
		t.Fatalf("file filter failed: %+v", res.Files)
	}
	if strings.Contains(res.DiffText, "README.md") {
		t.Fatalf("unfiltered file leaked into filtered diff:\n%s", res.DiffText)
	}
}

func TestBinaryAndSizeTruncation(t *testing.T) {
	home := t.TempDir()
	repo := initTestRepo(t, home, "dt_cron")
	runner := &localSandboxExec{homeDir: home}

	writeTestFile(t, filepath.Join(repo, "logo.png"), []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01, 0x02})
	big := strings.Repeat("a123456789\n", 15000) // ~165 KiB > MaxFileDiffBytes (128 KiB)
	writeTestFile(t, filepath.Join(repo, "big.txt"), []byte(big))
	runHostGit(t, repo, "add", "logo.png", "big.txt")

	res, err := InspectWorkingTree(context.Background(), runner, "env-1", "/home/bot/dt_cron", "", nil)
	if err != nil {
		t.Fatalf("InspectWorkingTree: %v", err)
	}
	if !res.Truncated {
		t.Fatalf("expected Truncated=true for >128 KiB file")
	}
	var sawBinary, sawTruncated bool
	for _, f := range res.Files {
		if f.Path == "logo.png" && f.Binary {
			sawBinary = true
		}
		if f.Path == "big.txt" && f.Truncated {
			sawTruncated = true
		}
	}
	if !sawBinary || !sawTruncated {
		t.Fatalf("expected binary & truncated flags, got %+v", res.Files)
	}
}

func TestCaptureTurnSnapshotsUntrackedOnlyIgnoresPreExistingDirtyTracked(t *testing.T) {
	home := t.TempDir()
	repo := initTestRepo(t, home, "dt_cron")
	runner := &localSandboxExec{homeDir: home}

	// Pre-existing dirty tracked file before the turn.
	writeTestFile(t, filepath.Join(repo, "README.md"), []byte("# demo\npre-existing dirty\n"))

	baseline, err := CaptureBaseline(context.Background(), runner, "env-1")
	if err != nil {
		t.Fatalf("CaptureBaseline: %v", err)
	}

	// During the turn, ONLY add a new untracked file.
	writeTestFile(t, filepath.Join(repo, "notes.txt"), []byte("hello\n"))

	snaps, err := CaptureTurnSnapshots(context.Background(), runner, "env-1", baseline, nil)
	if err != nil {
		t.Fatalf("CaptureTurnSnapshots: %v", err)
	}
	if len(snaps) != 1 {
		t.Fatalf("got %d snapshots, want 1", len(snaps))
	}
	if snaps[0].FilesChanged != 1 || snaps[0].Files[0].Path != "notes.txt" {
		t.Fatalf("expected only notes.txt, got %+v", snaps[0].Files)
	}
}

func TestExecFailureReturnsError(t *testing.T) {
	runner := &localSandboxExec{homeDir: t.TempDir(), failErr: compute.ErrEnvironmentNotRunning}
	if _, err := DiscoverRepos(context.Background(), runner, "env-1"); !errors.Is(err, compute.ErrEnvironmentNotRunning) {
		t.Fatalf("expected ErrEnvironmentNotRunning, got %v", err)
	}
}

func TestValidateGitRef(t *testing.T) {
	for _, valid := range []string{
		"main",
		"odoo-20",
		"origin/odoo-20",
		"release/20.0",
		"feat/a_b.1",
	} {
		got, err := ValidateGitRef(valid)
		if err != nil || got != valid {
			t.Fatalf("ValidateGitRef(%q) = (%q, %v), want valid", valid, got, err)
		}
	}
	for _, invalid := range []string{
		"",
		"   ",
		"--upload-pack=id",
		"-c",
		"main..evil",
		"@{0}",
		"branch with spaces",
		"/main",
		"main/",
		".hidden",
		"foo/.hidden",
		"foo.lock",
		"foo//bar",
		"main\x00evil",
		strings.Repeat("a", 257),
	} {
		if _, err := ValidateGitRef(invalid); !errors.Is(err, ErrInvalidBaseRef) {
			t.Fatalf("ValidateGitRef(%q) err=%v, want ErrInvalidBaseRef", invalid, err)
		}
	}
}

func TestListBranchesAndCustomBaseBranchDiff(t *testing.T) {
	home := t.TempDir()
	repo := initTestRepo(t, home, "dt_cron")
	runner := &localSandboxExec{homeDir: home}

	// Fork odoo-20 from main with its own commit, plus a fake remote-tracking ref and origin/HEAD.
	runHostGit(t, repo, "checkout", "-b", "odoo-20")
	writeTestFile(t, filepath.Join(repo, "odoo_manifest.py"), []byte("version = '20.0'\n"))
	runHostGit(t, repo, "add", "odoo_manifest.py")
	runHostGit(t, repo, "commit", "-m", "odoo 20 base")
	odoo20SHA := runHostGit(t, repo, "rev-parse", "HEAD")
	runHostGit(t, repo, "update-ref", "refs/remotes/origin/odoo-20", odoo20SHA)
	runHostGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/odoo-20")

	// Branch a feature branch from odoo-20 and modify README.md.
	runHostGit(t, repo, "checkout", "-b", "fix/odoo-addon")
	writeTestFile(t, filepath.Join(repo, "README.md"), []byte("# odoo 20 fix\n"))
	runHostGit(t, repo, "add", "README.md")
	runHostGit(t, repo, "commit", "-m", "fix addon")

	repos, err := DiscoverReposWithBranches(context.Background(), runner, "env-1")
	if err != nil {
		t.Fatalf("DiscoverReposWithBranches: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("got %d repos, want 1", len(repos))
	}
	joined := strings.Join(repos[0].Branches, ",")
	for _, want := range []string{"fix/odoo-addon", "odoo-20", "main", "origin/odoo-20"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Branches %v missing %q", repos[0].Branches, want)
		}
	}
	for _, branch := range repos[0].Branches {
		if strings.HasSuffix(branch, "/HEAD") || branch == "HEAD" {
			t.Fatalf("unexpected symbolic HEAD ref in Branches: %v", repos[0].Branches)
		}
	}

	// Diff against explicit baseRef=odoo-20 includes only README.md, not odoo_manifest.py from odoo-20.
	odooRes, err := InspectBranchDiff(context.Background(), runner, "env-1", "/home/bot/dt_cron", "odoo-20", "", nil)
	if err != nil {
		t.Fatalf("InspectBranchDiff(odoo-20): %v", err)
	}
	if odooRes.BaseRef != "odoo-20" || odooRes.BaseSHA == "" {
		t.Fatalf("unexpected BaseRef/BaseSHA: %q / %q", odooRes.BaseRef, odooRes.BaseSHA)
	}
	if odooRes.FilesChanged != 1 || odooRes.Files[0].Path != "README.md" {
		t.Fatalf("expected only README.md vs odoo-20, got %+v", odooRes.Files)
	}
	if len(odooRes.AvailableBaseRefs) == 0 {
		t.Fatalf("expected non-empty AvailableBaseRefs")
	}

	// Diff against explicit baseRef=main includes both odoo_manifest.py and README.md.
	mainRes, err := InspectBranchDiff(context.Background(), runner, "env-1", "/home/bot/dt_cron", "main", "", nil)
	if err != nil {
		t.Fatalf("InspectBranchDiff(main): %v", err)
	}
	if mainRes.BaseRef != "main" || mainRes.FilesChanged != 2 {
		t.Fatalf("expected 2 files vs main, got BaseRef=%q Files=%+v", mainRes.BaseRef, mainRes.Files)
	}

	// Empty baseRef resolves refs/remotes/origin/HEAD (origin/odoo-20) automatically.
	autoRes, err := InspectBranchDiff(context.Background(), runner, "env-1", "/home/bot/dt_cron", "", "", nil)
	if err != nil {
		t.Fatalf("InspectBranchDiff(auto): %v", err)
	}
	if autoRes.BaseRef != "origin/odoo-20" || autoRes.FilesChanged != 1 {
		t.Fatalf("expected auto BaseRef=origin/odoo-20 (1 file), got %q (%+v)", autoRes.BaseRef, autoRes.Files)
	}

	// Negative cases: flag injection and unknown branch ref.
	if _, err := InspectBranchDiff(context.Background(), runner, "env-1", "/home/bot/dt_cron", "--exec=id", "", nil); !errors.Is(err, ErrInvalidBaseRef) {
		t.Fatalf("expected ErrInvalidBaseRef, got %v", err)
	}
	if _, err := InspectBranchDiff(context.Background(), runner, "env-1", "/home/bot/dt_cron", "does-not-exist", "", nil); !errors.Is(err, ErrBaseRefNotFound) {
		t.Fatalf("expected ErrBaseRefNotFound, got %v", err)
	}
}

func TestCaptureTurnSnapshotsSkipsUncapturedBaseline(t *testing.T) {
	home := t.TempDir()
	repo := initTestRepo(t, home, "work/odoo-dev-57")
	writeTestFile(t, filepath.Join(repo, "untracked.txt"), []byte("pre-existing\n"))
	runner := &localSandboxExec{homeDir: home}

	snaps, err := CaptureTurnSnapshots(context.Background(), runner, "env-1", Baseline{}, nil)
	if err != nil {
		t.Fatalf("CaptureTurnSnapshots: %v", err)
	}
	if len(snaps) != 0 {
		t.Fatalf("expected 0 snapshots for uncaptured baseline, got %+v", snaps)
	}
}

func TestCaptureBaselineCancelledContextReturnsError(t *testing.T) {
	home := t.TempDir()
	_ = initTestRepo(t, home, "work/odoo-dev-57")
	runner := &localSandboxExec{homeDir: home}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	baseline, err := CaptureBaseline(ctx, runner, "env-1")
	if err == nil {
		t.Fatalf("expected error for cancelled context, got nil")
	}
	if baseline.Captured {
		t.Fatalf("expected Captured=false on error")
	}
}

func TestCaptureTurnSnapshotsIgnoresUntrackedNestedGitRepo(t *testing.T) {
	home := t.TempDir()
	outer := initTestRepo(t, home, "work/odoo-dev-57")
	runner := &localSandboxExec{homeDir: home}

	baseline, err := CaptureBaseline(context.Background(), runner, "env-1")
	if err != nil {
		t.Fatalf("CaptureBaseline: %v", err)
	}
	if !baseline.Captured {
		t.Fatalf("expected baseline.Captured=true")
	}

	// Add a clean nested git repository inside the outer repo.
	nested := initTestRepo(t, home, "work/odoo-dev-57/odoo")
	if _, err := os.Stat(filepath.Join(nested, ".git")); err != nil {
		t.Fatalf("expected nested .git: %v", err)
	}

	snaps, err := CaptureTurnSnapshots(context.Background(), runner, "env-1", baseline, nil)
	if err != nil {
		t.Fatalf("CaptureTurnSnapshots: %v", err)
	}
	if len(snaps) != 0 {
		t.Fatalf("expected 0 snapshots for untracked clean nested repo, got %+v", snaps)
	}

	// Touch outer repo as well: nested repo must still not appear as an empty file entry.
	writeTestFile(t, filepath.Join(outer, "README.md"), []byte("# updated\n"))
	snaps, err = CaptureTurnSnapshots(context.Background(), runner, "env-1", baseline, nil)
	if err != nil {
		t.Fatalf("CaptureTurnSnapshots after edit: %v", err)
	}
	if len(snaps) != 1 || snaps[0].FilesChanged != 1 || snaps[0].Files[0].Path != "README.md" {
		t.Fatalf("expected only README.md in outer snapshot, got %+v", snaps)
	}
}

func TestRemoteURLMatchesRepo(t *testing.T) {
	cases := []struct {
		name        string
		remoteURL   string
		gitOrigin   string
		projectPath string
		want        bool
	}{
		{
			name:        "https matching with .git",
			remoteURL:   "https://gitlab.inovex.de/jgehring/system-map.git",
			gitOrigin:   "https://gitlab.inovex.de:443",
			projectPath: "jgehring/system-map",
			want:        true,
		},
		{
			name:        "https matching with credentials stripped",
			remoteURL:   "https://" + "oauth2:placeholder@" + "gitlab.inovex.de/jgehring/system-map",
			gitOrigin:   "https://gitlab.inovex.de",
			projectPath: "jgehring/system-map",
			want:        true,
		},
		{
			name:        "scp ssh matching",
			remoteURL:   "git@gitlab.inovex.de:jgehring/system-map.git",
			gitOrigin:   "https://gitlab.inovex.de:443",
			projectPath: "jgehring/system-map",
			want:        true,
		},
		{
			name:        "ssh scheme matching",
			remoteURL:   "ssh://git@gitlab.inovex.de:22/jgehring/system-map.git",
			gitOrigin:   "https://gitlab.inovex.de:443",
			projectPath: "jgehring/system-map",
			want:        true,
		},
		{
			name:        "case insensitive host and path",
			remoteURL:   "https://GitLab.Inovex.de/JGehring/System-Map.git",
			gitOrigin:   "https://gitlab.inovex.de",
			projectPath: "jgehring/system-map",
			want:        true,
		},
		{
			name:        "different project path rejected",
			remoteURL:   "https://gitlab.inovex.de/other/odoo-dev-57.git",
			gitOrigin:   "https://gitlab.inovex.de:443",
			projectPath: "jgehring/system-map",
			want:        false,
		},
		{
			name:        "different host rejected",
			remoteURL:   "https://github.com/jgehring/system-map.git",
			gitOrigin:   "https://gitlab.inovex.de:443",
			projectPath: "jgehring/system-map",
			want:        false,
		},
		{
			name:        "https non-default port vs default 443 rejected",
			remoteURL:   "https://gitlab.inovex.de:8443/jgehring/system-map.git",
			gitOrigin:   "https://gitlab.inovex.de:443",
			projectPath: "jgehring/system-map",
			want:        false,
		},
		{
			name:        "ssh custom port matches https origin",
			remoteURL:   "ssh://git@gitlab.inovex.de:2222/jgehring/system-map.git",
			gitOrigin:   "https://gitlab.inovex.de:443",
			projectPath: "jgehring/system-map",
			want:        true,
		},
		{
			name:        "different non-default port rejected",
			remoteURL:   "https://gitlab.inovex.de:8443/jgehring/system-map.git",
			gitOrigin:   "https://gitlab.inovex.de:9443",
			projectPath: "jgehring/system-map",
			want:        false,
		},
		{
			name:        "empty remote rejected",
			remoteURL:   "",
			gitOrigin:   "https://gitlab.inovex.de:443",
			projectPath: "jgehring/system-map",
			want:        false,
		},
		{
			name:        "malformed remote rejected",
			remoteURL:   "not a url",
			gitOrigin:   "https://gitlab.inovex.de:443",
			projectPath: "jgehring/system-map",
			want:        false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RemoteURLMatchesRepo(tc.remoteURL, tc.gitOrigin, tc.projectPath); got != tc.want {
				t.Fatalf("RemoteURLMatchesRepo(%q, %q, %q) = %v, want %v", tc.remoteURL, tc.gitOrigin, tc.projectPath, got, tc.want)
			}
		})
	}
}

func TestRepoMatchesRemote(t *testing.T) {
	home := t.TempDir()
	matching := initTestRepo(t, home, "work/system-map")
	unrelated := initTestRepo(t, home, "work/odoo-dev-57")
	runHostGit(t, matching, "remote", "add", "origin", "https://gitlab.inovex.de/jgehring/system-map.git")
	runHostGit(t, unrelated, "remote", "add", "origin", "git@gitlab.inovex.de:inovex/odoo-dev-57.git")

	runner := &localSandboxExec{homeDir: home}
	if !RepoMatchesRemote(context.Background(), runner, "env-1", "/home/bot/work/system-map", "https://gitlab.inovex.de:443", "jgehring/system-map") {
		t.Fatalf("expected system-map to match build line remote")
	}
	if RepoMatchesRemote(context.Background(), runner, "env-1", "/home/bot/work/odoo-dev-57", "https://gitlab.inovex.de:443", "jgehring/system-map") {
		t.Fatalf("expected odoo-dev-57 not to match system-map build line remote")
	}
	if RepoMatchesRemote(context.Background(), runner, "env-1", "/home/bot/../etc", "https://gitlab.inovex.de:443", "jgehring/system-map") {
		t.Fatalf("expected invalid repo path to return false")
	}
}
