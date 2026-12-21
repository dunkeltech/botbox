// SPDX-License-Identifier: AGPL-3.0-only

package buildruns_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	"github.com/dunkeltech/botbox/backend/internal/buildruns"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const headA, headB = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

type fakeHost struct {
	mu       sync.Mutex
	token    string
	issues   map[int]githost.Issue
	mr       githost.MergeRequest
	mrErr    error
	checks   githost.Checks
	changes  []githost.Change
	mergeErr error
	merged   []string
	mrReads  int
	issueErr error
	// labelHook runs before LabeledIssues answers.
	labelHook func(context.Context)
	labelErr  error
	labeled   []string
}

func (h *fakeHost) Issue(_ context.Context, n int) (githost.Issue, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.issueErr != nil {
		return githost.Issue{}, h.issueErr
	}
	issue, ok := h.issues[n]
	if !ok {
		return githost.Issue{}, githost.ErrNotFound
	}
	return issue, nil
}

func (h *fakeHost) OpenIssues(context.Context, string) ([]githost.Issue, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []githost.Issue
	for _, i := range h.issues {
		if i.Open {
			out = append(out, i)
		}
	}
	return out, nil
}

func (h *fakeHost) LabeledIssues(ctx context.Context, label string) ([]githost.Issue, error) {
	if h.labelHook != nil {
		h.labelHook(ctx)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.labeled = append(h.labeled, label)
	if h.labelErr != nil {
		return nil, h.labelErr
	}
	var out []githost.Issue
	for _, n := range slices.Sorted(maps.Keys(h.issues)) {
		if slices.Contains(h.issues[n].Labels, label) {
			out = append(out, h.issues[n])
		}
	}
	return out, nil
}

func (h *fakeHost) MergeRequest(_ context.Context, n int) (githost.MergeRequest, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mrReads++
	if h.mrErr != nil {
		return githost.MergeRequest{}, h.mrErr
	}
	if n != h.mr.Number {
		return githost.MergeRequest{}, githost.ErrNotFound
	}
	return h.mr, nil
}

func (h *fakeHost) Checks(_ context.Context, sha string) (githost.Checks, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sha != h.mr.HeadSHA {
		return githost.Checks{}, nil
	}
	return h.checks, nil
}

func (h *fakeHost) Changes(context.Context, int) ([]githost.Change, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.changes, nil
}

func (h *fakeHost) Merge(_ context.Context, _ int, sha string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.mergeErr != nil {
		return h.mergeErr
	}
	h.merged = append(h.merged, sha)
	return nil
}

type queued struct{ bot, turn uuid.UUID }

type fakeQueue struct {
	mu    sync.Mutex
	turns []queued
	err   error
	// notify, when set, gets every queued turn.
	notify chan queued
}

func (q *fakeQueue) Enqueue(_ context.Context, _, bot, turn uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err != nil {
		return q.err
	}
	q.turns = append(q.turns, queued{bot, turn})
	if q.notify != nil {
		q.notify <- queued{bot, turn}
	}
	return nil
}

type fixture struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	ring   *secrets.KeyRing
	host   *fakeHost
	queue  *fakeQueue
	engine *buildruns.Engine
	tools  buildruns.Tools
	now    time.Time

	ws, other                                     uuid.UUID
	owner, admin, member, outsider, viewer, alien uuid.UUID
	lead, dev, dev2, reviewer                     uuid.UUID
	token                                         uuid.UUID
	line                                          uuid.UUID
}

func newFixture(t *testing.T, change func(*buildlines.Input)) *fixture {
	t.Helper()
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, secrets.AES256KeySize)})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, ctx: t.Context(), pool: pgtest.Open(t), ring: ring, queue: &fakeQueue{}, now: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)}
	f.host = &fakeHost{issues: map[int]githost.Issue{
		482: {Number: 482, Title: "Export invoices as CSV", Body: "Add a CSV export.", URL: "https://gitlab.com/odoo/addons/-/issues/482", Open: true},
		483: {Number: 483, Title: "Closed one", Open: false},
		484: {Number: 484, Title: "Another", Body: "Body", URL: "https://gitlab.com/odoo/addons/-/issues/484", Open: true},
	}}
	f.engine = &buildruns.Engine{Pool: f.pool, Ring: ring, Queue: f.queue, Now: func() time.Time { return f.now },
		Hosts: func(repo githost.Repository, token string) (githost.Host, error) {
			if repo.Provider != githost.GitLab || repo.Path != "odoo/addons" {
				t.Errorf("repository = %+v", repo)
			}
			f.host.mu.Lock()
			f.host.token = token
			f.host.mu.Unlock()
			return f.host, nil
		}}
	f.tools = buildruns.Tools{Pool: f.pool, Ring: ring, Now: func() time.Time { return f.now }}
	f.ws, f.other = f.workspace("alpha"), f.workspace("beta")
	f.owner, f.admin, f.member = f.user(f.ws, "owner"), f.user(f.ws, "admin"), f.user(f.ws, "member")
	f.outsider, f.viewer, f.alien = f.user(f.ws, "member"), f.user(f.ws, "viewer"), f.user(f.other, "owner")
	f.lead, f.dev, f.dev2, f.reviewer = f.bot("Atlas"), f.bot("Nimbus"), f.bot("Ferrit"), f.bot("Kobold")
	f.token = f.secret("gitlab.com", "glpat-secret-token")
	in := buildlines.Input{
		Name: "Feature delivery", GitProvider: githost.GitLab, GitOrigin: buildlines.PublicGitLab, ProjectPath: "odoo/addons",
		GitTokenSecretID: &f.token, LeadBotID: f.lead, RunTimeLimitMinutes: 480, MaxParallelRuns: 2,
		Bots: map[string][]uuid.UUID{"lead": {f.lead}, "dev": {f.dev, f.dev2}, "review": {f.reviewer}},
		Definition: buildlines.Definition{
			Roles: []buildlines.Role{{Key: "lead", Name: "Lead"}, {Key: "dev", Name: "Developer"}, {Key: "review", Name: "Reviewer"}},
			Steps: []buildlines.Step{
				{Key: "plan", Name: "Plan", Kind: buildlines.StepBot, Role: "lead", Instructions: "Plan it.", OnFail: "plan", MaxAttempts: 2,
					Gates: []buildlines.Gate{{Type: buildlines.GateCriteriaComplete}, {Type: buildlines.GateHumanApproval}}},
				{Key: "build", Name: "Build", Kind: buildlines.StepBot, Role: "dev", Instructions: "Build it.", OnFail: "build", MaxAttempts: 2,
					Gates: []buildlines.Gate{{Type: buildlines.GateMergeRequestOpen}, {Type: buildlines.GateCIJobs, Jobs: []string{"test"}}, {Type: buildlines.GateProtectedPaths, Paths: []string{"deploy/**"}}}},
				{Key: "review", Name: "Review", Kind: buildlines.StepBot, Role: "review", Instructions: "Review it.", OnFail: "build", MaxAttempts: 3,
					Gates: []buildlines.Gate{{Type: buildlines.GateBotReview}, {Type: buildlines.GateCriteriaEvidence}}},
				{Key: "merge", Name: "Merge", Kind: buildlines.StepMerge, OnFail: "build", MaxAttempts: 1, Gates: []buildlines.Gate{{Type: buildlines.GateHumanApproval}}},
			},
		},
	}
	if change != nil {
		change(&in)
	}
	id, err := buildlines.Service{Pool: f.pool, Ring: ring}.Create(f.ctx, f.ws, f.owner, in, []uuid.UUID{f.member, f.viewer})
	if err != nil {
		t.Fatalf("create line: %v", err)
	}
	f.line = id
	return f
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func (f *fixture) count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, sql, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (f *fixture) workspace(slug string) uuid.UUID {
	id := uuid.New()
	f.exec(`INSERT INTO workspaces (id, name, slug) VALUES ($1, $2, $2)`, id, slug)
	return id
}

func (f *fixture) user(ws uuid.UUID, role string) uuid.UUID {
	id := uuid.New()
	f.exec(`INSERT INTO users (id, email, password_hash, display_name) VALUES ($1, $2, 'x', $3)`, id, id.String()+"@example.test", strings.ToUpper(role[:1])+role[1:])
	f.exec(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`, ws, id, role)
	return id
}

func (f *fixture) bot(name string) uuid.UUID {
	id := uuid.New()
	f.exec(`INSERT INTO bots (id, workspace_id, name, avatar_seed, llm_mode, llm_provider, llm_model, owner_user_id) VALUES ($1, $2, $3, $4, 'cli', 'openrouter', 'test/model', $5)`, id, f.ws, name, strings.ToLower(name), f.owner)
	f.exec(`INSERT INTO environments (bot_id, driver, status) VALUES ($1, 'docker', 'running')`, id)
	return id
}

func (f *fixture) secret(domain, value string) uuid.UUID {
	id := uuid.New()
	env, err := f.ring.Encrypt([]byte(value), secrets.SecretAAD(f.ws, "workspace", id))
	if err != nil {
		f.t.Fatal(err)
	}
	f.exec(`INSERT INTO workspace_secrets (id, workspace_id, name, domain_match, auth_scheme, kek_id, wrapped_dek, encrypted_value, masked_preview)
		VALUES ($1, $2, $3, $4, 'bearer', $5, $6, $7, '****')`, id, f.ws, "token-"+id.String()[:8], domain, env.KeyID, env.WrappedDEK, env.Ciphertext)
	return id
}

func (f *fixture) start(issue int) uuid.UUID {
	f.t.Helper()
	id, err := f.engine.Start(f.ctx, f.ws, f.owner, f.line, issue)
	if err != nil {
		f.t.Fatalf("start run: %v", err)
	}
	f.advance(id)
	return id
}

func (f *fixture) advance(run uuid.UUID) {
	f.t.Helper()
	if err := f.engine.Advance(f.ctx, f.ws, run); err != nil {
		f.t.Fatalf("advance: %v", err)
	}
}

type state struct {
	status, wait, step, phase, feedback, head string
	visit                                     int
}

func (f *fixture) state(run uuid.UUID) state {
	f.t.Helper()
	var s state
	if err := f.pool.QueryRow(f.ctx, `SELECT status, wait_reason, step_key, phase, feedback, head_sha, visit FROM build_runs WHERE id = $1`, run).
		Scan(&s.status, &s.wait, &s.step, &s.phase, &s.feedback, &s.head, &s.visit); err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *fixture) want(run uuid.UUID, status, wait, step string) {
	f.t.Helper()
	if s := f.state(run); s.status != status || s.wait != wait || s.step != step {
		f.t.Fatalf("run = %+v, want %s/%s at %s", s, status, wait, step)
	}
}

// lastTurn is the newest queued turn. It checks the bot that got it.
func (f *fixture) lastTurn(bot uuid.UUID) uuid.UUID {
	f.t.Helper()
	f.queue.mu.Lock()
	defer f.queue.mu.Unlock()
	if len(f.queue.turns) == 0 {
		f.t.Fatal("no turn queued")
	}
	last := f.queue.turns[len(f.queue.turns)-1]
	if last.bot != bot {
		f.t.Fatalf("turn went to %s, want %s", last.bot, bot)
	}
	return last.turn
}

func (f *fixture) turns() int {
	f.queue.mu.Lock()
	defer f.queue.mu.Unlock()
	return len(f.queue.turns)
}

// work runs fn while the turn is running, then ends the turn with status.
func (f *fixture) work(turn uuid.UUID, status string, fn func()) {
	f.t.Helper()
	f.exec(`UPDATE bot_turns SET status = 'running' WHERE id = $1`, turn)
	if fn != nil {
		fn()
	}
	f.exec(`UPDATE bot_turns SET status = $2, error_code = CASE WHEN $2 = 'failed' THEN 'engine.provider_failed' ELSE '' END WHERE id = $1`, turn, status)
}

func (f *fixture) call(bot, turn uuid.UUID, name string, args map[string]any) (string, error) {
	f.t.Helper()
	args["turn_id"] = turn
	raw, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.tools.Call(f.ctx, f.ws, bot, name, raw)
}

func (f *fixture) mustCall(bot, turn uuid.UUID, name string, args map[string]any) {
	f.t.Helper()
	if _, err := f.call(bot, turn, name, args); err != nil {
		f.t.Fatalf("%s: %v", name, err)
	}
}

func (f *fixture) decision(run uuid.UUID) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `SELECT id FROM build_run_decisions WHERE run_id = $1 AND status = 'pending'`, run).Scan(&id); err != nil {
		f.t.Fatalf("pending approval: %v", err)
	}
	return id
}

var plan = map[string]any{"summary": "Plan done.", "acceptance_criteria": []string{"CSV has a header", "Empty period gives header only"}, "test_plan": "Unit tests."}

func (f *fixture) planned(run uuid.UUID) {
	f.t.Helper()
	turn := f.lastTurn(f.lead)
	f.work(turn, "completed", func() { f.mustCall(f.lead, turn, buildruns.ToolSubmitResult, plan) })
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitApproval, "plan")
	if err := f.engine.Decide(f.ctx, f.ws, f.member, run, f.decision(run), true, ""); err != nil {
		f.t.Fatalf("approve plan: %v", err)
	}
	f.advance(run)
	f.want(run, buildruns.StatusRunning, "", "build")
}

func (f *fixture) built(run uuid.UUID, bot uuid.UUID) {
	f.t.Helper()
	turn := f.lastTurn(bot)
	f.work(turn, "completed", func() {
		f.mustCall(bot, turn, buildruns.ToolSubmitResult, map[string]any{"summary": "Built.", "merge_request": 7})
	})
	f.advance(run)
}

func TestRunHappyPath(t *testing.T) {
	f := newFixture(t, nil)
	f.host.mr = githost.MergeRequest{Number: 7, URL: "https://gitlab.com/odoo/addons/-/merge_requests/7", Open: true, SourceBranch: "botbox/482-export", HeadSHA: headA}
	run := f.start(482)
	f.want(run, buildruns.StatusRunning, "", "plan")
	if f.host.token != "glpat-secret-token" {
		t.Fatalf("host token = %q", f.host.token)
	}
	var prompt string
	if err := f.pool.QueryRow(f.ctx, `SELECT continuation_prompt FROM bot_turns WHERE id = $1`, f.lastTurn(f.lead)).Scan(&prompt); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Issue #482: Export invoices as CSV", "Add a CSV export.", f.lastTurn(f.lead).String(), "acceptance_criteria", "a person approves"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("plan prompt misses %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "glpat") || strings.Contains(prompt, "{{turn_id}}") {
		t.Error("plan prompt leaks the token or a placeholder")
	}
	f.planned(run)

	// The build waits for CI and passes once the job is green.
	f.built(run, f.dev)
	f.want(run, buildruns.StatusRunning, "", "build")
	if s := f.state(run); s.phase != "check" || s.head != headA {
		t.Fatalf("run after build = %+v", s)
	}
	f.host.checks = githost.Checks{Found: true, Finished: true, Checks: []githost.Check{{Name: "test", State: githost.CheckSuccess}}}
	f.host.changes = []githost.Change{{Path: "addons/invoice/export.py", Additions: 30}}
	f.advance(run)
	f.want(run, buildruns.StatusRunning, "", "review")

	// The reviewer never wrote code in the run.
	review := f.lastTurn(f.reviewer)
	f.work(review, "completed", func() {
		f.mustCall(f.reviewer, review, buildruns.ToolSubmitReview, map[string]any{"summary": "Good.", "commit_sha": headA, "verdict": "approve",
			"evidence": []map[string]string{{"criterion": "CSV has a header", "evidence": "test_header"}, {"criterion": "Empty period gives header only", "evidence": "test_empty"}}})
	})
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitApproval, "merge")
	if err := f.engine.Decide(f.ctx, f.ws, f.admin, run, f.decision(run), true, "Ship it"); err != nil {
		t.Fatalf("approve merge: %v", err)
	}
	f.advance(run)
	f.want(run, buildruns.StatusSucceeded, "", "merge")
	if len(f.host.merged) != 1 || f.host.merged[0] != headA {
		t.Fatalf("merges = %v, want one at %s", f.host.merged, headA)
	}
	d, err := f.engine.Get(f.ctx, f.ws, run)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(d.MergeRequestURL, "/odoo/addons/-/merge_requests/7") || len(d.Steps) != 4 || d.Steps[3].State != "done" || len(d.Events) == 0 {
		t.Errorf("detail = %+v", d)
	}
	// A finished run does not move any more.
	f.advance(run)
	if n := f.count(`SELECT count(*) FROM bot_turns WHERE status = 'queued'`); n != 0 {
		t.Errorf("queued turns after success = %d", n)
	}
	if n := f.count(`SELECT count(*) FROM messages WHERE content LIKE '%glpat%'`); n != 0 {
		t.Errorf("messages with the token = %d", n)
	}
}

func TestFailedGatesGoBackAndStopAfterAttempts(t *testing.T) {
	f := newFixture(t, nil)
	f.host.mr = githost.MergeRequest{Number: 7, Open: true, SourceBranch: "b", HeadSHA: headA}
	run := f.start(482)
	f.planned(run)
	f.built(run, f.dev)
	f.host.checks = githost.Checks{Found: true, Finished: true, Checks: []githost.Check{{Name: "test", State: githost.CheckFailed}}}
	f.advance(run)
	s := f.state(run)
	if s.status != buildruns.StatusRunning || s.step != "build" || !strings.Contains(s.feedback, "test failed") {
		t.Fatalf("after failed CI = %+v", s)
	}
	// The feedback reaches the next prompt.
	var prompt string
	if err := f.pool.QueryRow(f.ctx, `SELECT continuation_prompt FROM bot_turns WHERE id = $1`, f.lastTurn(f.dev)).Scan(&prompt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "test failed") || !strings.Contains(prompt, "attempt 2 of 2") {
		t.Errorf("retry prompt:\n%s", prompt)
	}
	// A protected file fails the second attempt, and that was the last one.
	f.host.mr.HeadSHA = headB
	f.host.checks = githost.Checks{Found: true, Finished: true, Checks: []githost.Check{{Name: "test", State: githost.CheckSuccess}}}
	f.host.changes = []githost.Change{{Path: "deploy/prod/values.yaml", Additions: 1}}
	f.built(run, f.dev)
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitAttempts, "build")
	if !strings.Contains(f.state(run).feedback, "deploy/prod/values.yaml") {
		t.Errorf("feedback = %q", f.state(run).feedback)
	}
	// Only the people who manage the line can let it try again.
	if err := f.engine.Resume(f.ctx, f.ws, f.member, run, buildruns.ResumeInput{}); !errors.Is(err, buildruns.ErrForbidden) {
		t.Errorf("resume by member = %v, want forbidden", err)
	}
	if err := f.engine.Resume(f.ctx, f.ws, f.alien, run, buildruns.ResumeInput{}); !errors.Is(err, buildruns.ErrNotFound) {
		t.Errorf("resume from another workspace = %v, want not found", err)
	}
	before := f.turns()
	if err := f.engine.Resume(f.ctx, f.ws, f.owner, run, buildruns.ResumeInput{}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if f.turns() != before+1 {
		t.Fatalf("resume queued %d turns", f.turns()-before)
	}
	f.want(run, buildruns.StatusRunning, "", "build")
}

func TestReviewAndApprovalHoldForOneCommit(t *testing.T) {
	f := newFixture(t, nil)
	f.host.mr = githost.MergeRequest{Number: 7, Open: true, SourceBranch: "b", HeadSHA: headA}
	f.host.checks = githost.Checks{Found: true, Finished: true, Checks: []githost.Check{{Name: "test", State: githost.CheckSuccess}}}
	run := f.start(482)
	f.planned(run)
	f.built(run, f.dev)
	f.advance(run)
	f.want(run, buildruns.StatusRunning, "", "review")

	// A review of an older commit does not count.
	review := f.lastTurn(f.reviewer)
	f.host.mr.HeadSHA = headB
	f.work(review, "completed", func() {
		f.mustCall(f.reviewer, review, buildruns.ToolSubmitReview, map[string]any{"summary": "Fine.", "commit_sha": headA, "verdict": "approve",
			"evidence": []map[string]string{{"criterion": "CSV has a header", "evidence": "x"}, {"criterion": "Empty period gives header only", "evidence": "y"}}})
	})
	f.advance(run)
	if s := f.state(run); s.step != "build" || !strings.Contains(s.feedback, "aaaaaaaa") {
		t.Fatalf("after stale review = %+v", s)
	}

	// An approval for the merge expires when a new commit appears.
	f.built(run, f.dev)
	f.advance(run)
	review = f.lastTurn(f.reviewer)
	f.work(review, "completed", func() {
		f.mustCall(f.reviewer, review, buildruns.ToolSubmitReview, map[string]any{"summary": "Fine.", "commit_sha": headB, "verdict": "approve",
			"evidence": []map[string]string{{"criterion": "CSV has a header", "evidence": "x"}, {"criterion": "Empty period gives header only", "evidence": "y"}}})
	})
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitApproval, "merge")
	old := f.decision(run)
	f.host.mr.HeadSHA = "cccccccccccccccccccccccccccccccccccccccc"
	f.advance(run)
	if err := f.engine.Decide(f.ctx, f.ws, f.member, run, old, true, ""); !errors.Is(err, buildruns.ErrState) {
		t.Fatalf("approve an old commit = %v, want state error", err)
	}
	if n := f.count(`SELECT count(*) FROM build_run_decisions WHERE run_id = $1 AND status = 'expired'`, run); n != 1 {
		t.Errorf("expired approvals = %d", n)
	}
	if len(f.host.merged) != 0 {
		t.Fatalf("merged without approval: %v", f.host.merged)
	}
	// Viewers and people outside the chat cannot approve; a rejection goes back.
	current := f.decision(run)
	for _, user := range []uuid.UUID{f.viewer, f.outsider} {
		if err := f.engine.Decide(f.ctx, f.ws, user, run, current, true, ""); !errors.Is(err, buildruns.ErrForbidden) {
			t.Errorf("approve by %s = %v, want forbidden", user, err)
		}
	}
	if err := f.engine.Decide(f.ctx, f.ws, f.member, run, current, false, "Not with ghp_1234567890abcdefghij"); !errors.Is(err, buildruns.ErrSecret) {
		t.Errorf("comment with a token = %v, want secret error", err)
	}
	if err := f.engine.Decide(f.ctx, f.ws, f.member, run, current, false, "Wrong column order"); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Decide(f.ctx, f.ws, f.member, run, current, true, ""); !errors.Is(err, buildruns.ErrState) {
		t.Errorf("second decision = %v, want state error", err)
	}
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitAttempts, "merge")
	if !strings.Contains(f.state(run).feedback, "Wrong column order") {
		t.Errorf("feedback = %q", f.state(run).feedback)
	}
}

func TestQuestionsReachTheBotThatAsked(t *testing.T) {
	f := newFixture(t, nil)
	run := f.start(482)
	turn := f.lastTurn(f.lead)
	var question uuid.UUID
	f.work(turn, "completed", func() {
		out, err := f.call(f.lead, turn, buildruns.ToolAskPeople, map[string]any{"question": "Semicolon or comma?", "options": []string{"Comma", "Semicolon"}})
		if err != nil || !strings.Contains(out, "End your turn") {
			t.Fatalf("ask = %q %v", out, err)
		}
		for i := 0; i < 2; i++ {
			f.mustCall(f.lead, turn, buildruns.ToolAskPeople, map[string]any{"question": "More?"})
		}
		if _, err := f.call(f.lead, turn, buildruns.ToolAskPeople, map[string]any{"question": "Too many?"}); !errors.Is(err, buildruns.ErrToolLimit) {
			t.Errorf("fourth question = %v, want limit", err)
		}
	})
	if n := f.count(`SELECT count(*) FROM messages WHERE kind = 'build_card' AND content LIKE '%@Member%Semicolon or comma?%'`); n != 1 {
		t.Errorf("question cards = %d", n)
	}
	if n := f.count(`SELECT count(*) FROM notifications WHERE user_id = $1 AND kind = 'mention'`, f.member); n == 0 {
		t.Error("the member was not notified")
	}
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitQuestion, "plan")
	rows, err := f.pool.Query(f.ctx, `SELECT id FROM build_run_questions WHERE run_id = $1 ORDER BY created_at`, run)
	if err != nil {
		t.Fatal(err)
	}
	var ids []uuid.UUID
	for rows.Next() {
		_ = rows.Scan(&question)
		ids = append(ids, question)
	}
	rows.Close()
	if err := f.engine.Answer(f.ctx, f.ws, f.viewer, run, ids[0], "Comma"); !errors.Is(err, buildruns.ErrForbidden) {
		t.Errorf("answer by viewer = %v", err)
	}
	if err := f.engine.Answer(f.ctx, f.ws, f.outsider, run, ids[0], "Comma"); !errors.Is(err, buildruns.ErrForbidden) {
		t.Errorf("answer from outside the chat = %v", err)
	}
	if err := f.engine.Answer(f.ctx, f.ws, f.member, run, ids[0], " "); !errors.Is(err, buildruns.ErrValidation) {
		t.Errorf("blank answer = %v", err)
	}
	if err := f.engine.Answer(f.ctx, f.ws, f.member, run, uuid.New(), "x"); !errors.Is(err, buildruns.ErrNotFound) {
		t.Errorf("unknown question = %v", err)
	}
	before := f.turns()
	for _, id := range ids[:2] {
		if err := f.engine.Answer(f.ctx, f.ws, f.member, run, id, "Comma"); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.engine.Answer(f.ctx, f.ws, f.member, run, ids[0], "Again"); !errors.Is(err, buildruns.ErrState) {
		t.Errorf("second answer = %v", err)
	}
	f.advance(run)
	if f.turns() != before {
		t.Fatal("bot resumed before every question had an answer")
	}
	if err := f.engine.Answer(f.ctx, f.ws, f.admin, run, ids[2], "No"); err != nil {
		t.Fatalf("admin outside the chat answers: %v", err)
	}
	f.advance(run)
	f.want(run, buildruns.StatusRunning, "", "plan")
	answer := f.lastTurn(f.lead)
	var prompt string
	if err := f.pool.QueryRow(f.ctx, `SELECT continuation_prompt FROM bot_turns WHERE id = $1`, answer).Scan(&prompt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "Semicolon or comma?") || !strings.Contains(prompt, "Answer from Member: Comma") || !strings.Contains(prompt, answer.String()) {
		t.Errorf("answer prompt:\n%s", prompt)
	}
}

func TestNudgeThenFailWithoutResult(t *testing.T) {
	f := newFixture(t, nil)
	run := f.start(482)
	f.work(f.lastTurn(f.lead), "completed", nil)
	f.advance(run)
	nudge := f.lastTurn(f.lead)
	var purpose string
	if err := f.pool.QueryRow(f.ctx, `SELECT purpose FROM build_run_turns WHERE turn_id = $1`, nudge).Scan(&purpose); err != nil || purpose != "nudge" {
		t.Fatalf("second turn = %q %v", purpose, err)
	}
	f.work(nudge, "completed", nil)
	f.advance(run)
	// The plan allows two attempts, so the step starts again with a reason.
	s := f.state(run)
	if s.step != "plan" || s.visit != 2 || !strings.Contains(s.feedback, "without reporting a result") {
		t.Fatalf("after two empty turns = %+v", s)
	}
}

func TestToolsOnlyWorkInTheirRunningStep(t *testing.T) {
	f := newFixture(t, nil)
	run := f.start(482)
	turn := f.lastTurn(f.lead)
	// The turn is still queued.
	if _, err := f.call(f.lead, turn, buildruns.ToolSubmitResult, map[string]any{"summary": "x"}); !errors.Is(err, buildruns.ErrToolUnavailable) {
		t.Errorf("queued turn = %v", err)
	}
	f.exec(`UPDATE bot_turns SET status = 'running' WHERE id = $1`, turn)
	for name, tc := range map[string]struct {
		bot  uuid.UUID
		tool string
		args map[string]any
		want error
	}{
		"other bot":          {f.dev, buildruns.ToolSubmitResult, map[string]any{"summary": "x"}, buildruns.ErrToolUnavailable},
		"review in plan":     {f.lead, buildruns.ToolSubmitReview, map[string]any{"summary": "x", "commit_sha": headA, "verdict": "approve"}, buildruns.ErrToolArguments},
		"no summary":         {f.lead, buildruns.ToolSubmitResult, map[string]any{}, buildruns.ErrToolArguments},
		"unknown field":      {f.lead, buildruns.ToolSubmitResult, map[string]any{"summary": "x", "branch": "main"}, buildruns.ErrToolArguments},
		"long summary":       {f.lead, buildruns.ToolSubmitResult, map[string]any{"summary": strings.Repeat("x", 2001)}, buildruns.ErrToolArguments},
		"bad merge request":  {f.lead, buildruns.ToolSubmitResult, map[string]any{"summary": "x", "merge_request": 0}, buildruns.ErrToolArguments},
		"secret in summary":  {f.lead, buildruns.ToolSubmitResult, map[string]any{"summary": "use glpat-secret-token"}, buildruns.ErrToolSecret},
		"token in question":  {f.lead, buildruns.ToolAskPeople, map[string]any{"question": "Is ghp_1234567890abcdefghij right?"}, buildruns.ErrToolSecret},
		"too many options":   {f.lead, buildruns.ToolAskPeople, map[string]any{"question": "x", "options": []string{"a", "b", "c", "d", "e"}}, buildruns.ErrToolArguments},
		"not a turn of runs": {f.lead, buildruns.ToolSubmitResult, map[string]any{"summary": "x", "turn_id": uuid.New()}, buildruns.ErrToolUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			id := turn
			if v, ok := tc.args["turn_id"].(uuid.UUID); ok {
				id = v
			}
			if _, err := f.call(tc.bot, id, tc.tool, tc.args); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
	// Another workspace never reaches the run.
	raw, _ := json.Marshal(map[string]any{"summary": "x", "turn_id": turn})
	if _, err := f.tools.Call(f.ctx, f.other, f.lead, buildruns.ToolSubmitResult, raw); !errors.Is(err, buildruns.ErrToolUnavailable) {
		t.Errorf("other workspace = %v", err)
	}
	if got := (buildruns.Tools{}).Result("", errors.New("pq: secret detail")); strings.Contains(got, "pq") {
		t.Errorf("internal error reached the model: %q", got)
	}
	// After the step moved on, the old turn cannot report any more.
	f.mustCall(f.lead, turn, buildruns.ToolSubmitResult, plan)
	f.exec(`UPDATE bot_turns SET status = 'completed' WHERE id = $1`, turn)
	f.advance(run)
	f.exec(`UPDATE bot_turns SET status = 'running' WHERE id = $1`, turn)
	if _, err := f.call(f.lead, turn, buildruns.ToolSubmitResult, plan); !errors.Is(err, buildruns.ErrToolUnavailable) {
		t.Errorf("turn of an old phase = %v", err)
	}
}

func TestStartRejections(t *testing.T) {
	f := newFixture(t, nil)
	for name, tc := range map[string]struct {
		user  uuid.UUID
		issue int
		want  error
	}{
		"closed issue":      {f.owner, 483, buildruns.ErrIssueClosed},
		"unknown issue":     {f.owner, 999, buildruns.ErrIssueClosed},
		"zero":              {f.owner, 0, buildruns.ErrValidation},
		"member":            {f.member, 482, buildruns.ErrForbidden},
		"viewer":            {f.viewer, 482, buildruns.ErrForbidden},
		"another workspace": {f.alien, 482, buildruns.ErrNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := f.engine.Start(f.ctx, f.ws, tc.user, f.line, tc.issue); !errors.Is(err, tc.want) {
				t.Errorf("start = %v, want %v", err, tc.want)
			}
		})
	}
	f.start(482)
	if _, err := f.engine.Start(f.ctx, f.ws, f.admin, f.line, 482); !errors.Is(err, buildruns.ErrIssueBusy) {
		t.Errorf("second run for the issue = %v", err)
	}
	f.host.issueErr = githost.ErrUnavailable
	if _, err := f.engine.Start(f.ctx, f.ws, f.owner, f.line, 484); !errors.Is(err, githost.ErrUnavailable) {
		t.Errorf("host down = %v", err)
	}
	f.exec(`UPDATE build_lines SET git_token_secret_id = NULL WHERE id = $1`, f.line)
	if _, err := f.engine.Start(f.ctx, f.ws, f.owner, f.line, 484); !errors.Is(err, buildruns.ErrNotReady) {
		t.Errorf("no token = %v", err)
	}
	if n := f.count(`SELECT count(*) FROM build_runs`); n != 1 {
		t.Errorf("runs = %d, want 1", n)
	}
}

func TestLimitsStopTheRun(t *testing.T) {
	f := newFixture(t, func(in *buildlines.Input) { in.MaxParallelRuns = 1 })
	first := f.start(482)
	second, err := f.engine.Start(f.ctx, f.ws, f.owner, f.line, 484)
	if err != nil {
		t.Fatal(err)
	}
	f.advance(second)
	f.want(second, buildruns.StatusQueued, "", "")

	// No free bot: the step waits and goes on once a computer runs again.
	f.exec(`UPDATE environments SET status = 'stopped' WHERE bot_id = $1`, f.lead)
	f.exec(`UPDATE bot_turns SET status = 'failed', error_code = 'engine.provider_failed' WHERE bot_id = $1`, f.lead)
	f.advance(first)
	f.want(first, buildruns.StatusWaiting, buildruns.WaitTurnFailed, "plan")
	if err := f.engine.Resume(f.ctx, f.ws, f.owner, first, buildruns.ResumeInput{}); err != nil {
		t.Fatal(err)
	}
	f.want(first, buildruns.StatusWaiting, buildruns.WaitNoBot, "plan")
	f.advance(first)
	f.want(first, buildruns.StatusWaiting, buildruns.WaitNoBot, "plan")
	f.exec(`UPDATE environments SET status = 'running' WHERE bot_id = $1`, f.lead)
	f.advance(first)
	f.want(first, buildruns.StatusRunning, "", "plan")

	// Budget: spend at the limit stops the run; resuming needs a higher budget.
	turn := f.lastTurn(f.lead)
	f.exec(`UPDATE build_runs SET budget_micros = 1000 WHERE id = $1`, first)
	f.exec(`INSERT INTO usage_records (workspace_id, bot_id, turn_id, request_id, source, provider, model, input_tokens, output_tokens, cache_tokens, cost_micros) VALUES ($1, $2, $3, gen_random_uuid(), 'proxy_meter', 'openrouter', 'test/model', 1, 1, 0, 1000)`, f.ws, f.lead, turn)
	f.advance(first)
	f.want(first, buildruns.StatusWaiting, buildruns.WaitBudget, "plan")
	low := int64(500)
	if err := f.engine.Resume(f.ctx, f.ws, f.owner, first, buildruns.ResumeInput{BudgetMicros: &low}); !errors.Is(err, buildruns.ErrValidation) {
		t.Errorf("budget below spend = %v", err)
	}
	if err := f.engine.Resume(f.ctx, f.ws, f.owner, first, buildruns.ResumeInput{RemoveBudget: true}); err != nil {
		t.Fatal(err)
	}

	// Time: the deadline stops the run.
	f.now = f.now.Add(9 * time.Hour)
	f.advance(first)
	f.want(first, buildruns.StatusWaiting, buildruns.WaitTime, "plan")
	if err := f.engine.Resume(f.ctx, f.ws, f.owner, first, buildruns.ResumeInput{}); err != nil {
		t.Fatal(err)
	}

	// Cancelling stops the turns and lets the queued run start.
	if err := f.engine.Cancel(f.ctx, f.ws, f.owner, first); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Cancel(f.ctx, f.ws, f.owner, first); !errors.Is(err, buildruns.ErrState) {
		t.Errorf("second cancel = %v", err)
	}
	if n := f.count(`SELECT count(*) FROM bot_turns t JOIN build_run_turns rt ON rt.turn_id = t.id WHERE rt.run_id = $1 AND t.status = 'queued'`, first); n != 0 {
		t.Errorf("queued turns after cancel = %d", n)
	}
	f.advance(second)
	f.want(second, buildruns.StatusRunning, "", "plan")
}

func TestGitHostTroubles(t *testing.T) {
	f := newFixture(t, nil)
	f.host.mr = githost.MergeRequest{Number: 7, Open: true, SourceBranch: "b", HeadSHA: headA}
	run := f.start(482)
	f.planned(run)
	// A host that is down uses no attempt.
	f.host.mrErr = githost.ErrUnavailable
	f.built(run, f.dev)
	f.advance(run)
	if s := f.state(run); s.status != buildruns.StatusRunning || s.phase != "check" || s.step != "build" {
		t.Fatalf("host down = %+v", s)
	}
	// A rejected token needs a person.
	f.host.mrErr = githost.ErrUnauthorized
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitGitHost, "build")
	f.host.mrErr = nil
	f.host.checks = githost.Checks{Found: true, Finished: true, Checks: []githost.Check{{Name: "other", State: githost.CheckSuccess}}}
	f.advance(run)
	// The required job never ran in a finished pipeline.
	if s := f.state(run); !strings.Contains(s.feedback, "test did not run") {
		t.Fatalf("missing job = %+v", s)
	}
	// A wrong merge request number fails the gate.
	f.host.mr.Number = 8
	f.built(run, f.dev)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitAttempts, "build")
	if !strings.Contains(f.state(run).feedback, "does not know this merge request") {
		t.Errorf("feedback = %q", f.state(run).feedback)
	}
}

func TestMergeConflictFailsTheMergeStep(t *testing.T) {
	f := newFixture(t, func(in *buildlines.Input) {
		in.Definition.Steps = append(in.Definition.Steps[:2], in.Definition.Steps[3])
		in.Definition.Steps[2].MaxAttempts = 2
	})
	f.host.mr = githost.MergeRequest{Number: 7, Open: true, SourceBranch: "b", HeadSHA: headA}
	f.host.checks = githost.Checks{Found: true, Finished: true, Checks: []githost.Check{{Name: "test", State: githost.CheckSuccess}}}
	f.host.mergeErr = githost.ErrConflict
	run := f.start(482)
	f.planned(run)
	f.built(run, f.dev)
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitApproval, "merge")
	if err := f.engine.Decide(f.ctx, f.ws, f.member, run, f.decision(run), true, ""); err != nil {
		t.Fatal(err)
	}
	f.advance(run)
	if s := f.state(run); s.step != "build" || !strings.Contains(s.feedback, "refused the merge") {
		rows, _ := f.pool.Query(f.ctx, `SELECT actor || ': ' || text FROM build_run_events WHERE run_id = $1 ORDER BY id`, run)
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			t.Log(line)
		}
		rows.Close()
		t.Fatalf("after conflict = %+v", s)
	}
}

func TestListAndOtherWorkspaces(t *testing.T) {
	f := newFixture(t, nil)
	run := f.start(482)
	rows, err := f.engine.List(f.ctx, f.ws, &f.line, true)
	if err != nil || len(rows) != 1 || rows[0].LineName != "Feature delivery" || buildruns.StepName(rows[0]) != "Plan" {
		t.Fatalf("list = %+v %v", rows, err)
	}
	if rows, err := f.engine.List(f.ctx, f.other, nil, false); err != nil || len(rows) != 0 {
		t.Errorf("other workspace sees %d runs", len(rows))
	}
	if _, err := f.engine.Get(f.ctx, f.other, run); !errors.Is(err, buildruns.ErrNotFound) {
		t.Errorf("get from other workspace = %v", err)
	}
	if err := f.engine.Cancel(f.ctx, f.other, f.alien, run); !errors.Is(err, buildruns.ErrNotFound) {
		t.Errorf("cancel from other workspace = %v", err)
	}
	if _, err := f.engine.Issues(f.ctx, f.ws, f.member, f.line, ""); !errors.Is(err, buildruns.ErrForbidden) {
		t.Errorf("issues for a member = %v", err)
	}
	issues, err := f.engine.Issues(f.ctx, f.ws, f.owner, f.line, "")
	if err != nil || len(issues) != 2 {
		t.Errorf("open issues = %d %v", len(issues), err)
	}
	// A line with an unfinished run cannot be deleted.
	if err := (buildlines.Service{Pool: f.pool, Ring: f.ring}).Delete(f.ctx, f.ws, f.owner, f.line); !errors.Is(err, buildlines.ErrBusy) {
		t.Errorf("delete busy line = %v", err)
	}
	if err := f.engine.Cancel(f.ctx, f.ws, f.owner, run); err != nil {
		t.Fatal(err)
	}
	if err := (buildlines.Service{Pool: f.pool, Ring: f.ring}).Delete(f.ctx, f.ws, f.owner, f.line); err != nil {
		t.Errorf("delete idle line = %v", err)
	}
	if n := f.count(`SELECT count(*) FROM build_runs`); n != 0 {
		t.Errorf("runs after line delete = %d", n)
	}
}

func TestQueueFailureRollsBack(t *testing.T) {
	f := newFixture(t, nil)
	f.queue.err = errors.New("nats down")
	id, err := f.engine.Start(f.ctx, f.ws, f.owner, f.line, 482)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Advance(f.ctx, f.ws, id); err == nil {
		t.Fatal("advance with a broken queue succeeded")
	}
	f.want(id, buildruns.StatusQueued, "", "")
	if n := f.count(`SELECT count(*) FROM bot_turns`); n != 0 {
		t.Errorf("turns after failed queue = %d", n)
	}
	f.queue.err = nil
	f.advance(id)
	f.want(id, buildruns.StatusRunning, "", "plan")
}

func (f *fixture) prompt(turn uuid.UUID) string {
	f.t.Helper()
	var prompt string
	if err := f.pool.QueryRow(f.ctx, `SELECT continuation_prompt FROM bot_turns WHERE id = $1`, turn).Scan(&prompt); err != nil {
		f.t.Fatal(err)
	}
	return prompt
}

func TestLeadSplitsAStep(t *testing.T) {
	f := newFixture(t, func(in *buildlines.Input) { in.Definition.Steps[1].Split = true })
	f.host.mr = githost.MergeRequest{Number: 7, Open: true, SourceBranch: "botbox/482", HeadSHA: headA}
	f.host.checks = githost.Checks{Found: true, Finished: true, Checks: []githost.Check{{Name: "test", State: githost.CheckSuccess}}}
	run := f.start(482)
	// The plan step is not split, so assign_subtasks is not available there.
	plan := f.lastTurn(f.lead)
	f.exec(`UPDATE bot_turns SET status = 'running' WHERE id = $1`, plan)
	if _, err := f.call(f.lead, plan, buildruns.ToolAssignParts, map[string]any{"parts": []map[string]string{{"title": "x", "instructions": "y"}}}); !errors.Is(err, buildruns.ErrToolUnavailable) {
		t.Errorf("split in a plain step = %v", err)
	}
	f.exec(`UPDATE bot_turns SET status = 'queued' WHERE id = $1`, plan)
	f.planned(run)
	if s := f.state(run); s.phase != "split" {
		t.Fatalf("build step = %+v, want split", s)
	}
	split := f.lastTurn(f.lead)
	if p := f.prompt(split); !strings.Contains(p, "1 to 2 parts") || !strings.Contains(p, "assign_subtasks") {
		t.Errorf("split prompt:\n%s", p)
	}
	parts := map[string]any{"parts": []map[string]string{
		{"title": "CSV writer", "instructions": "Write the CSV writer."},
		{"title": "Export button", "instructions": "Add the button."},
	}}
	f.work(split, "completed", func() {
		if _, err := f.call(f.lead, split, buildruns.ToolSubmitResult, map[string]any{"summary": "x"}); !errors.Is(err, buildruns.ErrToolArguments) {
			t.Errorf("result during split = %v", err)
		}
		three := map[string]any{"parts": []map[string]string{{"title": "a", "instructions": "a"}, {"title": "b", "instructions": "b"}, {"title": "c", "instructions": "c"}}}
		if _, err := f.call(f.lead, split, buildruns.ToolAssignParts, three); !errors.Is(err, buildruns.ErrToolArguments) {
			t.Errorf("more parts than bots = %v", err)
		}
		if _, err := f.call(f.lead, split, buildruns.ToolAssignParts, map[string]any{"parts": []map[string]string{{"title": "a", "instructions": "use ghp_1234567890abcdefghij"}}}); !errors.Is(err, buildruns.ErrToolSecret) {
			t.Errorf("secret in a part = %v", err)
		}
		f.mustCall(f.lead, split, buildruns.ToolAssignParts, parts)
		if _, err := f.call(f.lead, split, buildruns.ToolAssignParts, parts); !errors.Is(err, buildruns.ErrToolPartsNamed) {
			t.Errorf("second split = %v", err)
		}
	})
	before := f.turns()
	f.advance(run)
	if f.turns() != before+2 {
		t.Fatalf("part turns = %d, want 2", f.turns()-before)
	}
	f.queue.mu.Lock()
	first, second := f.queue.turns[before], f.queue.turns[before+1]
	f.queue.mu.Unlock()
	// Two parts go to two bots, each with its own branch.
	if first.bot == second.bot {
		t.Fatalf("both parts went to %s", first.bot)
	}
	if p := f.prompt(first.turn); !strings.Contains(p, "botbox/482-export-invoices-as-csv-part-1") || !strings.Contains(p, "CSV writer") || !strings.Contains(p, "do not open a merge request") {
		t.Errorf("part prompt:\n%s", p)
	}
	f.work(first.turn, "completed", func() {
		f.mustCall(first.bot, first.turn, buildruns.ToolSubmitResult, map[string]any{"summary": "Writer on part-1."})
	})
	f.work(second.turn, "completed", nil)
	f.advance(run)
	// The part without a result gets one reminder; the lead waits.
	nudge := f.lastTurn(second.bot)
	if s := f.state(run); s.phase != "work" {
		t.Fatalf("after one part = %+v", s)
	}
	f.work(nudge, "completed", func() {
		f.mustCall(second.bot, nudge, buildruns.ToolSubmitResult, map[string]any{"summary": "Button on part-2."})
	})
	f.advance(run)
	if s := f.state(run); s.phase != "integrate" {
		t.Fatalf("after all parts = %+v", s)
	}
	merge := f.lastTurn(f.lead)
	if p := f.prompt(merge); !strings.Contains(p, "part-1: Writer on part-1.") || !strings.Contains(p, "part-2: Button on part-2.") {
		t.Errorf("merge prompt:\n%s", p)
	}
	// A part turn cannot report while the lead merges.
	f.exec(`UPDATE bot_turns SET status = 'running' WHERE id = $1`, first.turn)
	if _, err := f.call(first.bot, first.turn, buildruns.ToolSubmitResult, map[string]any{"summary": "late"}); !errors.Is(err, buildruns.ErrToolUnavailable) {
		t.Errorf("late part result = %v", err)
	}
	f.exec(`UPDATE bot_turns SET status = 'completed' WHERE id = $1`, first.turn)
	d, err := f.engine.Get(f.ctx, f.ws, run)
	if err != nil || len(d.Parts) != 2 || d.Parts[0].State != "done" || d.Parts[1].BotName == "" {
		t.Fatalf("parts on the run page = %+v %v", d.Parts, err)
	}
	f.work(merge, "completed", func() {
		f.mustCall(f.lead, merge, buildruns.ToolSubmitResult, map[string]any{"summary": "Merged.", "merge_request": 7})
	})
	f.advance(run)
	f.want(run, buildruns.StatusRunning, "", "review")
}

func TestSplitWithoutPartsFails(t *testing.T) {
	f := newFixture(t, func(in *buildlines.Input) { in.Definition.Steps[1].Split = true })
	run := f.start(482)
	f.planned(run)
	f.work(f.lastTurn(f.lead), "completed", nil)
	f.advance(run)
	nudge := f.lastTurn(f.lead)
	if p := f.prompt(nudge); !strings.Contains(p, "assign_subtasks") {
		t.Errorf("split reminder:\n%s", p)
	}
	f.work(nudge, "completed", nil)
	f.advance(run)
	s := f.state(run)
	if s.step != "build" || s.phase != "split" || s.visit != 3 || !strings.Contains(s.feedback, "without naming the parts") {
		t.Fatalf("after an empty split = %+v", s)
	}
	// Without a running computer the lead cannot split; the run waits.
	f.exec(`UPDATE environments SET status = 'stopped' WHERE bot_id = $1`, f.lead)
	f.exec(`UPDATE bot_turns SET status = 'failed', error_code = 'engine.provider_failed' WHERE bot_id = $1 AND status = 'queued'`, f.lead)
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitTurnFailed, "build")
	if err := f.engine.Resume(f.ctx, f.ws, f.owner, run, buildruns.ResumeInput{}); err != nil {
		t.Fatal(err)
	}
	f.want(run, buildruns.StatusWaiting, buildruns.WaitNoBot, "build")
	f.exec(`UPDATE environments SET status = 'running' WHERE bot_id = $1`, f.lead)
	f.advance(run)
	f.want(run, buildruns.StatusRunning, "", "build")
	if p := f.prompt(f.lastTurn(f.lead)); !strings.Contains(p, "assign_subtasks") {
		t.Errorf("restarted split prompt:\n%s", p)
	}
}

func TestReviewApproveChecksEvidenceAndAcceptsNumberedReferences(t *testing.T) {
	f := newFixture(t, nil)
	f.host.mr = githost.MergeRequest{Number: 7, Open: true, SourceBranch: "botbox/482-export", HeadSHA: headA}
	f.host.checks = githost.Checks{Found: true, Finished: true, Checks: []githost.Check{{Name: "test", State: githost.CheckSuccess}}}
	run := f.start(482)
	f.planned(run)
	f.built(run, f.dev)
	f.advance(run)
	f.want(run, buildruns.StatusRunning, "", "review")

	review := f.lastTurn(f.reviewer)
	f.exec(`UPDATE bot_turns SET status = 'running' WHERE id = $1`, review)

	// Approve without evidence for criterion 2 fails immediately with an actionable message
	// and does not persist a review or send the run back to build.
	_, err := f.call(f.reviewer, review, buildruns.ToolSubmitReview, map[string]any{
		"summary":    "Looks good.",
		"commit_sha": headA,
		"verdict":    "approve",
		"evidence":   []map[string]string{{"criterion": "1. CSV header", "evidence": "test_header"}},
	})
	if !errors.Is(err, buildruns.ErrToolArguments) {
		t.Fatalf("approve with missing evidence err = %v, want ErrToolArguments", err)
	}
	msg := f.tools.Result("", err)
	if !strings.Contains(msg, "2") || !strings.Contains(msg, "missing evidence") {
		t.Fatalf("unexpected tool message: %q", msg)
	}
	f.exec(`UPDATE bot_turns SET status = 'running' WHERE id = $1`, review)
	if d, getErr := f.engine.Get(f.ctx, f.ws, run); getErr != nil {
		t.Fatal(getErr)
	} else {
		for _, r := range d.Results {
			if r.Kind == "review" {
				t.Fatalf("rejected approval should not have been saved: %+v", r)
			}
		}
	}

	// changes_requested may omit evidence so reviewers can reject early.
	f.mustCall(f.reviewer, review, buildruns.ToolSubmitReview, map[string]any{
		"summary":    "Needs a fix.",
		"commit_sha": headA,
		"verdict":    "changes_requested",
		"findings":   []map[string]any{{"file": "export.py", "line": 12, "text": "missing header check"}},
	})

	// Reviewer retries approve in the same turn with numbered criteria references.
	f.mustCall(f.reviewer, review, buildruns.ToolSubmitReview, map[string]any{
		"summary":    "All fixed.",
		"commit_sha": headA,
		"verdict":    "approve",
		"evidence": []map[string]string{
			{"criterion": "1. CSV header", "evidence": "test_header"},
			{"criterion": "2. Empty period", "evidence": "test_empty"},
		},
	})
	f.exec(`UPDATE bot_turns SET status = 'completed' WHERE id = $1`, review)
	f.advance(run)
	f.want(run, buildruns.StatusWaiting, buildruns.WaitApproval, "merge")
}
