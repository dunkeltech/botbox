// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestPhase6GroupHandoffTurnLimitAndLoop(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 50})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	base := "/api/workspaces/" + owner.ActiveWorkspace.Id.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-seed")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova-seed")
	members := []any{groupBot(atlas.Id, "lead"), groupBot(nova.Id, "reviewer")}

	handoff := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Launch", goal: "Ship the launch", lead: atlas.Id, botTalk: true, turnLimit: 20, members: members,
	})
	postGroup(t, h, base, owner.AccessToken, handoff.Id, "@Nova start")
	calls := map[uuid.UUID]int{}
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
		calls[s.BotID]++
		if s.ConversationID == handoff.Id && (s.Preface == "" || !strings.Contains(s.Preface, "Ship the launch") || !strings.Contains(s.Preface, "Nova") || !strings.Contains(s.Preface, "Request input:")) {
			t.Errorf("preface=%q", s.Preface)
		}
		reply := "done"
		if s.BotID == nova.Id && s.ContinuationPrompt == "" {
			reply = "Atlas, your turn.\nRequest input: [\"Atlas\"]"
		}
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: reply})
	}}
	drainTurns(t, worker, queue, 4)
	if err := worker.CollectGroupInputs(context.Background()); err != nil {
		t.Fatal(err)
	}
	drainTurns(t, worker, queue, 4)
	if calls[nova.Id] != 2 || calls[atlas.Id] != 1 || len(queue.jobs) != 0 {
		t.Fatalf("handoff calls=%v jobs=%d", calls, len(queue.jobs))
	}

	silent := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Quiet", lead: atlas.Id, botTalk: false, turnLimit: 20, members: members,
	})
	postGroup(t, h, base, owner.AccessToken, silent.Id, "Hello Atlas")
	before := len(queue.jobs)
	drainTurns(t, worker, queue, 4)
	if calls[atlas.Id] != 2 || calls[nova.Id] != 2 || len(queue.jobs) != 0 || before != 1 {
		t.Fatalf("bot talk off calls=%v before=%d jobs=%d", calls, before, len(queue.jobs))
	}

	limited := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Short", lead: atlas.Id, botTalk: true, turnLimit: 1, members: []any{groupBot(atlas.Id, "lead"), groupBot(nova.Id, "reviewer")},
	})
	postGroup(t, h, base, owner.AccessToken, limited.Id, "@Nova go")
	drainTurns(t, worker, queue, 4)
	paused := getGroup(t, h, base, owner.AccessToken, limited.Id)
	if !paused.Paused || paused.PauseReason != "turn_limit" || paused.TurnsSinceHuman != 1 {
		t.Fatalf("limit pause=%s", mustJSON(paused))
	}
	history := groupHistory(t, h, base, owner.AccessToken, limited.Id)
	if !historyHas(history, "Turn 1 of 1 · paused, waiting for you") {
		t.Fatalf("missing limit notice: %+v", history.Messages)
	}
	postGroup(t, h, base, owner.AccessToken, limited.Id, "continue")
	resumed := getGroup(t, h, base, owner.AccessToken, limited.Id)
	if resumed.Paused || resumed.TurnsSinceHuman != 0 || len(queue.jobs) != 1 {
		t.Fatalf("human resume paused=%v turns=%d jobs=%d", resumed.Paused, resumed.TurnsSinceHuman, len(queue.jobs))
	}
	drainTurns(t, worker, queue, 4)

	looped := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Loop", lead: atlas.Id, botTalk: true, turnLimit: 20, members: members,
	})
	worker.Execute = func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
		other := "Atlas"
		if s.BotID == atlas.Id {
			other = "Nova"
		}
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Again?\nRequest input: [\"" + other + "\"]"})
	}
	postGroup(t, h, base, owner.AccessToken, looped.Id, "@Atlas start")
	drainInputRounds(t, worker, queue)
	got := getGroup(t, h, base, owner.AccessToken, looped.Id)
	if !got.Paused || got.PauseReason != "loop" || got.HandoffLimit != 3 || len(queue.jobs) != 0 {
		t.Fatalf("loop pause=%s jobs=%d", mustJSON(got), len(queue.jobs))
	}
}

func TestPhase6GroupConfigurableHandoffLimit(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 100})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	base := "/api/workspaces/" + owner.ActiveWorkspace.Id.String()
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, owner.ActiveWorkspace.Id, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-seed")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova-seed")
	members := []any{groupBot(atlas.Id, "lead"), groupBot(nova.Id, "reviewer"), groupUser(viewer.User.Id, "")}

	one := 1
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Tight", lead: atlas.Id, botTalk: true, turnLimit: 5, handoffLimit: &one, members: members,
	})
	if group.HandoffLimit != 1 {
		t.Fatalf("handoffLimit=%d want=1", group.HandoffLimit)
	}
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
		otherBot := "Atlas"
		if s.BotID == atlas.Id {
			otherBot = "Nova"
		}
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Pass to " + otherBot + "\nRequest input: [\"" + otherBot + "\"]"})
	}}
	// With handoffLimit=1: human -> Atlas (1) -> Nova reply (2) -> Atlas continuation (3) -> loop pause when Atlas tries to hand back to Nova.
	postGroup(t, h, base, owner.AccessToken, group.Id, "@Atlas start")
	drainInputRounds(t, worker, queue)
	paused := getGroup(t, h, base, owner.AccessToken, group.Id)
	if !paused.Paused || paused.PauseReason != "loop" || paused.TurnsSinceHuman != 3 {
		t.Fatalf("expected loop pause at handoffLimit=1 after 3 turns, got %s (turns=%d)", mustJSON(paused), paused.TurnsSinceHuman)
	}

	// A human message resets both turn counter and the ping-pong speaker window.
	postGroup(t, h, base, owner.AccessToken, group.Id, "@Atlas try again")
	drainInputRounds(t, worker, queue)
	rePaused := getGroup(t, h, base, owner.AccessToken, group.Id)
	if !rePaused.Paused || rePaused.PauseReason != "loop" || rePaused.TurnsSinceHuman != 3 {
		t.Fatalf("expected reset after human message, got %s (turns=%d)", mustJSON(rePaused), rePaused.TurnsSinceHuman)
	}

	// RBAC, cross-workspace, and validation checks on PATCH /groups/{id}.
	updateBody := map[string]any{
		"name": "Tight", "goal": "", "leadBotId": atlas.Id, "botTalk": true, "turnLimit": 5, "handoffLimit": 0,
		"answerPolicy": "mentioned_else_lead", "askBefore": []any{}, "budgetLimitMicros": nil, "members": members,
	}
	if r := h.request(http.MethodPatch, base+"/groups/"+group.Id.String(), updateBody, viewer.AccessToken, nil, true); r.status != http.StatusForbidden {
		t.Fatalf("viewer patch=%d", r.status)
	}
	otherBase := "/api/workspaces/" + otherWS.Id.String()
	if r := h.request(http.MethodPatch, otherBase+"/groups/"+group.Id.String(), updateBody, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace patch=%d", r.status)
	}
	for _, invalid := range []int{-1, 101} {
		bad := map[string]any{
			"name": "Tight", "goal": "", "leadBotId": atlas.Id, "botTalk": true, "turnLimit": 5, "handoffLimit": invalid,
			"answerPolicy": "mentioned_else_lead", "askBefore": []any{}, "budgetLimitMicros": nil, "members": members,
		}
		if r := h.request(http.MethodPatch, base+"/groups/"+group.Id.String(), bad, owner.AccessToken, nil, true); r.status != http.StatusBadRequest {
			t.Fatalf("invalid handoffLimit=%d status=%d", invalid, r.status)
		}
	}
	r := h.request(http.MethodPatch, base+"/groups/"+group.Id.String(), updateBody, owner.AccessToken, nil, true)
	if r.status != http.StatusOK {
		t.Fatalf("patch handoffLimit=0 status=%d body=%s", r.status, r.body)
	}
	var updated apigen.Group
	r.decode(t, &updated)
	if updated.HandoffLimit != 0 {
		t.Fatalf("updated handoffLimit=%d want=0", updated.HandoffLimit)
	}

	// With handoffLimit=0, ping-pong continues until turnLimit=5 stops it.
	postGroup(t, h, base, owner.AccessToken, group.Id, "@Atlas run free")
	drainInputRounds(t, worker, queue)
	turnPaused := getGroup(t, h, base, owner.AccessToken, group.Id)
	if !turnPaused.Paused || turnPaused.PauseReason != "turn_limit" || turnPaused.TurnsSinceHuman != 5 {
		t.Fatalf("expected turn_limit pause when handoffLimit=0, got %s", mustJSON(turnPaused))
	}
}

func drainInputRounds(t *testing.T, worker *engine.Worker, queue *fakeTurnQueue) {
	t.Helper()
	for range 5 {
		drainTurns(t, worker, queue, 8)
		if err := worker.CollectGroupInputs(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(queue.jobs) == 0 {
			return
		}
	}
	t.Fatal("input chain did not stop")
}

func TestPhase6GroupBudgetAndQueueGuards(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 200})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-seed")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova-seed")
	calls := 0
	var cost int64 = 80
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: func(ctx context.Context, s engine.Session, _ func(engine.Event) error) error {
		calls++
		amount := cost
		if calls > 1 {
			amount = 20
		}
		return recordMeteredFixture(ctx, h, s, amount, true)
	}}
	capped := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Cap", lead: atlas.Id, botTalk: false, turnLimit: 20, budget: 100, members: []any{groupBot(atlas.Id, "lead")},
	})
	postGroup(t, h, base, owner.AccessToken, capped.Id, "first")
	drainTurns(t, worker, queue, 2)
	postGroup(t, h, base, owner.AccessToken, capped.Id, "second")
	drainTurns(t, worker, queue, 2)
	warned := groupHistory(t, h, base, owner.AccessToken, capped.Id)
	if calls != 2 || !historyHas(warned, "Budget 80% · this group is close to its cap") {
		t.Fatalf("warning calls=%d history=%+v", calls, warned.Messages)
	}
	postGroup(t, h, base, owner.AccessToken, capped.Id, "third")
	if err := worker.Process(context.Background(), queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	queue.jobs = nil
	if calls != 2 {
		t.Fatalf("budget stop still called the model %d times", calls)
	}
	stopped := getGroup(t, h, base, owner.AccessToken, capped.Id)
	if !stopped.Paused || stopped.PauseReason != "budget" {
		t.Fatalf("budget pause=%s", mustJSON(stopped))
	}
	approvals, err := h.queries.ListBudgetApprovals(context.Background(), pgtype.UUID{Bytes: ws, Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(approvals) != 1 || approvals[0].Kind != "raise_budget" || approvals[0].BudgetID.Valid || !approvals[0].ConversationID.Valid || uuid.UUID(approvals[0].ConversationID.Bytes) != capped.Id {
		t.Fatalf("approval=%+v", approvals)
	}
	postGroup(t, h, base, owner.AccessToken, capped.Id, "fourth")
	if err := worker.Process(context.Background(), queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	queue.jobs = nil
	approvals, err = h.queries.ListBudgetApprovals(context.Background(), pgtype.UUID{Bytes: ws, Valid: true})
	if err != nil || len(approvals) != 1 {
		t.Fatalf("duplicate approvals=%v err=%v", approvals, err)
	}

	unknown := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Unknown", lead: atlas.Id, botTalk: false, turnLimit: 20, budget: 1000, members: []any{groupBot(atlas.Id, "lead")},
	})
	worker.Execute = func(ctx context.Context, s engine.Session, _ func(engine.Event) error) error {
		calls++
		return recordMeteredFixture(ctx, h, s, 0, false)
	}
	postGroup(t, h, base, owner.AccessToken, unknown.Id, "meter")
	drainTurns(t, worker, queue, 2)
	ran := calls
	postGroup(t, h, base, owner.AccessToken, unknown.Id, "again")
	if err := worker.Process(context.Background(), queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	queue.jobs = nil
	if calls != ran+1 {
		t.Fatalf("unresolved usage should not block group turn: calls=%d want=%d", calls, ran+1)
	}
	unknownGroup := getGroup(t, h, base, owner.AccessToken, unknown.Id)
	if unknownGroup.Paused {
		t.Fatalf("group should not pause on unresolved usage: %s", mustJSON(unknownGroup))
	}
	var gotBot apigen.Bot
	h.request(http.MethodGet, base+"/bots/"+atlas.Id.String(), nil, owner.AccessToken, nil, false).decode(t, &gotBot)
	if gotBot.UnresolvedUsageCount == nil || *gotBot.UnresolvedUsageCount < 1 {
		t.Fatalf("unresolvedUsageCount=%v want >= 1", gotBot.UnresolvedUsageCount)
	}

	// The cap is per bot. Earlier sections leave Atlas turns in other statuses,
	// so this group uses a bot whose queue starts empty.
	fullBot := createPiBot(t, h, base, owner.AccessToken, "Quill", "quill-seed")
	full := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Full", lead: fullBot.Id, botTalk: false, turnLimit: 100, members: []any{groupBot(fullBot.Id, "lead")},
	})
	for range 100 {
		postGroup(t, h, base, owner.AccessToken, full.Id, "fill")
	}
	if len(queue.jobs) != 100 {
		t.Fatalf("filled %d", len(queue.jobs))
	}
	blocked := h.request(http.MethodPost, base+"/groups/"+full.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "one more"}, owner.AccessToken, nil, true)
	if blocked.status != http.StatusTooManyRequests {
		t.Fatalf("queue full=%d %s", blocked.status, blocked.body)
	}
	var stored int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM messages WHERE workspace_id=$1 AND conversation_id=$2 AND sender_type='user'`, ws, full.Id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 100 || len(queue.jobs) != 100 {
		t.Fatalf("rollback stored=%d jobs=%d", stored, len(queue.jobs))
	}

	queue.jobs = nil
	queue.err = errors.New("NATS unavailable")
	failed := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Publish", lead: nova.Id, botTalk: false, turnLimit: 5, members: []any{groupBot(nova.Id, "lead")},
	})
	r := h.request(http.MethodPost, base+"/groups/"+failed.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "must roll back"}, owner.AccessToken, nil, true)
	if r.status != http.StatusServiceUnavailable {
		t.Fatalf("publish=%d %s", r.status, r.body)
	}
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM messages WHERE workspace_id=$1 AND conversation_id=$2`, ws, failed.Id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 0 {
		t.Fatalf("failed publish stored %d messages", stored)
	}

	queue.err = nil
	queue.jobs = nil
	// The per-bot running turn prevents the other group from launching the CLI.
	shared := createPiBot(t, h, base, owner.AccessToken, "Shared", "shared-seed")
	cli := h.request(http.MethodPatch, base+"/bots/"+shared.Id.String(), map[string]any{"llmMode": "cli", "llmProvider": "anthropic", "llmModel": "sonnet"}, owner.AccessToken, nil, true)
	if cli.status != http.StatusOK {
		t.Fatalf("cli bot=%d %s", cli.status, cli.body)
	}
	held := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Held", lead: shared.Id, botTalk: false, turnLimit: 5, members: []any{groupBot(shared.Id, "only")},
	})
	other := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Other", lead: shared.Id, botTalk: false, turnLimit: 5, members: []any{groupBot(shared.Id, "only")},
	})
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	worker.Execute = func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
		if s.ConversationID == held.Id {
			once.Do(func() { close(started) })
			<-release
		}
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "busy"})
	}
	postGroup(t, h, base, owner.AccessToken, held.Id, "hold")
	first := queue.jobs[0]
	queue.jobs = queue.jobs[1:]
	errCh := make(chan error, 1)
	go func() { errCh <- worker.Process(context.Background(), first) }()
	<-started
	postGroup(t, h, base, owner.AccessToken, other.Id, "next")
	second := queue.jobs[len(queue.jobs)-1]
	if err := worker.Process(context.Background(), second); err == nil {
		t.Fatal("second group started a running turn")
	}
	var running int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM bot_turns WHERE workspace_id=$1 AND bot_id=$2 AND status='running'`, ws, shared.Id).Scan(&running); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM bot_turns WHERE workspace_id=$1 AND conversation_id=$2 AND status='queued'`, ws, other.Id).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if running != 1 || queued != 1 {
		t.Fatalf("running=%d queued=%d", running, queued)
	}
	close(release)
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}

type groupSettings struct {
	name         string
	goal         string
	lead         uuid.UUID
	botTalk      bool
	turnLimit    int
	handoffLimit *int
	budget       int64
	ask          []any
	members      []any
}

func createGroup(t *testing.T, h *testHarness, base, token string, in groupSettings) apigen.Group {
	t.Helper()
	body := newGroupBody(uuid.New(), in.name, in.lead, in.members)
	body["botTalk"] = in.botTalk
	body["turnLimit"] = in.turnLimit
	if in.handoffLimit != nil {
		body["handoffLimit"] = *in.handoffLimit
	}
	if in.goal != "" {
		body["goal"] = in.goal
	}
	if in.budget > 0 {
		body["budgetLimitMicros"] = in.budget
	}
	if len(in.ask) > 0 {
		body["askBefore"] = in.ask
	}
	r := h.request(http.MethodPost, base+"/groups", body, token, nil, true)
	if r.status != http.StatusCreated {
		t.Fatalf("create group=%d %s", r.status, r.body)
	}
	var group apigen.Group
	r.decode(t, &group)
	return group
}

func postGroup(t *testing.T, h *testHarness, base, token string, groupID uuid.UUID, content string) {
	t.Helper()
	r := h.request(http.MethodPost, base+"/groups/"+groupID.String()+"/messages", map[string]any{"id": uuid.New(), "content": content}, token, nil, true)
	if r.status != http.StatusAccepted {
		t.Fatalf("post=%d %s", r.status, r.body)
	}
}

func getGroup(t *testing.T, h *testHarness, base, token string, id uuid.UUID) apigen.Group {
	t.Helper()
	r := h.request(http.MethodGet, base+"/groups/"+id.String(), nil, token, nil, false)
	if r.status != http.StatusOK {
		t.Fatalf("get=%d %s", r.status, r.body)
	}
	var group apigen.Group
	r.decode(t, &group)
	return group
}

func groupHistory(t *testing.T, h *testHarness, base, token string, id uuid.UUID) apigen.ChatHistory {
	t.Helper()
	r := h.request(http.MethodGet, base+"/groups/"+id.String()+"/messages", nil, token, nil, false)
	if r.status != http.StatusOK {
		t.Fatalf("history=%d %s", r.status, r.body)
	}
	var history apigen.ChatHistory
	r.decode(t, &history)
	return history
}

func drainTurns(t *testing.T, worker *engine.Worker, queue *fakeTurnQueue, limit int) {
	t.Helper()
	for range limit {
		if len(queue.jobs) == 0 {
			return
		}
		job := queue.jobs[0]
		queue.jobs = queue.jobs[1:]
		if err := worker.Process(context.Background(), job); err != nil {
			t.Fatal(err)
		}
	}
	if len(queue.jobs) != 0 {
		t.Fatalf("turn chain did not stop, %d jobs left", len(queue.jobs))
	}
}

func historyHas(history apigen.ChatHistory, content string) bool {
	for _, message := range history.Messages {
		if message.Content == content {
			return true
		}
	}
	return false
}

func mustJSON(group apigen.Group) string {
	state := "running"
	if group.Paused {
		state = "paused"
	}
	return group.Name + " " + state + " " + group.PauseReason
}
