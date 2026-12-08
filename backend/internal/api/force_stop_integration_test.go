// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secretrequests"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

type publishedChatEvent struct {
	WorkspaceID    uuid.UUID
	ConversationID uuid.UUID
	Payload        engine.Event
}

type recordingChatEvents struct {
	mu        sync.Mutex
	published []publishedChatEvent
}

func (r *recordingChatEvents) SubscribeConversation(_, _ uuid.UUID, _ func([]byte)) (func(), error) {
	return func() {}, nil
}

func (r *recordingChatEvents) PublishConversation(_ context.Context, ws, conv uuid.UUID, data []byte) error {
	var ev engine.Event
	if err := json.Unmarshal(data, &ev); err != nil {
		return err
	}
	r.mu.Lock()
	r.published = append(r.published, publishedChatEvent{WorkspaceID: ws, ConversationID: conv, Payload: ev})
	r.mu.Unlock()
	return nil
}

func (r *recordingChatEvents) events() []publishedChatEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]publishedChatEvent(nil), r.published...)
}

func TestForceStopChatAndThreadTurn(t *testing.T) {
	queue := &fakeTurnQueue{}
	events := &recordingChatEvents{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatEvents: events})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")

	r := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Atlas", "avatarSeed": "atlas-seed", "llmMode": "cli", "llmProvider": "openrouter", "llmModel": "openrouter/fixture",
	}, owner.AccessToken, nil, true)
	var bot apigen.Bot
	r.decode(t, &bot)

	openDM := func(token string) string {
		t.Helper()
		resp := h.request(http.MethodPost, base+"/bots/"+bot.Id.String()+"/dm", nil, token, nil, true)
		var conversation apigen.ChatConversation
		resp.decode(t, &conversation)
		return conversation.Id.String()
	}
	memberConvID := openDM(member.AccessToken)
	ownerConvID := openDM(owner.AccessToken)
	memberDM := "/conversations/" + memberConvID
	ownerDM := "/conversations/" + ownerConvID

	rootID := uuid.New()
	if r = h.request(http.MethodPost, base+memberDM+"/messages", map[string]any{"id": rootID, "content": "Root message"}, member.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("send root: %d %s", r.status, r.body)
	}
	// Complete root turn so thread turns can run cleanly.
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Execute: func(_ context.Context, _ engine.Session, _ func(engine.Event) error) error { return nil }}
	if err := worker.Process(t.Context(), queue.jobs[0]); err != nil {
		t.Fatalf("process root turn: %v", err)
	}

	// Queue two thread turns for member and one DM turn for owner.
	for _, input := range []struct {
		dm, token string
		thread    *uuid.UUID
	}{
		{memberDM, member.AccessToken, &rootID},
		{memberDM, member.AccessToken, &rootID},
		{ownerDM, owner.AccessToken, nil},
	} {
		body := map[string]any{"id": uuid.New(), "content": "Thread work"}
		if input.thread != nil {
			body["threadRootId"] = *input.thread
		}
		if resp := h.request(http.MethodPost, base+input.dm+"/messages", body, input.token, nil, true); resp.status != http.StatusAccepted {
			t.Fatalf("send: %d %s", resp.status, resp.body)
		}
	}

	forcePath := func(dm string, turn uuid.UUID) string { return dm + "/turns/" + turn.String() + "/force-stop" }
	stuckTurnID := queue.jobs[1].TurnID
	queuedTurnID := queue.jobs[2].TurnID
	ownerTurnID := queue.jobs[3].TurnID

	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)

	for _, tc := range []struct {
		name, path, token string
		status            int
	}{
		{"anonymous", base + forcePath(memberDM, stuckTurnID), "", 401},
		{"viewer", base + forcePath(memberDM, stuckTurnID), viewer.AccessToken, 403},
		{"private from owner", base + forcePath(memberDM, stuckTurnID), owner.AccessToken, 404},
		{"private from admin", base + forcePath(memberDM, stuckTurnID), admin.AccessToken, 404},
		{"foreign workspace", "/api/workspaces/" + otherWS.Id.String() + forcePath(ownerDM, ownerTurnID), owner.AccessToken, 404},
		{"foreign turn", base + forcePath(memberDM, ownerTurnID), member.AccessToken, 404},
		{"unknown turn", base + forcePath(memberDM, uuid.New()), member.AccessToken, 404},
		{"nil turn", base + forcePath(memberDM, uuid.Nil), member.AccessToken, 400},
		{"malformed turn", base + memberDM + "/turns/invalid/force-stop", member.AccessToken, 400},
		{"queued turn no-op", base + forcePath(memberDM, queuedTurnID), member.AccessToken, 204},
		{"completed turn no-op", base + forcePath(memberDM, queue.jobs[0].TurnID), member.AccessToken, 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := h.request(http.MethodPost, tc.path, nil, tc.token, nil, true)
			if resp.status != tc.status {
				t.Fatalf("force-stop %s: %d want %d: %s", tc.name, resp.status, tc.status, resp.body)
			}
		})
	}

	// Simulate an orphaned running turn whose worker vanished after stop was requested.
	q := db.New(h.pool)
	wsPG := pgtype.UUID{Bytes: ws, Valid: true}
	convUUID := uuid.MustParse(memberConvID)
	convPG := pgtype.UUID{Bytes: convUUID, Valid: true}
	stuckPG := pgtype.UUID{Bytes: stuckTurnID, Valid: true}
	if err := q.StartBotTurn(t.Context(), db.StartBotTurnParams{
		WorkspaceID:   wsPG,
		ID:            stuckPG,
		AsOf:          pgtype.Timestamptz{Time: h.clock.Now().UTC(), Valid: true},
		RunDeadlineAt: pgtype.Timestamptz{Time: h.clock.Now().UTC().Add(10 * time.Minute), Valid: true},
	}); err != nil {
		t.Fatalf("StartBotTurn: %v", err)
	}
	if err := q.RequestBotTurnStop(t.Context(), db.RequestBotTurnStopParams{
		WorkspaceID: wsPG, ConversationID: convPG, ID: stuckPG,
	}); err != nil {
		t.Fatalf("RequestBotTurnStop: %v", err)
	}
	var reqID uuid.UUID
	if err := h.pool.QueryRow(t.Context(), `INSERT INTO secret_requests (workspace_id, bot_id, conversation_id, turn_id, kind, adapter_id, reason, tool_call_id, status, expires_at)
		VALUES ($1, $2, $3, $4, 'cli_egress', 'github_api', 'Fixture lease', 'call-lease', 'fulfilled', $5) RETURNING id`,
		ws, bot.Id, convUUID, stuckTurnID, h.clock.Now().UTC().Add(5*time.Minute)).Scan(&reqID); err != nil {
		t.Fatalf("insert secret_request: %v", err)
	}
	if _, err := h.pool.Exec(t.Context(), `INSERT INTO secret_leases (workspace_id, bot_id, secret_request_id, turn_id, conversation_id, adapter_id, domain_match, auth_scheme, kek_id, wrapped_dek, encrypted_value, expires_at)
		VALUES ($1, $2, $3, $4, $5, 'github_api', 'api.github.com', 'bearer', 'test-v1', '\x01'::bytea, '\x02'::bytea, $6)`,
		ws, bot.Id, reqID, stuckTurnID, convUUID, h.clock.Now().UTC().Add(5*time.Minute)); err != nil {
		t.Fatalf("insert secret_lease: %v", err)
	}

	var interruptedWS, interruptedBot uuid.UUID
	queue.interrupt = func(w, b uuid.UUID) {
		interruptedWS, interruptedBot = w, b
	}
	beforeJobs := len(queue.jobs)

	r = h.request(http.MethodPost, base+forcePath(memberDM, stuckTurnID), nil, member.AccessToken, nil, true)
	if r.status != http.StatusNoContent {
		t.Fatalf("force-stop orphaned turn: %d %s", r.status, r.body)
	}
	if interruptedWS != ws || interruptedBot != bot.Id {
		t.Fatalf("expected interrupt for %s/%s, got %s/%s", ws, bot.Id, interruptedWS, interruptedBot)
	}

	turnRow, err := q.GetBotTurn(t.Context(), db.GetBotTurnParams{WorkspaceID: wsPG, ID: stuckPG})
	if err != nil {
		t.Fatalf("GetBotTurn: %v", err)
	}
	if turnRow.Status != "interrupted" || turnRow.ErrorCode != "engine.interrupted" || !turnRow.StopRequested {
		t.Fatalf("unexpected turn state after force-stop: %+v", turnRow)
	}

	var activeLeases int
	if err := h.pool.QueryRow(t.Context(), `SELECT count(*) FROM secret_leases WHERE turn_id=$1 AND revoked_at IS NULL`, stuckTurnID).Scan(&activeLeases); err != nil {
		t.Fatalf("query secret_leases: %v", err)
	}
	if activeLeases != 0 {
		t.Fatalf("expected secret leases to be revoked, remaining=%d", activeLeases)
	}

	published := events.events()
	if len(published) != 1 || published[0].Payload.Kind != engine.EventKindStatus ||
		published[0].Payload.Status != "idle" || published[0].Payload.ThreadRootID != rootID.String() {
		t.Fatalf("unexpected published events: %+v", published)
	}

	if len(queue.jobs) != beforeJobs+1 || queue.jobs[beforeJobs].TurnID != queuedTurnID {
		t.Fatalf("expected next queued turn %s to be re-enqueued, jobs=%+v", queuedTurnID, queue.jobs[beforeJobs:])
	}

	// Next queued turn can now run normally.
	if err := worker.Process(t.Context(), queue.jobs[beforeJobs]); err != nil {
		t.Fatalf("process queued turn after force-stop: %v", err)
	}
	nextRow, err := q.GetBotTurn(t.Context(), db.GetBotTurnParams{WorkspaceID: wsPG, ID: pgtype.UUID{Bytes: queuedTurnID, Valid: true}})
	if err != nil || nextRow.Status != "completed" {
		t.Fatalf("expected queued turn completed, got %+v err=%v", nextRow, err)
	}
}

func TestForceStopGroupTurn(t *testing.T) {
	queue := &fakeTurnQueue{}
	events := &recordingChatEvents{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatEvents: events})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	outsider, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "outsider@example.com", "member", "Outsider", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")

	r := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Babu", "avatarSeed": "babu-seed", "llmMode": "cli", "llmProvider": "openrouter", "llmModel": "openrouter/fixture",
	}, owner.AccessToken, nil, true)
	var bot apigen.Bot
	r.decode(t, &bot)

	group := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Ops", lead: bot.Id, turnLimit: 20,
		members: []any{groupBot(bot.Id, "lead"), groupUser(member.User.Id, "writer"), groupUser(viewer.User.Id, "reader")},
	})

	postGroup(t, h, base, member.AccessToken, group.Id, "@Babu Investigate")
	if len(queue.jobs) != 1 {
		t.Fatalf("expected 1 queued group turn, got %d", len(queue.jobs))
	}
	turnID := queue.jobs[0].TurnID
	q := db.New(h.pool)
	wsPG := pgtype.UUID{Bytes: ws, Valid: true}
	if err := q.StartBotTurn(t.Context(), db.StartBotTurnParams{
		WorkspaceID:   wsPG,
		ID:            pgtype.UUID{Bytes: turnID, Valid: true},
		AsOf:          pgtype.Timestamptz{Time: h.clock.Now().UTC(), Valid: true},
		RunDeadlineAt: pgtype.Timestamptz{Time: h.clock.Now().UTC().Add(10 * time.Minute), Valid: true},
	}); err != nil {
		t.Fatalf("StartBotTurn group: %v", err)
	}

	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)

	path := "/groups/" + group.Id.String() + "/turns/" + turnID.String() + "/force-stop"
	for _, tc := range []struct {
		name, reqPath, token string
		status               int
	}{
		{"anonymous", base + path, "", 401},
		{"viewer", base + path, viewer.AccessToken, 403},
		{"non-member", base + path, outsider.AccessToken, 404},
		{"foreign workspace", "/api/workspaces/" + otherWS.Id.String() + path, owner.AccessToken, 404},
		{"invalid turn", base + "/groups/" + group.Id.String() + "/turns/bad/force-stop", member.AccessToken, 400},
		{"unknown turn", base + "/groups/" + group.Id.String() + "/turns/" + uuid.NewString() + "/force-stop", member.AccessToken, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := h.request(http.MethodPost, tc.reqPath, nil, tc.token, nil, true)
			if resp.status != tc.status {
				t.Fatalf("group force-stop %s: %d want %d: %s", tc.name, resp.status, tc.status, resp.body)
			}
		})
	}

	if r = h.request(http.MethodPost, base+path, nil, member.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("member group force-stop: %d %s", r.status, r.body)
	}
	turnRow, err := q.GetBotTurn(t.Context(), db.GetBotTurnParams{WorkspaceID: wsPG, ID: pgtype.UUID{Bytes: turnID, Valid: true}})
	if err != nil || turnRow.Status != "interrupted" || turnRow.ErrorCode != "engine.interrupted" {
		t.Fatalf("expected interrupted group turn, got %+v err=%v", turnRow, err)
	}
}

func TestForceStopBotRuntimeAndStaleTurnReaper(t *testing.T) {
	queue := &fakeTurnQueue{}
	events := &recordingChatEvents{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatEvents: events})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	memberOwner, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "botowner@example.com", "member", "BotOwner", "CorrectHorse123!")
	otherMember, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member2@example.com", "member", "OtherMember", "CorrectHorse123!")
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")

	r := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Babu Frik", "avatarSeed": "babu-seed", "llmMode": "cli", "llmProvider": "openrouter", "llmModel": "openrouter/fixture",
	}, memberOwner.AccessToken, nil, true)
	var bot apigen.Bot
	r.decode(t, &bot)

	r = h.request(http.MethodPost, base+"/bots/"+bot.Id.String()+"/dm", nil, otherMember.AccessToken, nil, true)
	var conv apigen.ChatConversation
	r.decode(t, &conv)
	if r = h.request(http.MethodPost, base+"/conversations/"+conv.Id.String()+"/messages", map[string]any{
		"id": uuid.New(), "content": "First",
	}, otherMember.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("send first: %d %s", r.status, r.body)
	}
	if r = h.request(http.MethodPost, base+"/conversations/"+conv.Id.String()+"/messages", map[string]any{
		"id": uuid.New(), "content": "Second",
	}, otherMember.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("send second: %d %s", r.status, r.body)
	}

	q := db.New(h.pool)
	wsPG := pgtype.UUID{Bytes: ws, Valid: true}
	firstTurnID := queue.jobs[0].TurnID
	secondTurnID := queue.jobs[1].TurnID
	if err := q.StartBotTurn(t.Context(), db.StartBotTurnParams{
		WorkspaceID:   wsPG,
		ID:            pgtype.UUID{Bytes: firstTurnID, Valid: true},
		AsOf:          pgtype.Timestamptz{Time: h.clock.Now().UTC(), Valid: true},
		RunDeadlineAt: pgtype.Timestamptz{Time: h.clock.Now().UTC().Add(10 * time.Minute), Valid: true},
	}); err != nil {
		t.Fatalf("StartBotTurn: %v", err)
	}

	runtimePath := base + "/bots/" + bot.Id.String() + "/runtime"
	r = h.request(http.MethodGet, runtimePath, nil, memberOwner.AccessToken, nil, false)
	var rt apigen.BotRuntime
	r.decode(t, &rt)
	if r.status != http.StatusOK || rt.RunningTurn == nil || rt.RunningTurn.Id != firstTurnID || rt.RunningTurn.ConversationId != conv.Id {
		t.Fatalf("expected runningTurn in runtime response: %d %s", r.status, r.body)
	}

	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)

	forceRuntimePath := runtimePath + "/force-stop"
	for _, tc := range []struct {
		name, reqPath, token string
		status               int
	}{
		{"anonymous", forceRuntimePath, "", 401},
		{"viewer", forceRuntimePath, viewer.AccessToken, 403},
		{"non-owner member", forceRuntimePath, otherMember.AccessToken, 403},
		{"foreign workspace", "/api/workspaces/" + otherWS.Id.String() + "/bots/" + bot.Id.String() + "/runtime/force-stop", owner.AccessToken, 404},
		{"unknown bot", base + "/bots/" + uuid.NewString() + "/runtime/force-stop", owner.AccessToken, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := h.request(http.MethodPost, tc.reqPath, nil, tc.token, nil, true)
			if resp.status != tc.status {
				t.Fatalf("runtime force-stop %s: %d want %d: %s", tc.name, resp.status, tc.status, resp.body)
			}
		})
	}

	// Bot creator member, admin, or owner can force-stop from bot runtime controls.
	r = h.request(http.MethodPost, forceRuntimePath, nil, admin.AccessToken, nil, true)
	if r.status != http.StatusOK {
		t.Fatalf("admin runtime force-stop: %d %s", r.status, r.body)
	}
	var updatedRT apigen.BotRuntime
	r.decode(t, &updatedRT)
	if updatedRT.RunningTurn != nil {
		t.Fatalf("expected runningTurn cleared after force-stop, got %+v", updatedRT.RunningTurn)
	}

	// Now simulate the second turn starting and becoming orphaned past run_deadline_at + 5m
	// with no new incoming messages.
	if err := q.StartBotTurn(t.Context(), db.StartBotTurnParams{
		WorkspaceID:   wsPG,
		ID:            pgtype.UUID{Bytes: secondTurnID, Valid: true},
		AsOf:          pgtype.Timestamptz{Time: h.clock.Now().UTC(), Valid: true},
		RunDeadlineAt: pgtype.Timestamptz{Time: h.clock.Now().UTC().Add(10 * time.Minute), Valid: true},
	}); err != nil {
		t.Fatalf("StartBotTurn second: %v", err)
	}
	if _, err := secretrequests.CreateRequest(t.Context(), h.pool, secretrequests.CreateInput{
		WorkspaceID: ws, BotID: bot.Id, ConversationID: conv.Id, TurnID: secondTurnID,
		Kind: secretrequests.KindCLIEgress, AdapterID: "github_api", Reason: "Fixture",
		ToolCallID: "call-1", EnvPlaceholderName: "GH_TOKEN", Now: h.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}
	// Restore second turn to running (CreateRequest moves it to waiting_secret) to test running reaper + request cancel.
	if _, err := h.pool.Exec(t.Context(), `UPDATE bot_turns SET status='running' WHERE id=$1`, secondTurnID); err != nil {
		t.Fatalf("restore running: %v", err)
	}

	// Before deadline + 5m grace, ExpireStaleTurns leaves it untouched.
	h.clock.Advance(14 * time.Minute)
	if expired, err := h.runtime.ExpireStaleTurns(t.Context()); err != nil || expired != 0 {
		t.Fatalf("expected 0 expired before grace, got %d err=%v", expired, err)
	}

	// Past deadline + 5m grace, ExpireStaleTurns clears it without a new message arriving.
	h.clock.Advance(2 * time.Minute)
	beforeEvents := len(events.events())
	expired, err := h.runtime.ExpireStaleTurns(t.Context())
	if err != nil || expired != 1 {
		t.Fatalf("expected 1 expired after grace, got %d err=%v", expired, err)
	}
	row, err := q.GetBotTurn(t.Context(), db.GetBotTurnParams{WorkspaceID: wsPG, ID: pgtype.UUID{Bytes: secondTurnID, Valid: true}})
	if err != nil || row.Status != "interrupted" || row.ErrorCode != "engine.worker_lost" {
		t.Fatalf("expected worker_lost interrupted turn, got %+v err=%v", row, err)
	}
	var pendingReqs int
	if err := h.pool.QueryRow(t.Context(), `SELECT count(*) FROM secret_requests WHERE turn_id=$1 AND status='pending'`, secondTurnID).Scan(&pendingReqs); err != nil {
		t.Fatalf("query secret_requests: %v", err)
	}
	if pendingReqs != 0 {
		t.Fatalf("expected secret requests cancelled, remaining=%d", pendingReqs)
	}
	published := events.events()[beforeEvents:]
	if len(published) != 1 || published[0].Payload.Status != "idle" {
		t.Fatalf("expected idle status event on reap, got %+v", published)
	}
}
