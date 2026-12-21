// SPDX-License-Identifier: AGPL-3.0-only

package buildruns

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/google/uuid"
)

// Gate states. An error is neither passed nor failed and uses no attempt.
const (
	gatePending = "pending"
	gatePassed  = "passed"
	gateFailed  = "failed"
	gateError   = "error"
)

type gateResult struct {
	typ    buildlines.GateType
	status string
	detail string
	// ask is true when the step needs a new approval request.
	ask bool
}

// snapshot is what the gates read. It is taken outside the run lock because
// the Git host can be slow.
type snapshot struct {
	r         *run
	mr        *githost.MergeRequest
	results   []result
	decisions []db.ListBuildRunDecisionsRow
	authors   map[uuid.UUID]bool
	host      githost.Host
	hostErr   error
	checks    *githost.Checks
	changes   []githost.Change
}

// check evaluates the gates of the current step and applies the outcome. A
// merge step that passed is merged before the outcome is saved.
func (e *Engine) check(ctx context.Context, workspaceID, runID uuid.UUID) (bool, error) {
	q := db.New(e.Pool)
	row, err := q.GetBuildRun(ctx, db.GetBuildRunParams{WorkspaceID: pgID(workspaceID), ID: pgID(runID)})
	if err != nil {
		return false, fmt.Errorf("load build run: %w", err)
	}
	r, err := decodeRun(row)
	if err != nil {
		return false, err
	}
	line, err := q.GetBuildLine(ctx, db.GetBuildLineParams{WorkspaceID: r.WorkspaceID, ID: r.LineID})
	if err != nil {
		return false, fmt.Errorf("load line of build run: %w", err)
	}
	snap := &snapshot{r: r, authors: map[uuid.UUID]bool{}}
	snap.host, snap.hostErr = e.host(ctx, q, line.BuildLine)
	if err := e.load(ctx, q, snap); err != nil {
		return false, err
	}
	step := r.current()
	results := e.evaluate(ctx, snap, step)
	merged, mergeErr := false, error(nil)
	if step.Kind == buildlines.StepMerge && allPassed(results) && snap.mr != nil {
		mergeErr = snap.host.Merge(ctx, snap.mr.Number, snap.mr.HeadSHA)
		merged = mergeErr == nil
	}
	moved := false
	err = e.inTx(ctx, workspaceID, runID, func(q *db.Queries, locked *run) ([]uuid.UUID, error) {
		// Someone cancelled, answered or approved meanwhile. The next pass
		// checks again with fresh data, but a merge that happened is kept.
		if locked.Visit != r.Visit || finished(locked.Status) || (locked.Status == StatusRunning && locked.Phase != phaseCheck) {
			if merged {
				return nil, e.event(ctx, q, locked, "bot.Box", fmt.Sprintf("merged merge request %d", snap.mr.Number))
			}
			return nil, nil
		}
		notes, err := e.apply(ctx, q, locked, snap, results, merged, mergeErr)
		if err != nil {
			return nil, err
		}
		moved = locked.Visit != r.Visit && !finished(locked.Status)
		return notes, locked.save(ctx, q)
	})
	return moved, err
}

func (e *Engine) load(ctx context.Context, q *db.Queries, s *snapshot) error {
	rows, err := q.ListBuildRunResults(ctx, db.ListBuildRunResultsParams{WorkspaceID: s.r.WorkspaceID, RunID: s.r.ID})
	if err != nil {
		return fmt.Errorf("list results of build run: %w", err)
	}
	s.results = decodeResults(rows)
	if s.decisions, err = q.ListBuildRunDecisions(ctx, db.ListBuildRunDecisionsParams{WorkspaceID: s.r.WorkspaceID, RunID: s.r.ID}); err != nil {
		return fmt.Errorf("list approvals of build run: %w", err)
	}
	authors, err := q.ListBuildRunAuthors(ctx, db.ListBuildRunAuthorsParams{WorkspaceID: s.r.WorkspaceID, RunID: s.r.ID, StepKeys: producingSteps(s.r.def)})
	if err != nil {
		return fmt.Errorf("list authors of build run: %w", err)
	}
	for _, a := range authors {
		s.authors[a.Bytes] = true
	}
	return nil
}

func needsMergeRequest(t buildlines.GateType) bool {
	switch t {
	case buildlines.GateMergeRequestOpen, buildlines.GateCIJobs, buildlines.GateCoverage, buildlines.GateDiffSize,
		buildlines.GateProtectedPaths, buildlines.GateBotReview, buildlines.GateCriteriaEvidence:
		return true
	}
	return false
}

func (e *Engine) evaluate(ctx context.Context, s *snapshot, step buildlines.Step) []gateResult {
	var mrErr error
	needMR := step.Kind == buildlines.StepMerge
	for _, g := range step.Gates {
		needMR = needMR || needsMergeRequest(g.Type)
	}
	if needMR && s.r.MergeRequest.Valid {
		if s.hostErr != nil {
			mrErr = s.hostErr
		} else {
			mr, err := s.host.MergeRequest(ctx, int(s.r.MergeRequest.Int32))
			if err == nil {
				s.mr = &mr
			}
			mrErr = err
		}
	}
	out := make([]gateResult, 0, len(step.Gates))
	for _, g := range step.Gates {
		res := gateResult{typ: g.Type}
		if needsMergeRequest(g.Type) {
			switch {
			case !s.r.MergeRequest.Valid:
				res.status, res.detail = gateFailed, "No merge request was reported in this run."
				out = append(out, res)
				continue
			case mrErr != nil:
				res.status, res.detail = hostFailure(mrErr)
				out = append(out, res)
				continue
			}
		}
		res.status, res.detail, res.ask = e.gate(ctx, s, step, g)
		out = append(out, res)
	}
	if step.Kind == buildlines.StepMerge && len(out) > 0 && allPassed(out) && s.mr == nil {
		res := gateResult{typ: buildlines.GateMergeRequestOpen, status: gateFailed, detail: "There is no merge request to merge."}
		if mrErr != nil {
			res.status, res.detail = hostFailure(mrErr)
		}
		out = append(out, res)
	}
	return out
}

// hostFailure keeps a missing merge request apart from a host that is down.
func hostFailure(err error) (string, string) {
	switch {
	case errors.Is(err, githost.ErrNotFound):
		return gateFailed, "The Git host does not know this merge request."
	case errors.Is(err, githost.ErrUnauthorized), errors.Is(err, ErrNotReady):
		return gateError, "bot.Box cannot read the repository. Check the access token of the build line."
	}
	return gateError, "The Git host did not answer. bot.Box tries again."
}

func (e *Engine) gate(ctx context.Context, s *snapshot, step buildlines.Step, g buildlines.Gate) (string, string, bool) {
	switch g.Type {
	case buildlines.GateCriteriaComplete:
		res, ok := latest(s.results, s.r.Visit, "result")
		if !ok || len(res.payload.AcceptanceCriteria) == 0 || strings.TrimSpace(res.payload.TestPlan) == "" {
			return gateFailed, "The result must name the acceptance criteria and a test plan.", false
		}
		return gatePassed, fmt.Sprintf("%d acceptance criteria and a test plan", len(res.payload.AcceptanceCriteria)), false
	case buildlines.GateMergeRequestOpen:
		switch {
		case s.mr.Merged:
			return gateFailed, fmt.Sprintf("Merge request %d is already merged.", s.mr.Number), false
		case !s.mr.Open:
			return gateFailed, fmt.Sprintf("Merge request %d is closed.", s.mr.Number), false
		case s.mr.Draft:
			return gateFailed, fmt.Sprintf("Merge request %d is still a draft.", s.mr.Number), false
		case s.mr.Conflicts:
			return gateFailed, fmt.Sprintf("Merge request %d has merge conflicts.", s.mr.Number), false
		}
		return gatePassed, fmt.Sprintf("Merge request %d is open on %s.", s.mr.Number, s.mr.SourceBranch), false
	case buildlines.GateCIJobs, buildlines.GateCoverage:
		return e.ciGate(ctx, s, g)
	case buildlines.GateDiffSize, buildlines.GateProtectedPaths:
		return e.diffGate(ctx, s, g)
	case buildlines.GateBotReview, buildlines.GateCriteriaEvidence:
		return reviewGate(s, g)
	case buildlines.GateHumanApproval:
		return decisionGate(s)
	}
	return gateFailed, "Unknown gate.", false
}

func (e *Engine) ciGate(ctx context.Context, s *snapshot, g buildlines.Gate) (string, string, bool) {
	if s.checks == nil {
		checks, err := s.host.Checks(ctx, s.mr.HeadSHA)
		if err != nil {
			st, detail := hostFailure(err)
			return st, detail, false
		}
		s.checks = &checks
	}
	c := s.checks
	if !c.Found {
		return gatePending, "No pipeline has run for commit " + short(s.mr.HeadSHA) + " yet.", false
	}
	if g.Type == buildlines.GateCoverage {
		switch {
		case c.Coverage != nil && *c.Coverage >= float64(*g.MinPercent):
			return gatePassed, fmt.Sprintf("Coverage %.1f %%", *c.Coverage), false
		case c.Coverage != nil && c.Finished:
			return gateFailed, fmt.Sprintf("Coverage %.1f %% is below %d %%.", *c.Coverage, *g.MinPercent), false
		case c.Finished:
			return gateFailed, "The pipeline reported no coverage.", false
		}
		return gatePending, "Waiting for the pipeline.", false
	}
	var failed, waiting []string
	for _, job := range g.Jobs {
		state, found := githost.CheckState(""), false
		for _, check := range c.Checks {
			if check.Name == job {
				state, found = check.State, true
			}
		}
		switch {
		case !found && c.Finished:
			failed = append(failed, job+" did not run")
		case !found || state == githost.CheckPending:
			waiting = append(waiting, job)
		case state == githost.CheckFailed:
			failed = append(failed, job+" failed")
		}
	}
	switch {
	case len(failed) > 0:
		return gateFailed, "CI on " + short(s.mr.HeadSHA) + ": " + strings.Join(failed, ", ") + ".", false
	case len(waiting) > 0:
		return gatePending, "Waiting for " + strings.Join(waiting, ", ") + ".", false
	}
	return gatePassed, strings.Join(g.Jobs, ", ") + " passed on " + short(s.mr.HeadSHA) + ".", false
}

func (e *Engine) diffGate(ctx context.Context, s *snapshot, g buildlines.Gate) (string, string, bool) {
	if s.changes == nil {
		changes, err := s.host.Changes(ctx, s.mr.Number)
		if err != nil {
			st, detail := hostFailure(err)
			return st, detail, false
		}
		s.changes = changes
	}
	if g.Type == buildlines.GateDiffSize {
		lines := 0
		for _, c := range s.changes {
			lines += c.Additions + c.Deletions
		}
		if lines > *g.MaxLines {
			return gateFailed, fmt.Sprintf("The change has %d lines, at most %d are allowed.", lines, *g.MaxLines), false
		}
		return gatePassed, fmt.Sprintf("%d changed lines", lines), false
	}
	var hit []string
	for _, c := range s.changes {
		for _, pattern := range g.Paths {
			if MatchPath(pattern, c.Path) || MatchPath(pattern, c.OldPath) {
				hit = append(hit, c.Path)
				break
			}
		}
	}
	if len(hit) > 0 {
		return gateFailed, "Protected files changed: " + strings.Join(hit, ", ") + ". A person must make this change.", false
	}
	return gatePassed, "No protected file changed.", false
}

func reviewGate(s *snapshot, g buildlines.Gate) (string, string, bool) {
	var review *result
	for i := len(s.results) - 1; i >= 0; i-- {
		r := s.results[i]
		if r.Visit == s.r.Visit && r.Kind == "review" && !s.authors[uuid.UUID(r.BotID.Bytes)] {
			review = &s.results[i]
			break
		}
	}
	if review == nil {
		return gateFailed, "No review by a bot that did not write the change.", false
	}
	if !strings.EqualFold(review.payload.CommitSHA, s.mr.HeadSHA) {
		return gateFailed, fmt.Sprintf("The review is for commit %s, but the merge request is at %s.", short(review.payload.CommitSHA), short(s.mr.HeadSHA)), false
	}
	if g.Type == buildlines.GateBotReview {
		if review.payload.Verdict != "approve" {
			return gateFailed, "Changes requested:\n" + review.payload.findingsText(), false
		}
		return gatePassed, "Approved at " + short(s.mr.HeadSHA), false
	}
	criteria := planCriteria(s.results)
	if len(criteria) == 0 {
		return gateFailed, "No acceptance criteria were reported in this run.", false
	}
	var missing []string
	for i, c := range criteria {
		if !review.payload.hasEvidence(i+1, c) {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return gateFailed, "No evidence for:\n- " + strings.Join(missing, "\n- "), false
	}
	return gatePassed, fmt.Sprintf("Evidence for all %d acceptance criteria", len(criteria)), false
}

func decisionGate(s *snapshot) (string, string, bool) {
	sha := ""
	if s.mr != nil {
		sha = s.mr.HeadSHA
	} else if s.r.MergeRequest.Valid {
		// The merge request exists but could not be read. Wait for it.
		return gatePending, "Waiting for the Git host.", false
	}
	for i := len(s.decisions) - 1; i >= 0; i-- {
		d := s.decisions[i]
		if d.Visit != s.r.Visit || d.Sha != sha || d.Status == "expired" {
			continue
		}
		switch d.Status {
		case "approved":
			return gatePassed, "Approved by " + d.DecidedByName, false
		case "rejected":
			text := "Rejected by " + d.DecidedByName
			if d.Comment != "" {
				text += ": " + d.Comment
			}
			return gateFailed, text, false
		}
		return gatePending, "Waiting for a person to approve.", false
	}
	return gatePending, "Waiting for a person to approve.", true
}

func hasGate(step buildlines.Step, typ buildlines.GateType) bool {
	for _, g := range step.Gates {
		if g.Type == typ {
			return true
		}
	}
	return false
}

func latest(results []result, visit int32, kind string) (result, bool) {
	for i := len(results) - 1; i >= 0; i-- {
		if results[i].Visit == visit && results[i].Kind == kind {
			return results[i], true
		}
	}
	return result{}, false
}

// planCriteria are the newest acceptance criteria of the run.
func planCriteria(results []result) []string {
	for i := len(results) - 1; i >= 0; i-- {
		if c := results[i].payload.AcceptanceCriteria; len(c) > 0 {
			return c
		}
	}
	return nil
}

func allPassed(results []gateResult) bool {
	for _, r := range results {
		if r.status != gatePassed {
			return false
		}
	}
	return true
}

// apply saves the gate results and moves the run on.
func (e *Engine) apply(ctx context.Context, q *db.Queries, r *run, s *snapshot, results []gateResult, merged bool, mergeErr error) ([]uuid.UUID, error) {
	sha := r.HeadSha
	if s.mr != nil {
		sha, r.HeadSha, r.Branch = s.mr.HeadSHA, s.mr.HeadSHA, s.mr.SourceBranch
	}
	for _, res := range results {
		if err := q.UpsertBuildRunGate(ctx, db.UpsertBuildRunGateParams{
			WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit, StepKey: r.StepKey, GateType: string(res.typ), Status: res.status, Detail: clip(res.detail, 2000), Sha: sha,
		}); err != nil {
			return nil, fmt.Errorf("save gate result: %w", err)
		}
	}
	if err := q.ExpireBuildRunDecisions(ctx, db.ExpireBuildRunDecisionsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit, Sha: sha}); err != nil {
		return nil, fmt.Errorf("expire old approvals: %w", err)
	}
	if merged {
		e.finish(r, StatusSucceeded)
		if err := e.event(ctx, q, r, "bot.Box", fmt.Sprintf("merged merge request %d at %s", s.mr.Number, short(sha))); err != nil {
			return nil, err
		}
		_, err := say(ctx, q, r, fmt.Sprintf("Run for #%d finished: bot.Box merged %s at commit %s.", r.IssueNumber, s.mr.URL, short(sha)), nil)
		return nil, err
	}
	if mergeErr != nil {
		if errors.Is(mergeErr, githost.ErrConflict) {
			_, notes, err := e.fail(ctx, q, r, "The Git host refused the merge. The merge request changed or cannot be merged now.")
			return notes, err
		}
		results = append(results, gateResult{status: gateError})
	}
	var failed []string
	pendingPeople, pendingOther, hostDown := false, false, false
	for _, res := range results {
		switch res.status {
		case gateFailed:
			if strings.Contains(res.detail, "\n") {
				failed = append(failed, fmt.Sprintf("**%s:**\n%s", gateLabel(res.typ), res.detail))
			} else {
				failed = append(failed, fmt.Sprintf("**%s:** %s", gateLabel(res.typ), res.detail))
			}
		case gateError:
			hostDown = hostDown || strings.Contains(res.detail, "access token")
			pendingOther = true
		case gatePending:
			if res.typ == buildlines.GateHumanApproval {
				pendingPeople = true
			} else {
				pendingOther = true
			}
		}
	}
	if len(failed) > 0 {
		_, notes, err := e.fail(ctx, q, r, strings.Join(failed, "\n\n"))
		return notes, err
	}
	if hostDown {
		if r.WaitReason != WaitGitHost {
			e.wait(r, WaitGitHost)
			_, err := say(ctx, q, r, fmt.Sprintf("Run for #%d waits: bot.Box cannot read the repository. An owner or admin must check the access token of the build line.", r.IssueNumber), nil)
			return nil, err
		}
		return nil, nil
	}
	var notes []uuid.UUID
	for _, res := range results {
		if res.ask {
			ids, err := e.requestDecision(ctx, q, r, sha, s)
			if err != nil {
				return nil, err
			}
			notes = append(notes, ids...)
		}
	}
	switch {
	case pendingOther:
		if r.Status == StatusWaiting {
			e.resume(r)
		}
		return notes, nil
	case pendingPeople:
		if r.Status != StatusWaiting {
			e.wait(r, WaitApproval)
		}
		return notes, nil
	}
	if r.Status == StatusWaiting {
		e.resume(r)
	}
	_, more, err := e.next(ctx, q, r)
	return append(notes, more...), err
}

func (e *Engine) requestDecision(ctx context.Context, q *db.Queries, r *run, sha string, s *snapshot) ([]uuid.UUID, error) {
	d, err := q.InsertBuildRunDecision(ctx, db.InsertBuildRunDecisionParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit, Sha: sha})
	if err != nil {
		return nil, fmt.Errorf("create approval request: %w", err)
	}
	step := r.current()
	text := fmt.Sprintf("Please approve %s for #%d %s.", step.Name, r.IssueNumber, r.IssueTitle)
	if s.mr != nil {
		text = fmt.Sprintf("Please approve %s for #%d %s: %s at commit %s.", step.Name, r.IssueNumber, r.IssueTitle, s.mr.URL, short(sha))
	}
	msg, notes, err := e.card(ctx, q, r, text, map[string]any{"buildCard": "approval", "decisionId": uuid.UUID(d.ID.Bytes).String()})
	if err != nil {
		return nil, err
	}
	if err := q.SetBuildRunDecisionMessage(ctx, db.SetBuildRunDecisionMessageParams{WorkspaceID: r.WorkspaceID, ID: d.ID, MessageID: msg.ID}); err != nil {
		return nil, fmt.Errorf("link approval card: %w", err)
	}
	return notes, e.event(ctx, q, r, "bot.Box", "asked the people of the chat to approve "+step.Name)
}

func gateLabel(t buildlines.GateType) string {
	switch t {
	case buildlines.GateCriteriaComplete:
		return "Acceptance criteria and test plan"
	case buildlines.GateMergeRequestOpen:
		return "Merge request"
	case buildlines.GateCIJobs:
		return "CI jobs"
	case buildlines.GateCoverage:
		return "Coverage"
	case buildlines.GateDiffSize:
		return "Change size"
	case buildlines.GateProtectedPaths:
		return "Protected files"
	case buildlines.GateBotReview:
		return "Review"
	case buildlines.GateCriteriaEvidence:
		return "Evidence"
	case buildlines.GateHumanApproval:
		return "Approval"
	}
	return "Merge"
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// MatchPath matches a slash-separated path against a pattern in which **
// matches any number of directories and * matches within one name.
func MatchPath(pattern, name string) bool {
	if name == "" {
		return false
	}
	// deploy/** protects the directory itself and everything below it.
	pattern = strings.TrimSuffix(pattern, "/**")
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; {
		case c == '*' && i+1 < len(pattern) && pattern[i+1] == '*':
			i++
			if i+1 < len(pattern) && pattern[i+1] == '/' {
				i++
				b.WriteString("(?:.*/)?")
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	// A directory pattern also protects everything below it.
	b.WriteString("(?:/.*)?$")
	re, err := regexp.Compile(b.String())
	return err == nil && re.MatchString(name)
}
