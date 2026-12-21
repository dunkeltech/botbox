// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/buildruns"
	"github.com/dunkeltech/botbox/backend/internal/computermcp"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/google/uuid"
)

type stubHost struct{ githost.Host }

func (stubHost) Issue(_ context.Context, n int) (githost.Issue, error) {
	if n != 482 {
		return githost.Issue{}, githost.ErrNotFound
	}
	return githost.Issue{Number: 482, Title: "Export invoices as CSV", Body: "Add an export.", URL: "https://gitlab.com/odoo/addons/-/issues/482", Open: true}, nil
}

func (stubHost) OpenIssues(context.Context, string) ([]githost.Issue, error) {
	return []githost.Issue{{Number: 482, Title: "Export invoices as CSV", URL: "u", Open: true}}, nil
}

type runHarness struct {
	*lineHarness
	queue  *fakeTurnQueue
	engine *buildruns.Engine
	line   apigen.BuildLine
	runs   string
}

func newRunHarness(t *testing.T) *runHarness {
	t.Helper()
	queue := &fakeTurnQueue{}
	hosts := func(githost.Repository, string) (githost.Host, error) { return stubHost{}, nil }
	l := newLineHarness(t, harnessOpts{turnQueue: queue, buildHosts: hosts})
	r := &runHarness{lineHarness: l, queue: queue, runs: l.base + "/build-runs"}
	r.engine = &buildruns.Engine{Pool: l.pool, Ring: l.keyRing, Queue: queue, Hosts: hosts}
	var secret apigen.SecretMetadata
	l.call(http.StatusCreated, http.MethodPost, l.base+"/secrets", map[string]any{"name": "gitlab-build", "domainMatch": "gitlab.com", "authScheme": "bearer", "value": "glpat-build-token"}, l.owner, &secret)
	body := lineBody("Feature delivery", l.atlas.Id, l.nimbus.Id, l.kobold.Id)
	body["memberUserIds"] = []any{l.memberID}
	body["gitTokenSecretId"] = secret.Id
	// Members cannot connect the token bot.Box merges with.
	member := lineBody("Member line", l.memberBots[0].Id, l.memberBots[1].Id, l.memberBots[2].Id)
	member["gitTokenSecretId"] = secret.Id
	l.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, l.base+"/build-lines", member, l.member)
	r.line = l.create(l.owner, body)
	if !r.line.Ready {
		t.Fatalf("line with token not ready: %+v", r.line)
	}
	for _, bot := range []uuid.UUID{l.atlas.Id, l.nimbus.Id, l.kobold.Id} {
		if _, err := l.pool.Exec(context.Background(), `INSERT INTO environments (bot_id, driver, status) VALUES ($1, 'docker', 'running') ON CONFLICT (bot_id) DO UPDATE SET status = 'running'`, bot); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestBuildRunsAPI(t *testing.T) {
	r := newRunHarness(t)
	lineURL := r.base + "/build-lines/" + r.line.Id.String()

	var issues apigen.GitIssueList
	r.call(http.StatusOK, http.MethodGet, lineURL+"/issues?q=csv", nil, r.owner, &issues)
	if len(issues.Issues) != 1 || issues.Issues[0].Number != 482 {
		t.Fatalf("issues = %+v", issues)
	}
	for _, token := range []string{r.member, r.view} {
		r.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodGet, lineURL+"/issues", nil, token)
	}
	r.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, lineURL+"/runs", map[string]any{"issueNumber": 482}, r.member)
	r.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, lineURL+"/runs", map[string]any{"issueNumber": 482}, r.view)
	r.wantCode(http.StatusConflict, "build_run.issue_closed", http.MethodPost, lineURL+"/runs", map[string]any{"issueNumber": 9}, r.owner)
	r.wantCode(http.StatusBadRequest, "validation_error", http.MethodPost, lineURL+"/runs", map[string]any{"issueNumber": "482"}, r.owner)
	r.wantCode(http.StatusNotFound, "workspace.not_found", http.MethodPost, lineURL+"/runs", map[string]any{"issueNumber": 482}, r.stranger)

	var run apigen.BuildRun
	r.call(http.StatusAccepted, http.MethodPost, lineURL+"/runs", map[string]any{"issueNumber": 482}, r.owner, &run)
	if run.Status != apigen.BuildRunStatusQueued || run.IssueTitle != "Export invoices as CSV" || !run.CanManage || len(run.Steps) != 4 {
		t.Fatalf("started run = %+v", run)
	}
	r.wantCode(http.StatusConflict, "build_run.issue_busy", http.MethodPost, lineURL+"/runs", map[string]any{"issueNumber": 482}, r.owner)
	// The line cannot be deleted while the run is open.
	r.wantCode(http.StatusConflict, "build_line.busy", http.MethodDelete, lineURL, nil, r.owner)

	ctx := context.Background()
	if err := r.engine.Advance(ctx, r.ws, run.Id); err != nil {
		t.Fatal(err)
	}
	job := r.queue.jobs[len(r.queue.jobs)-1]
	if job.BotID != r.atlas.Id {
		t.Fatalf("plan went to %s", job.BotID)
	}

	// The bot asks a question; only people of the chat see it.
	if _, err := r.pool.Exec(ctx, `UPDATE bot_turns SET status = 'running' WHERE id = $1`, job.TurnID); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"turn_id": job.TurnID, "question": "Comma or semicolon?", "options": []string{"Comma"}})
	if _, err := (buildruns.Tools{Pool: r.pool, Ring: r.keyRing}).Call(ctx, r.ws, r.atlas.Id, buildruns.ToolAskPeople, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(ctx, `UPDATE bot_turns SET status = 'completed' WHERE id = $1`, job.TurnID); err != nil {
		t.Fatal(err)
	}
	if err := r.engine.Advance(ctx, r.ws, run.Id); err != nil {
		t.Fatal(err)
	}
	one := r.runs + "/" + run.Id.String()
	var seen apigen.BuildRun
	r.call(http.StatusOK, http.MethodGet, one, nil, r.member, &seen)
	if seen.Status != apigen.BuildRunStatusWaiting || seen.WaitReason == nil || *seen.WaitReason != apigen.BuildRunWaitReasonQuestion || len(seen.Questions) != 1 ||
		seen.Questions[0].Question == nil || !seen.CanDecide || seen.CanManage {
		t.Fatalf("run for a chat member = %+v", seen)
	}
	var outside apigen.BuildRun
	r.call(http.StatusOK, http.MethodGet, one, nil, r.outsider, &outside)
	if outside.Questions[0].Question != nil || outside.CanDecide {
		t.Errorf("a person outside the chat sees the question: %+v", outside.Questions[0])
	}
	question := one + "/questions/" + seen.Questions[0].Id.String() + "/answer"
	r.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, question, map[string]any{"answer": "Comma"}, r.outsider)
	r.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, question, map[string]any{"answer": "Comma"}, r.view)
	r.wantCode(http.StatusNotFound, "workspace.not_found", http.MethodPost, question, map[string]any{"answer": "Comma"}, r.stranger)
	r.wantCode(http.StatusBadRequest, "validation_error", http.MethodPost, question, map[string]any{"answer": "Comma", "extra": 1}, r.member)
	r.wantCode(http.StatusBadRequest, "build_run.secret_rejected", http.MethodPost, question, map[string]any{"answer": "Use glpat-build-token"}, r.member)
	r.call(http.StatusNoContent, http.MethodPost, question, map[string]any{"answer": "Comma"}, r.member, nil)
	r.wantCode(http.StatusConflict, "build_run.state", http.MethodPost, question, map[string]any{"answer": "Again"}, r.member)
	r.wantCode(http.StatusNotFound, "build_run.not_found", http.MethodPost, one+"/decisions/"+uuid.NewString(), map[string]any{"approve": true}, r.member)
	r.wantCode(http.StatusConflict, "build_run.state", http.MethodPost, one+"/resume", map[string]any{}, r.owner)

	// Lists, filters and other workspaces.
	var list apigen.BuildRunList
	r.call(http.StatusOK, http.MethodGet, r.runs+"?active=true&lineId="+r.line.Id.String(), nil, r.view, &list)
	if len(list.Runs) != 1 || list.Runs[0].LineName != "Feature delivery" || list.Runs[0].StepName != "Plan" {
		t.Errorf("list = %+v", list)
	}
	r.wantCode(http.StatusBadRequest, "validation_error", http.MethodGet, r.runs+"?active=maybe", nil, r.owner)
	r.wantCode(http.StatusBadRequest, "validation_error", http.MethodGet, r.runs+"?lineId=x", nil, r.owner)
	r.wantCode(http.StatusBadRequest, "validation_error", http.MethodGet, r.runs+"/nope", nil, r.owner)
	r.wantCode(http.StatusNotFound, "workspace.not_found", http.MethodGet, one, nil, r.stranger)
	var other uuid.UUID
	if err := r.pool.QueryRow(ctx, `SELECT id FROM workspaces WHERE slug = 'k-other'`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	r.wantCode(http.StatusNotFound, "build_run.not_found", http.MethodGet, "/api/workspaces/"+other.String()+"/build-runs/"+run.Id.String(), nil, r.owner)

	// Cancelling needs the right to manage the line.
	r.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, one+"/cancel", nil, r.member)
	r.call(http.StatusNoContent, http.MethodPost, one+"/cancel", nil, r.admin, nil)
	r.wantCode(http.StatusConflict, "build_run.state", http.MethodPost, one+"/cancel", nil, r.owner)
	if n := r.countRows(`SELECT count(*) FROM messages WHERE content LIKE '%glpat%'`); n != 0 {
		t.Errorf("messages with the token = %d", n)
	}
}

func (r *runHarness) countRows(sql string, args ...any) int {
	r.t.Helper()
	var n int
	if err := r.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// A run step must neither count toward the group turn limit nor hand work to
// bots it mentions: the run engine decides the next step.
func TestRunTurnsBypassGroupRouting(t *testing.T) {
	r := newRunHarness(t)
	ctx := context.Background()
	var run apigen.BuildRun
	r.call(http.StatusAccepted, http.MethodPost, r.base+"/build-lines/"+r.line.Id.String()+"/runs", map[string]any{"issueNumber": 482}, r.owner, &run)
	if err := r.engine.Advance(ctx, r.ws, run.Id); err != nil {
		t.Fatal(err)
	}
	job := r.queue.jobs[len(r.queue.jobs)-1]
	// A full group would interrupt an ordinary group turn.
	if _, err := r.pool.Exec(ctx, `UPDATE conversations SET turns_since_human = turn_limit WHERE id = $1`, r.line.ConversationId); err != nil {
		t.Fatal(err)
	}
	var session engine.Session
	var done []uuid.UUID
	worker := &engine.Worker{Pool: r.pool, Now: r.clock.Now,
		RunTurnDone: func(_ context.Context, _, runID uuid.UUID) { done = append(done, runID) },
		Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
			session = s
			return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "@Kobold please review this. @Mara FYI."})
		}}
	jobs := len(r.queue.jobs)
	if err := worker.Process(ctx, job); err != nil {
		t.Fatal(err)
	}
	if session.RunID != run.Id || session.Preface != "" || !strings.Contains(session.ContinuationPrompt, "Issue #482") {
		t.Fatalf("session = run %s, preface %q", session.RunID, session.Preface)
	}
	var status string
	var turns int
	if err := r.pool.QueryRow(ctx, `SELECT status FROM bot_turns WHERE id = $1`, job.TurnID).Scan(&status); err != nil || status != "completed" {
		t.Fatalf("run turn = %q %v", status, err)
	}
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM bot_turns WHERE bot_id = $1`, r.kobold.Id).Scan(&turns); err != nil || turns != 0 || len(r.queue.jobs) != jobs {
		t.Errorf("mention queued %d turns for Kobold", turns)
	}
	if len(done) != 1 || done[0] != run.Id {
		t.Errorf("engine wake-ups = %v", done)
	}
	if n := r.countRows(`SELECT count(*) FROM notifications WHERE user_id = $1 AND kind = 'mention'`, r.memberID); n != 1 {
		t.Errorf("mention notifications for Mara = %d, want 1", n)
	}
}

// A native ACP bot has no route to the egress tools. Its computer session must
// report the step, and only for its own running turn.
func TestNativeACPBotReportsItsStep(t *testing.T) {
	r := newRunHarness(t)
	ctx := context.Background()
	if _, err := r.pool.Exec(ctx, `UPDATE bots SET llm_provider = 'google-acp' WHERE id = $1`, r.atlas.Id); err != nil {
		t.Fatal(err)
	}
	var run apigen.BuildRun
	r.call(http.StatusAccepted, http.MethodPost, r.base+"/build-lines/"+r.line.Id.String()+"/runs", map[string]any{"issueNumber": 482}, r.owner, &run)
	if err := r.engine.Advance(ctx, r.ws, run.Id); err != nil {
		t.Fatal(err)
	}
	job := r.queue.jobs[len(r.queue.jobs)-1]
	call := func(s engine.Session, args map[string]any) (string, bool) {
		t.Helper()
		computer := computermcp.NewSession(nativeComputer{}, "work-sandbox", func(context.Context) error { return nil })
		computer.SetBuildTool(s.BuildTool)
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		result, err := computer.Call(ctx, buildruns.ToolSubmitResult, raw)
		if err != nil {
			t.Fatal(err)
		}
		out, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		return string(out), computermcp.Failed(result)
	}
	results := func() int {
		return r.countRows(`SELECT count(*) FROM build_run_results WHERE run_id = $1 AND bot_id = $2`, run.Id, r.atlas.Id)
	}
	report := map[string]any{"turn_id": job.TurnID, "summary": "Planned.", "acceptance_criteria": []string{"The export has a header."}, "test_plan": "Unit test."}
	var session engine.Session
	worker := &engine.Worker{Pool: r.pool, Now: r.clock.Now, BuildTools: buildruns.Tools{Pool: r.pool, Ring: r.keyRing},
		Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
			session = s
			for name, args := range map[string]map[string]any{
				"another turn":    {"turn_id": uuid.New(), "summary": "Planned."},
				"no turn":         {"summary": "Planned."},
				"no summary":      {"turn_id": job.TurnID},
				"secret in text":  {"turn_id": job.TurnID, "summary": "Use glpat-build-token"},
				"review argument": {"turn_id": job.TurnID, "summary": "Planned.", "verdict": "approve"},
			} {
				if out, failed := call(s, args); !failed || strings.Contains(out, "glpat") {
					t.Errorf("%s = %s", name, out)
				}
			}
			if n := results(); n != 0 {
				t.Errorf("refused calls saved %d results", n)
			}
			if out, failed := call(s, report); failed || !strings.Contains(out, "Saved") {
				t.Errorf("report = %s", out)
			}
			return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Planned."})
		}}
	if err := worker.Process(ctx, job); err != nil {
		t.Fatal(err)
	}
	if n := results(); n != 1 {
		t.Fatalf("results = %d, want 1", n)
	}
	if out, failed := call(session, report); !failed {
		t.Errorf("call after the turn = %s", out)
	}
	if err := r.engine.Advance(ctx, r.ws, run.Id); err != nil {
		t.Fatal(err)
	}
	var seen apigen.BuildRun
	r.call(http.StatusOK, http.MethodGet, r.runs+"/"+run.Id.String(), nil, r.owner, &seen)
	if seen.Status != apigen.BuildRunStatusWaiting || seen.WaitReason == nil || *seen.WaitReason != apigen.BuildRunWaitReasonApproval {
		t.Errorf("run after the report = %+v", seen)
	}
}
