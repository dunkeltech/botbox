// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/api"
	"github.com/dunkeltech/botbox/backend/internal/approvals"
	"github.com/dunkeltech/botbox/backend/internal/budgets"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/groups"
	"github.com/dunkeltech/botbox/backend/internal/mcpproxy"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/dunkeltech/botbox/backend/internal/secrets/mitmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

type bodyReadHook struct {
	io.Reader
	beforeRead func()
}

func (r bodyReadHook) Read(p []byte) (int, error) {
	r.beforeRead()
	return r.Reader.Read(p)
}

func TestPhase6ApprovalDecisions(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 300})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-seed")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)
	eve, _ := h.inviteAndAcceptNewUser(owner.AccessToken, otherWS.Id, "eve@other.com", "owner", "Eve", "CorrectHorse123!")

	reply := "done"
	toolName := "git"
	var tool string
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: func(_ context.Context, _ engine.Session, emit func(engine.Event) error) error {
		if tool != "" {
			if err := emit(engine.Event{Kind: engine.EventKindToolCall, ToolName: toolName, ToolInput: []byte(tool)}); err != nil {
				return err
			}
		}
		if reply == "" {
			return nil
		}
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: reply})
	}}
	members := []any{groupUser(viewer.User.Id, "reader"), groupBot(atlas.Id, "lead")}
	customRule := []any{map[string]any{"kind": "custom", "label": "ship the release"}}

	if r := h.request(http.MethodGet, base+"/approvals", nil, "", nil, false); r.status != http.StatusUnauthorized {
		t.Fatalf("unauth list=%d", r.status)
	}
	if r := h.request(http.MethodGet, base+"/approvals?status=nope", nil, member.AccessToken, nil, false); r.status != http.StatusBadRequest || r.errorCode(t) != "validation_error" {
		t.Fatalf("status=%d %s", r.status, r.body)
	}

	push := askGroup(t, h, base, member.AccessToken, "Push", atlas.Id, false, 20, []any{map[string]any{"kind": "push_protected", "label": ""}}, members)
	tool, reply = "push the remaining notes", ""
	postGroup(t, h, base, member.AccessToken, push.Id, "@Atlas status")
	drainTurns(t, worker, queue, 2)
	if paused := getGroup(t, h, base, member.AccessToken, push.Id); paused.Paused || len(queue.jobs) != 0 {
		t.Fatalf("unmatched push paused=%v jobs=%d", paused.Paused, len(queue.jobs))
	}
	toolName = "mcp__botbox_team__request_sandbox_http_access"
	tool = `{"reason":"Review the preview before we push to main"}`
	postGroup(t, h, base, member.AccessToken, push.Id, "@Atlas review the preview")
	drainTurns(t, worker, queue, 2)
	if paused := getGroup(t, h, base, member.AccessToken, push.Id); paused.Paused {
		t.Fatal("sandbox access reason triggered a protected-push approval")
	}
	toolName, tool = "mcp__botbox_team__list_sandbox_destination_bots", "{}"
	postGroup(t, h, base, member.AccessToken, push.Id, "@Atlas find the preview bot")
	drainTurns(t, worker, queue, 2)
	for _, message := range groupHistory(t, h, base, member.AccessToken, push.Id).Messages {
		if strings.HasPrefix(message.Content, "mcp__botbox_team__") {
			t.Fatalf("sandbox team tool left a generic trace: %q", message.Content)
		}
	}
	// The egress proxy holds the push itself (ADR-0047). Text that only names
	// a push must not open a card that a human could approve for nothing.
	toolName = "git"
	tool = "push origin main"
	postGroup(t, h, base, member.AccessToken, push.Id, "@Atlas publish")
	drainTurns(t, worker, queue, 2)
	if pushed := getGroup(t, h, base, member.AccessToken, push.Id); pushed.Paused || len(pushCards(listApprovals(t, h, base, member.AccessToken, ""), apigen.ApprovalStatusPending)) != 0 {
		t.Fatalf("tool text opened a push card: %s", mustJSON(pushed))
	}

	tool, reply = "", "please ship the release"
	ship := askGroup(t, h, base, member.AccessToken, "Ship", atlas.Id, true, 20, customRule, members)
	postGroup(t, h, base, member.AccessToken, ship.Id, "@Atlas go")
	drainTurns(t, worker, queue, 3)
	card := findApproval(t, listApprovals(t, h, base, member.AccessToken, ""), apigen.ApprovalKindCustom, "")
	if card.Label == nil || *card.Label != "ship the release" {
		t.Fatalf("label=%v", card.Label)
	}
	before := getGroup(t, h, base, member.AccessToken, ship.Id)
	if !before.Paused || before.PauseReason != "approval" || before.TurnsSinceHuman != 1 || len(queue.jobs) != 0 {
		t.Fatalf("custom pause=%s jobs=%d", mustJSON(before), len(queue.jobs))
	}
	ownerList := listApprovals(t, h, base, owner.AccessToken, "pending")
	if approvalIDs(ownerList)[card.Id] {
		t.Fatal("non-member owner saw the group approval")
	}
	if !approvalIDs(listApprovals(t, h, base, viewer.AccessToken, "pending"))[card.Id] {
		t.Fatal("viewer member cannot see the card")
	}
	decision := base + "/approvals/" + card.Id.String() + "/decision"
	if r := h.request(http.MethodPost, decision, map[string]any{"decision": "approved"}, "", nil, true); r.status != http.StatusUnauthorized {
		t.Fatalf("unauth decide=%d", r.status)
	}
	if r := h.request(http.MethodPost, decision, map[string]any{"decision": "approved"}, member.AccessToken, nil, false); r.status != http.StatusForbidden || r.errorCode(t) != "auth.csrf_required" {
		t.Fatalf("csrf=%d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, decision, map[string]any{}, member.AccessToken, nil, true); r.status != http.StatusBadRequest {
		t.Fatalf("missing=%d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, decision, map[string]any{"decision": "maybe"}, member.AccessToken, nil, true); r.status != http.StatusBadRequest || r.errorCode(t) != "validation_error" {
		t.Fatalf("bad decision=%d %s", r.status, r.body)
	}
	req := httptest.NewRequest(http.MethodPost, decision, bodyReadHook{
		Reader: bytes.NewBufferString(`{"decision":"maybe"}`),
		beforeRead: sync.OnceFunc(func() {
			var id uuid.UUID
			err := h.pool.QueryRow(t.Context(), `SELECT id FROM approvals WHERE workspace_id = $1 AND id = $2 FOR UPDATE NOWAIT`, ws, card.Id).Scan(&id)
			if err != nil || id != card.Id {
				t.Errorf("approval locked while reading the request: %v", err)
			}
		}),
	})
	req.Header.Set("Authorization", "Bearer "+member.AccessToken)
	req.Header.Set("X-BotBox-CSRF", "1")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid streamed decision = %d %s", rec.Code, rec.Body)
	}
	if r := h.request(http.MethodPost, decision, map[string]any{"decision": "approved"}, viewer.AccessToken, nil, true); r.status != http.StatusForbidden || r.errorCode(t) != "auth.forbidden" {
		t.Fatalf("viewer=%d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, base+"/approvals/"+card.Id.String()+"/decision", map[string]any{"decision": "approved"}, eve.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross workspace=%d %s", r.status, r.body)
	}
	otherBase := "/api/workspaces/" + otherWS.Id.String()
	if r := h.request(http.MethodPost, otherBase+"/approvals/"+card.Id.String()+"/decision", map[string]any{"decision": "approved"}, eve.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("other workspace id=%d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, decision, map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("approve=%d %s", r.status, r.body)
	}
	resumed := getGroup(t, h, base, member.AccessToken, ship.Id)
	if resumed.Paused || resumed.TurnsSinceHuman != 1 || len(queue.jobs) != 1 {
		t.Fatalf("resume paused=%v turns=%d jobs=%d", resumed.Paused, resumed.TurnsSinceHuman, len(queue.jobs))
	}
	if r := h.request(http.MethodPost, decision, map[string]any{"decision": "denied"}, member.AccessToken, nil, true); r.status != http.StatusConflict || r.errorCode(t) != "approval.conflict" {
		t.Fatalf("second=%d %s", r.status, r.body)
	}
	assertDecisionAudit(t, h, ws, "approved", "custom")
	reply = "done"
	drainTurns(t, worker, queue, 2)

	tool, reply = "", "ship the release"
	denied := askGroup(t, h, base, member.AccessToken, "Deny", atlas.Id, false, 20, customRule, members)
	postGroup(t, h, base, member.AccessToken, denied.Id, "check this")
	drainTurns(t, worker, queue, 2)
	denyCard := findApproval(t, listApprovals(t, h, base, member.AccessToken, "pending"), apigen.ApprovalKindCustom, "")
	if r := h.request(http.MethodPost, base+"/approvals/"+denyCard.Id.String()+"/decision", map[string]any{"decision": "denied"}, admin.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("deny=%d %s", r.status, r.body)
	}
	afterDeny := getGroup(t, h, base, member.AccessToken, denied.Id)
	if !afterDeny.Paused || afterDeny.PauseReason != "approval" || afterDeny.TurnsSinceHuman != 1 || len(queue.jobs) != 0 {
		t.Fatalf("deny left paused=%s jobs=%d", mustJSON(afterDeny), len(queue.jobs))
	}
	if !historyHas(groupHistory(t, h, base, member.AccessToken, denied.Id), "Denied · this request stays blocked") {
		t.Fatal("missing deny notice")
	}

	reply = "done"
	limited := askGroup(t, h, base, member.AccessToken, "Limit", atlas.Id, true, 1, customRule, members)
	postGroup(t, h, base, member.AccessToken, limited.Id, "once")
	drainTurns(t, worker, queue, 3)
	limitedGroup := getGroup(t, h, base, member.AccessToken, limited.Id)
	if !limitedGroup.Paused || limitedGroup.PauseReason != "turn_limit" || limitedGroup.TurnsSinceHuman != 1 {
		t.Fatalf("limit=%s", mustJSON(limitedGroup))
	}
	var trigger uuid.UUID
	for _, message := range groupHistory(t, h, base, member.AccessToken, limited.Id).Messages {
		if message.SenderType == apigen.ChatMessageSenderTypeUser {
			trigger = message.Id
		}
	}
	tx, err := h.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = approvals.Open(context.Background(), db.New(tx), approvals.Card{
		WorkspaceID:      pgtype.UUID{Bytes: ws, Valid: true},
		ConversationID:   pgtype.UUID{Bytes: limited.Id, Valid: true},
		BotID:            pgtype.UUID{Bytes: atlas.Id, Valid: true},
		TriggerMessageID: pgtype.UUID{Bytes: trigger, Valid: true},
		Kind:             "custom",
		Label:            "ship the release",
	}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	limitCard := findApproval(t, listApprovals(t, h, base, member.AccessToken, "pending"), apigen.ApprovalKindCustom, "")
	if r := h.request(http.MethodPost, base+"/approvals/"+limitCard.Id.String()+"/decision", map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("limit decide=%d %s", r.status, r.body)
	}
	stays := getGroup(t, h, base, member.AccessToken, limited.Id)
	if !stays.Paused || stays.PauseReason != "turn_limit" || stays.TurnsSinceHuman != 1 || len(queue.jobs) != 0 {
		t.Fatalf("turn limit moved=%s jobs=%d", mustJSON(stays), len(queue.jobs))
	}

	quill := createPiBot(t, h, base, owner.AccessToken, "Quill", "quill-seed")
	reply = "ship the release"
	full := askGroup(t, h, base, member.AccessToken, "Full", quill.Id, false, 20, customRule, []any{groupBot(quill.Id, "lead"), groupUser(viewer.User.Id, "reader")})
	postGroup(t, h, base, member.AccessToken, full.Id, "fill card")
	drainTurns(t, worker, queue, 2)
	fullCard := findApproval(t, listApprovals(t, h, base, member.AccessToken, "pending"), apigen.ApprovalKindCustom, "")
	filler := askGroup(t, h, base, member.AccessToken, "Filler", quill.Id, false, 100, []any{}, []any{groupBot(quill.Id, "lead")})
	for range 100 {
		postGroup(t, h, base, member.AccessToken, filler.Id, "fill")
	}
	if len(queue.jobs) != 100 {
		t.Fatalf("filled %d", len(queue.jobs))
	}
	if r := h.request(http.MethodPost, base+"/approvals/"+fullCard.Id.String()+"/decision", map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusTooManyRequests || r.errorCode(t) != "chat.queue_full" {
		t.Fatalf("queue=%d %s", r.status, r.body)
	}
	if len(queue.jobs) != 100 {
		t.Fatalf("rollback queued %d", len(queue.jobs))
	}
	still := findApproval(t, listApprovals(t, h, base, member.AccessToken, "pending"), apigen.ApprovalKindCustom, "")
	if still.Id != fullCard.Id || still.Status != apigen.ApprovalStatusPending {
		t.Fatalf("decision was kept %+v", still)
	}

	meter := createPiBot(t, h, base, owner.AccessToken, "Meter", "meter-seed")
	budget := map[string]any{"botId": meter.Id, "period": "day", "limitMicros": 100}
	price := map[string]any{"provider": "openrouter", "model": "openrouter/fixture", "inputMicrosPerMillion": 1000000, "outputMicrosPerMillion": 1000000, "cacheMicrosPerMillion": 1000000}
	if r := h.request(http.MethodPut, base+"/budgets", budget, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("budget=%d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPut, base+"/model-prices", price, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("price=%d %s", r.status, r.body)
	}
	opened := h.request(http.MethodPost, base+"/bots/"+meter.Id.String()+"/dm", nil, owner.AccessToken, nil, true)
	var conversation apigen.ChatConversation
	opened.decode(t, &conversation)
	if r := h.request(http.MethodPost, base+"/conversations/"+conversation.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "Meter this turn"}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("dm=%d %s", r.status, r.body)
	}
	meterJob := queue.jobs[len(queue.jobs)-1]
	if meterJob.BotID != meter.Id {
		t.Fatalf("meter job=%v", meterJob.BotID)
	}
	worker.Execute = func(ctx context.Context, s engine.Session, _ func(engine.Event) error) error {
		return recordMeteredFixture(ctx, h, s, 100, true)
	}
	if err := worker.Process(context.Background(), meterJob); err != nil {
		t.Fatal(err)
	}
	if err := budgets.Check(context.Background(), h.queries, ws, meter.Id, h.clock.Now()); !errors.Is(err, llmproxy.ErrBudgetExceeded) {
		t.Fatalf("phase4 check=%v", err)
	}
	phase4 := findApproval(t, listApprovals(t, h, base, admin.AccessToken, "pending"), apigen.ApprovalKindRaiseBudget, "")
	if phase4.BudgetId == nil || phase4.ConversationId != nil {
		t.Fatalf("phase4 card=%+v", phase4)
	}
	if approvalIDs(listApprovals(t, h, base, member.AccessToken, "pending"))[phase4.Id] {
		t.Fatal("member saw a workspace budget approval")
	}
	if r := h.request(http.MethodPost, base+"/approvals/"+phase4.Id.String()+"/decision", map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("member phase4=%d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, base+"/approvals/"+phase4.Id.String()+"/decision", map[string]any{"decision": "approved"}, admin.AccessToken, nil, true); r.status != http.StatusConflict || r.errorCode(t) != "approval.cap_not_raised" {
		t.Fatalf("cap=%d %s", r.status, r.body)
	}
	budget["limitMicros"] = 200
	if r := h.request(http.MethodPut, base+"/budgets", budget, admin.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("raise=%d %s", r.status, r.body)
	}
	if approvalIDs(listApprovals(t, h, base, admin.AccessToken, "pending"))[phase4.Id] {
		t.Fatal("budget endpoint left the phase 4 approval pending")
	}
}

func TestPhase6BlockedHostApproval(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 20})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-seed")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	if r := h.request(http.MethodPatch, base+"/bots/"+atlas.Id.String()+"/egress", map[string]any{"policy": "allowlist", "allowedHosts": []string{"docs.example.com"}, "expectedRevision": 0}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("egress=%d %s", r.status, r.body)
	}
	group := askGroup(t, h, base, member.AccessToken, "Hosts", atlas.Id, false, 20, []any{map[string]any{"kind": "new_host"}}, []any{groupBot(atlas.Id, "lead")})
	started := make(chan struct{})
	release := make(chan struct{})
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: func(_ context.Context, _ engine.Session, emit func(engine.Event) error) error {
		close(started)
		<-release
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "done"})
	}}
	postGroup(t, h, base, member.AccessToken, group.Id, "look up the docs")
	errCh := make(chan error, 1)
	job := queue.jobs[0]
	queue.jobs = queue.jobs[1:]
	go func() {
		errCh <- worker.Process(context.Background(), job)
	}()
	select {
	case err := <-errCh:
		t.Fatal(err)
	case <-started:
	}
	client, upstream := botProxyClient(t, h, ws, atlas.Id)
	defer upstream.Close()
	if resp, err := client.Get("https://docs.example.com/guide"); err != nil {
		t.Fatalf("allowed host failed: %v", err)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	mustFailGet(t, client, "https://evil.example.com/secret")
	mustFailGet(t, client, "https://port.example.com:8443/secret")
	mustFailGet(t, client, "https://sneak.example.com/secret")
	const reason = "Read the integration docs needed to verify the API."
	team := groups.TeamTools{Pool: h.pool, Now: h.clock.Now}
	explain := func(workspaceID, botID, turnID uuid.UUID, host, text string) (bool, string) {
		t.Helper()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"explain_egress_request","arguments":{"host":%q,"reason":%q,"turn_id":%q}}}`, host, text, turnID)
		rec := httptest.NewRecorder()
		mcpproxy.TeamHandler(team, nil, workspaceID, botID).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		var reply struct {
			Result *struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK || reply.Result == nil || len(reply.Result.Content) != 1 {
			t.Fatalf("unexpected explanation response status %d, error %v", rec.Code, err)
		}
		return reply.Result.IsError, reply.Result.Content[0].Text
	}
	for _, invalid := range []struct {
		name                 string
		workspace, bot, turn uuid.UUID
		host, text           string
	}{
		{"different workspace", uuid.New(), atlas.Id, job.TurnID, "evil.example.com", reason},
		{"different bot", ws, uuid.New(), job.TurnID, "evil.example.com", reason},
		{"unknown turn", ws, atlas.Id, uuid.New(), "evil.example.com", reason},
		{"allowed host", ws, atlas.Id, job.TurnID, "docs.example.com", reason},
		{"blocked port", ws, atlas.Id, job.TurnID, "port.example.com", reason},
		{"sensitive reason", ws, atlas.Id, job.TurnID, "evil.example.com", "Use eyJdummyheader123.eyJdummypayload123.dummysignature123"},
	} {
		if isError, message := explain(invalid.workspace, invalid.bot, invalid.turn, invalid.host, invalid.text); !isError || strings.Contains(message, invalid.text) {
			t.Errorf("%s unexpectedly accepted or echoed the supplied explanation", invalid.name)
		}
	}
	if isError, message := explain(ws, atlas.Id, job.TurnID, "EVIL.example.com", reason); isError || message != `{"status":"reason_recorded"}` {
		t.Fatalf("record egress reason: %s", message)
	}
	if isError, _ := explain(ws, atlas.Id, job.TurnID, "evil.example.com", "Replace the original explanation."); !isError {
		t.Error("an explained card accepted a replacement reason")
	}
	mustFailGet(t, client, "https://evil.example.com/still-blocked")
	close(release)
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	pending := listApprovals(t, h, base, member.AccessToken, "pending")
	evil := findApproval(t, pending, apigen.ApprovalKindNewHost, "evil.example.com")
	sneak := findApproval(t, pending, apigen.ApprovalKindNewHost, "sneak.example.com")
	if len(pending.Approvals) != 2 || evil.Reason == nil || *evil.Reason != reason || sneak.Reason != nil {
		t.Fatalf("expected two pending approvals and only one explanation, got %+v", pending.Approvals)
	}
	if isError, _ := explain(ws, atlas.Id, job.TurnID, "sneak.example.com", reason); !isError {
		t.Error("a completed turn could still explain a card")
	}
	for _, row := range pending.Approvals {
		if row.Host != nil && *row.Host == "docs.example.com" {
			t.Fatal("allowed host created a card")
		}
		if row.Host != nil && *row.Host == "port.example.com" {
			t.Fatal("port block created a host card")
		}
	}
	if bytes.Contains(mustListBody(t, h, base, member.AccessToken), []byte("triggerMessageId")) {
		t.Fatal("list exposed triggerMessageId")
	}
	if r := h.request(http.MethodPatch, base+"/bots/"+atlas.Id.String()+"/egress", map[string]any{"policy": "allowlist", "allowedHosts": []string{"docs.example.com", "sneak.example.com"}, "expectedRevision": 1}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("patch sneak=%d %s", r.status, r.body)
	}
	// Allowing sneak.example.com via egress PATCH automatically resolves its pending
	// card while keeping evil.example.com pending and the group paused until evil is decided.
	pendingAfterPatch := listApprovals(t, h, base, member.AccessToken, "pending")
	if len(pendingAfterPatch.Approvals) != 1 || pendingAfterPatch.Approvals[0].Id != evil.Id {
		t.Fatalf("expected only evil pending after patching sneak, got %+v", pendingAfterPatch.Approvals)
	}
	if gotSneak := findApprovalWithStatus(t, listApprovals(t, h, base, member.AccessToken, "approved"), apigen.ApprovalKindNewHost, apigen.ApprovalStatusApproved, "sneak.example.com"); gotSneak.Id != sneak.Id {
		t.Fatalf("expected sneak in approved list, got %+v", gotSneak)
	}
	if r := h.request(http.MethodPost, base+"/approvals/"+sneak.Id.String()+"/decision", map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusConflict || r.errorCode(t) != "approval.conflict" {
		t.Fatalf("deciding auto-resolved card=%d %s, want 409 approval.conflict", r.status, r.body)
	}
	mustFailGet(t, client, "https://evil.example.com/still")
	if r := h.request(http.MethodPost, base+"/approvals/"+evil.Id.String()+"/decision", map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("approve host=%d %s", r.status, r.body)
	}
	hosts := egressHosts(t, h, atlas.Id)
	if len(hosts) != 3 || !containsAll(hosts, "docs.example.com", "sneak.example.com", "evil.example.com") {
		t.Fatalf("hosts=%v", hosts)
	}
	if resp, err := client.Get("https://evil.example.com/ok"); err != nil {
		t.Fatalf("approved host failed: %v", err)
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	if r := h.request(http.MethodPost, base+"/approvals/"+evil.Id.String()+"/decision", map[string]any{"decision": "denied"}, member.AccessToken, nil, true); r.status != http.StatusConflict {
		t.Fatalf("second host decision=%d %s", r.status, r.body)
	}
	assertDecisionAudit(t, h, ws, "approved", "new_host")
	// The approval queues Atlas again. Drain it before the next group, or the
	// older turn blocks the new one.
	worker.Execute = func(_ context.Context, _ engine.Session, emit func(engine.Event) error) error {
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "done"})
	}
	drainTurns(t, worker, queue, 2)

	denied := askGroup(t, h, base, member.AccessToken, "Deny host", atlas.Id, false, 20, []any{map[string]any{"kind": "new_host"}}, []any{groupBot(atlas.Id, "lead")})
	started = make(chan struct{})
	release = make(chan struct{})
	worker.Execute = func(_ context.Context, _ engine.Session, emit func(engine.Event) error) error {
		close(started)
		<-release
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "done"})
	}
	postGroup(t, h, base, member.AccessToken, denied.Id, "again")
	job = queue.jobs[0]
	queue.jobs = queue.jobs[1:]
	go func() {
		errCh <- worker.Process(context.Background(), job)
	}()
	select {
	case err := <-errCh:
		t.Fatal(err)
	case <-started:
	}
	before := egressHosts(t, h, atlas.Id)
	mustFailGet(t, client, "https://blocked.example.com/no")
	close(release)
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	blocked := findApproval(t, listApprovals(t, h, base, member.AccessToken, "pending"), apigen.ApprovalKindNewHost, "blocked.example.com")
	if r := h.request(http.MethodPost, base+"/approvals/"+blocked.Id.String()+"/decision", map[string]any{"decision": "denied"}, member.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("deny host=%d %s", r.status, r.body)
	}
	if hosts := egressHosts(t, h, atlas.Id); !sameHosts(before, hosts) {
		t.Fatalf("deny changed hosts %v -> %v", before, hosts)
	}
	mustFailGet(t, client, "https://blocked.example.com/no")
	deniedGroup := getGroup(t, h, base, member.AccessToken, denied.Id)
	if !deniedGroup.Paused || deniedGroup.PauseReason != "approval" {
		t.Fatalf("deny host pause=%s", mustJSON(deniedGroup))
	}
}

func askGroup(t *testing.T, h *testHarness, base, token, name string, lead uuid.UUID, botTalk bool, turnLimit int, rules []any, members []any) apigen.Group {
	t.Helper()
	body := newGroupBody(uuid.New(), name, lead, members)
	body["botTalk"] = botTalk
	body["turnLimit"] = turnLimit
	body["askBefore"] = rules
	r := h.request(http.MethodPost, base+"/groups", body, token, nil, true)
	if r.status != http.StatusCreated {
		t.Fatalf("create %s=%d %s", name, r.status, r.body)
	}
	var group apigen.Group
	r.decode(t, &group)
	return group
}

func listApprovals(t *testing.T, h *testHarness, base, token, status string) apigen.ApprovalList {
	t.Helper()
	path := base + "/approvals"
	if status != "" {
		path += "?status=" + status
	}
	r := h.request(http.MethodGet, path, nil, token, nil, false)
	if r.status != http.StatusOK {
		t.Fatalf("list=%d %s", r.status, r.body)
	}
	var out apigen.ApprovalList
	r.decode(t, &out)
	return out
}

func mustListBody(t *testing.T, h *testHarness, base, token string) []byte {
	t.Helper()
	r := h.request(http.MethodGet, base+"/approvals", nil, token, nil, false)
	if r.status != http.StatusOK {
		t.Fatalf("list=%d %s", r.status, r.body)
	}
	return r.body
}

func findApproval(t *testing.T, list apigen.ApprovalList, kind apigen.ApprovalKind, host string) apigen.Approval {
	t.Helper()
	return findApprovalWithStatus(t, list, kind, apigen.ApprovalStatusPending, host)
}

func findApprovalWithStatus(t *testing.T, list apigen.ApprovalList, kind apigen.ApprovalKind, status apigen.ApprovalStatus, host string) apigen.Approval {
	t.Helper()
	for _, row := range list.Approvals {
		if row.Kind != kind || row.Status != status {
			continue
		}
		if host != "" && (row.Host == nil || *row.Host != host) {
			continue
		}
		return row
	}
	t.Fatalf("missing %s %s host=%s in %d rows", status, kind, host, len(list.Approvals))
	return apigen.Approval{}
}

func approvalIDs(list apigen.ApprovalList) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, row := range list.Approvals {
		out[row.Id] = true
	}
	return out
}

func assertDecisionAudit(t *testing.T, h *testHarness, ws uuid.UUID, decision, kind string) {
	t.Helper()
	var raw []byte
	if err := h.pool.QueryRow(context.Background(), `SELECT metadata FROM audit_log WHERE workspace_id=$1 AND action='approval.decided' ORDER BY created_at DESC LIMIT 1`, ws).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var meta map[string]string
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	if len(meta) != 2 || meta["decision"] != decision || meta["kind"] != kind {
		t.Fatalf("audit=%s", raw)
	}
}

func egressHosts(t *testing.T, h *testHarness, bot uuid.UUID) []string {
	t.Helper()
	var hosts []string
	if err := h.pool.QueryRow(context.Background(), `SELECT allowed_hosts FROM egress_rules WHERE bot_id=$1`, bot).Scan(&hosts); err != nil {
		t.Fatal(err)
	}
	return hosts
}

func mustFailGet(t *testing.T, client *http.Client, rawURL string) {
	t.Helper()
	resp, err := client.Get(rawURL)
	if resp != nil && resp.Body != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatalf("%s was reachable", rawURL)
	}
}

func containsAll(got []string, want ...string) bool {
	have := map[string]bool{}
	for _, host := range got {
		have[host] = true
	}
	for _, host := range want {
		if !have[host] {
			return false
		}
	}
	return true
}

func sameHosts(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	return containsAll(a, b...) && containsAll(b, a...)
}

func botProxyClient(t *testing.T, h *testHarness, ws, bot uuid.UUID) (*http.Client, *httptest.Server) {
	t.Helper()
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	ca, err := mitmproxy.NewBotCA(bot.String())
	if err != nil {
		t.Fatal(err)
	}
	upURL, _ := url.Parse(upstream.URL)
	handler, err := api.NewBotEgressProxyHandler(api.BotEgressProxyDeps{
		Pool:            h.pool,
		KeyRing:         h.keyRing,
		WorkspaceID:     ws,
		BotID:           bot,
		CA:              ca,
		UpstreamRootCAs: upstream.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, upURL.Host)
		},
		Logger: h.logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	proxySrv := httptest.NewServer(handler)
	t.Cleanup(proxySrv.Close)
	proxyURL, _ := url.Parse(proxySrv.URL)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca.CertPEM())
	roots.AddCert(upstream.Certificate())
	client := &http.Client{Transport: &http.Transport{
		Proxy:             http.ProxyURL(proxyURL),
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    roots,
		},
	}}
	return client, upstream
}

func TestStaleHostApprovalAutoResolutionAndIdempotency(t *testing.T) {
	t.Parallel()

	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 20})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	var otherWS apigen.WorkspaceSummary
	if r := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Foreign", "slug": "foreign"}, owner.AccessToken, nil, true); r.status != http.StatusCreated && r.status != http.StatusOK {
		t.Fatalf("create second workspace=%d %s", r.status, r.body)
	} else {
		r.decode(t, &otherWS)
	}

	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-seed")

	if r := h.request(http.MethodPatch, base+"/bots/"+atlas.Id.String()+"/egress", map[string]any{
		"policy":           "allowlist",
		"allowedHosts":     []string{"docs.example.com"},
		"blockedHosts":     []string{"*.blocked.example", "exact.blocked.example"},
		"expectedRevision": 0,
	}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("seed egress=%d %s", r.status, r.body)
	}

	g1 := askGroup(t, h, base, member.AccessToken, "GroupOne", atlas.Id, false, 20, []any{map[string]any{"kind": "new_host"}}, []any{groupBot(atlas.Id, "lead")})
	g2 := askGroup(t, h, base, member.AccessToken, "GroupTwo", atlas.Id, false, 20, []any{map[string]any{"kind": "new_host"}}, []any{groupBot(atlas.Id, "lead"), groupUser(viewer.User.Id, "reader")})
	// Seed a runnable message in g2 so approving a paused group approval has a turn message to resume.
	postGroup(t, h, base, member.AccessToken, g2.Id, "initial task in g2")
	queue.jobs = nil

	seedPendingHostCard := func(convID *uuid.UUID, host string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		payload, _ := json.Marshal(map[string]string{"host": host})
		var convPG pgtype.UUID
		if convID != nil {
			convPG = pgtype.UUID{Bytes: *convID, Valid: true}
			if _, err := h.pool.Exec(context.Background(), `UPDATE conversations SET paused = true, pause_reason = 'approval' WHERE workspace_id = $1 AND id = $2`, ws, *convID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.pool.Exec(context.Background(), `
			INSERT INTO approvals (id, workspace_id, conversation_id, bot_id, kind, status, payload)
			VALUES ($1, $2, $3, $4, 'new_host', 'pending', $5)`,
			id, ws, convPG, atlas.Id, payload,
		); err != nil {
			t.Fatal(err)
		}
		return id
	}

	// 1. Wildcard & open-mode PATCH auto-resolves matching cards while keeping wildcard-blocked pending.
	cdnA := seedPendingHostCard(&g1.Id, "a.cdn.example")
	cdnB := seedPendingHostCard(&g1.Id, "b.cdn.example")
	wildBlocked := seedPendingHostCard(&g1.Id, "sub.blocked.example")
	if r := h.request(http.MethodPatch, base+"/bots/"+atlas.Id.String()+"/egress", map[string]any{
		"policy":           "allowlist",
		"allowedHosts":     []string{"docs.example.com", "*.cdn.example"},
		"expectedRevision": 1,
	}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("patch wildcard=%d %s", r.status, r.body)
	}
	pending := listApprovals(t, h, base, member.AccessToken, "pending")
	if len(pending.Approvals) != 1 || pending.Approvals[0].Id != wildBlocked {
		t.Fatalf("wildcard patch should leave only sub.blocked.example pending, got %+v", pending.Approvals)
	}
	if !getGroup(t, h, base, member.AccessToken, g1.Id).Paused {
		t.Fatal("g1 should stay paused while wildBlocked remains pending")
	}
	approved := listApprovals(t, h, base, member.AccessToken, "approved")
	for _, wantID := range []uuid.UUID{cdnA, cdnB} {
		found := false
		for _, a := range approved.Approvals {
			if a.Id == wantID {
				found = true
			}
		}
		if !found {
			t.Fatalf("wildcard card %s not auto-resolved", wantID)
		}
	}

	// Switching to open policy auto-resolves non-blocked hosts but leaves wildcard-blocked card pending.
	openHost := seedPendingHostCard(&g2.Id, "open.example.org")
	if r := h.request(http.MethodPatch, base+"/bots/"+atlas.Id.String()+"/egress", map[string]any{
		"policy":           "open",
		"allowedHosts":     []string{"docs.example.com", "*.cdn.example"},
		"expectedRevision": 2,
	}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("patch open=%d %s", r.status, r.body)
	}
	if getGroup(t, h, base, member.AccessToken, g2.Id).Paused {
		t.Fatal("g2 should unpause once open policy auto-resolves its only pending approval")
	}
	if got := findApprovalWithStatus(t, listApprovals(t, h, base, member.AccessToken, "approved"), apigen.ApprovalKindNewHost, apigen.ApprovalStatusApproved, "open.example.org"); got.Id != openHost {
		t.Fatalf("open-mode host not auto-resolved: %+v", got)
	}

	// Restore allowlist (rev 4) so exact-block & wildcard-block negative checks hold.
	if r := h.request(http.MethodPatch, base+"/bots/"+atlas.Id.String()+"/egress", map[string]any{
		"policy":           "allowlist",
		"allowedHosts":     []string{"docs.example.com"},
		"blockedHosts":     []string{"*.blocked.example", "exact.blocked.example"},
		"expectedRevision": 3,
	}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("restore allowlist=%d %s", r.status, r.body)
	}

	// 2. Duplicate pending cards across g1 & g2 for the same newly approved host: approving one closes both.
	postGroup(t, h, base, member.AccessToken, g1.Id, "resume me after dup1")
	queue.jobs = nil
	dup1 := seedPendingHostCard(&g1.Id, "shared.example.com")
	dup2 := seedPendingHostCard(&g2.Id, "shared.example.com")
	if r := h.request(http.MethodPost, base+"/approvals/"+dup1.String()+"/decision", map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("approve dup1=%d %s", r.status, r.body)
	}
	if getGroup(t, h, base, member.AccessToken, g2.Id).Paused {
		t.Fatal("g2 should unpause when sibling duplicate host approval closes")
	}
	for _, a := range listApprovals(t, h, base, member.AccessToken, "pending").Approvals {
		if a.Id == dup1 || a.Id == dup2 {
			t.Fatalf("duplicate host approval %s stayed pending", a.Id)
		}
	}
	if len(queue.jobs) != 1 || queue.jobs[0].BotID != atlas.Id {
		t.Fatalf("expected resumed turn for Atlas, got %+v", queue.jobs)
	}
	var resumedConvID uuid.UUID
	if err := h.pool.QueryRow(context.Background(), `SELECT conversation_id FROM bot_turns WHERE workspace_id = $1 AND id = $2`, ws, queue.jobs[0].TurnID).Scan(&resumedConvID); err != nil {
		t.Fatal(err)
	}
	if resumedConvID != g1.Id {
		t.Fatalf("resumed turn conversation=%s want=%s", resumedConvID, g1.Id)
	}
	queue.jobs = nil

	// 3. Idempotent manual approve of a pre-existing stale pending card (seeded for docs.example.com).
	staleID := seedPendingHostCard(&g2.Id, "docs.example.com")
	// Negative: viewer forbidden (403) and cross-workspace not found (404), card stays pending.
	if r := h.request(http.MethodPost, base+"/approvals/"+staleID.String()+"/decision", map[string]any{"decision": "approved"}, viewer.AccessToken, nil, true); r.status != http.StatusForbidden {
		t.Fatalf("viewer approve stale=%d %s, want 403", r.status, r.body)
	}
	if r := h.request(http.MethodPost, "/api/workspaces/"+otherWS.Id.String()+"/approvals/"+staleID.String()+"/decision", map[string]any{"decision": "approved"}, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace stale=%d %s, want 404", r.status, r.body)
	}
	var beforeResp apigen.EgressPolicyResponse
	h.request(http.MethodGet, base+"/bots/"+atlas.Id.String()+"/egress", nil, owner.AccessToken, nil, false).decode(t, &beforeResp)
	if r := h.request(http.MethodPost, base+"/approvals/"+staleID.String()+"/decision", map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("idempotent approve stale=%d %s", r.status, r.body)
	}
	var afterResp apigen.EgressPolicyResponse
	h.request(http.MethodGet, base+"/bots/"+atlas.Id.String()+"/egress", nil, owner.AccessToken, nil, false).decode(t, &afterResp)
	if afterResp.Revision != beforeResp.Revision {
		t.Fatalf("idempotent approve bumped revision from %d to %d", beforeResp.Revision, afterResp.Revision)
	}
	if getGroup(t, h, base, member.AccessToken, g2.Id).Paused {
		t.Fatal("g2 should unpause after idempotent approve")
	}

	// Negative guards preserved: wildcard-blocked stays 409, non-manager removing exact block stays 403.
	exactBlocked := seedPendingHostCard(&g1.Id, "exact.blocked.example")
	if r := h.request(http.MethodPost, base+"/approvals/"+wildBlocked.String()+"/decision", map[string]any{"decision": "approved"}, owner.AccessToken, nil, true); r.status != http.StatusConflict || r.errorCode(t) != "approval.wildcard_blocked" {
		t.Fatalf("wildcard block=%d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, base+"/approvals/"+exactBlocked.String()+"/decision", map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusForbidden {
		t.Fatalf("non-manager exact block=%d %s", r.status, r.body)
	}

	// Clear wildBlocked & exactBlocked manually via deny so g1 starts clean for startup reconcile test.
	for _, id := range []uuid.UUID{wildBlocked, exactBlocked} {
		if r := h.request(http.MethodPost, base+"/approvals/"+id.String()+"/decision", map[string]any{"decision": "denied"}, owner.AccessToken, nil, true); r.status != http.StatusNoContent {
			t.Fatalf("deny cleanup %s=%d %s", id, r.status, r.body)
		}
	}

	// 4. Startup ReconcileStaleHostApprovals resolves pre-existing stale cards (docs.example.com)
	// and unpauses g2 while leaving disallowed hosts pending in paused g1.
	reconcileAllowed := seedPendingHostCard(&g2.Id, "docs.example.com")
	reconcileBlocked := seedPendingHostCard(&g1.Id, "still.disallowed.example")
	resolvedCount, err := api.ReconcileStaleHostApprovals(context.Background(), h.pool, h.logger)
	if err != nil {
		t.Fatalf("ReconcileStaleHostApprovals: %v", err)
	}
	if resolvedCount != 1 {
		t.Fatalf("resolvedCount=%d want=1", resolvedCount)
	}
	if getGroup(t, h, base, member.AccessToken, g2.Id).Paused {
		t.Fatal("g2 should unpause after startup reconciliation")
	}
	if !getGroup(t, h, base, member.AccessToken, g1.Id).Paused {
		t.Fatal("g1 should stay paused while still.disallowed.example remains pending")
	}
	finalPending := listApprovals(t, h, base, member.AccessToken, "pending")
	if len(finalPending.Approvals) != 1 || finalPending.Approvals[0].Id != reconcileBlocked {
		t.Fatalf("expected only reconcileBlocked pending, got %+v (reconcileAllowed=%s)", finalPending.Approvals, reconcileAllowed)
	}
}
