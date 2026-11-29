// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/authbroker"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secretrequests"
	"github.com/google/uuid"
)

func secretToolCall(id, kind, adapter, reason string) engine.Event {
	input, _ := json.Marshal(map[string]string{"kind": kind, "adapter_id": adapter, "reason": reason, "env_placeholder_name": "GH_TOKEN"})
	if kind == secretrequests.KindBrowserLogin {
		input, _ = json.Marshal(map[string]string{"kind": kind, "adapter_id": adapter, "reason": reason})
	}
	return engine.Event{Kind: engine.EventKindToolCall, ToolID: id, ToolName: "mcp__botbox-desktop__request_secret", ToolInput: input}
}

// sayThen emits reply text and then the tool call, like a model that explains
// what it does before it asks for a secret.
func sayThen(emit func(engine.Event) error, text string, call engine.Event) error {
	if text != "" {
		if err := emit(engine.Event{Kind: engine.EventKindTextDelta, Text: text}); err != nil {
			return err
		}
	}
	return emit(call)
}

func visibleMessages(t *testing.T, h *testHarness, path, token string) []apigen.ChatMessage {
	t.Helper()
	r := h.request(http.MethodGet, path, nil, token, nil, false)
	if r.status != http.StatusOK {
		t.Fatalf("history: %d %s", r.status, r.body)
	}
	var hist apigen.ChatHistory
	r.decode(t, &hist)
	out := []apigen.ChatMessage{}
	for _, m := range hist.Messages {
		if m.Kind != apigen.ChatMessageKindTool {
			out = append(out, m)
		}
	}
	return out
}

func botTextIndexes(messages []apigen.ChatMessage, content string) []int {
	var out []int
	for i, m := range messages {
		if m.Kind == apigen.ChatMessageKindText && m.SenderType == apigen.ChatMessageSenderTypeBot && m.Content == content {
			out = append(out, i)
		}
	}
	return out
}

func secretCardIndexes(messages []apigen.ChatMessage) []int {
	var out []int
	for i, m := range messages {
		if m.Kind == apigen.ChatMessageKindSecretRequest && m.SecretRequest != nil {
			out = append(out, i)
		}
	}
	return out
}

// Regression test: a second secret request in a resumed turn showed its card
// above the text the bot wrote before it, so it looked like the old card was
// reused. Every card must follow the reply text that came before it.
func TestSecretRequestCardFollowsPrecedingReply(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 500})
	owner, _ := h.completeSetup("owner-order@example.com", "CorrectHorse123!", "Owner", "Workspace", "order")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova-order")
	if r := h.request(http.MethodPatch, base+"/bots/"+nova.Id.String()+"/egress", map[string]any{"policy": "allowlist", "allowedHosts": []string{"api.github.com"}, "expectedRevision": 0}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("egress: %d %s", r.status, r.body)
	}

	const (
		firstText  = "Checking repository access."
		secondText = "Authenticated. The repository name is free."
		failText   = "Trying an oversized request."
	)
	runs := 0
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
		runs++
		for _, m := range s.Messages {
			if strings.Contains(m.Content, "oversized") {
				return sayThen(emit, failText, secretToolCall("call_big", secretrequests.KindCLIEgress, "github_api", strings.Repeat("x", secretrequests.MaxReasonBytes+1)))
			}
		}
		switch runs {
		case 1:
			return sayThen(emit, firstText, secretToolCall("call_1", secretrequests.KindCLIEgress, "github_api", "Read the repository"))
		case 2:
			return sayThen(emit, secondText, secretToolCall("call_2", secretrequests.KindCLIEgress, "github_api", "Create the repository"))
		case 3:
			// No text before this request: no empty reply message may appear.
			return sayThen(emit, "", secretToolCall("call_3", secretrequests.KindCLIEgress, "github_api", "Push the first commit"))
		}
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Done."})
	}}

	r := h.request(http.MethodPost, base+"/bots/"+nova.Id.String()+"/dm", nil, owner.AccessToken, nil, true)
	var dm apigen.ChatConversation
	r.decode(t, &dm)
	dmPath := base + "/conversations/" + dm.Id.String()
	send := func(content string) {
		t.Helper()
		if r := h.request(http.MethodPost, dmPath+"/messages", map[string]any{"id": uuid.New(), "content": content}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
			t.Fatalf("send: %d %s", r.status, r.body)
		}
		drainTurns(t, worker, queue, 2)
	}
	fulfillLatest := func() {
		t.Helper()
		messages := visibleMessages(t, h, dmPath+"/messages", owner.AccessToken)
		cards := secretCardIndexes(messages)
		last := messages[cards[len(cards)-1]].SecretRequest
		if last.Status != apigen.SecretRequestStatusPending {
			t.Fatalf("latest card is not pending: %+v", last)
		}
		payload := map[string]any{"secretValue": "order-fixture-value", "scope": "ephemeral"}
		if r := h.request(http.MethodPost, base+"/secret-requests/"+last.SecretRequestId.String()+"/fulfill", payload, owner.AccessToken, nil, true); r.status != http.StatusOK {
			t.Fatalf("fulfill: %d %s", r.status, r.body)
		}
		drainTurns(t, worker, queue, 2)
	}

	send("Create the repository")
	fulfillLatest()
	fulfillLatest()

	messages := visibleMessages(t, h, dmPath+"/messages", owner.AccessToken)
	first, second := botTextIndexes(messages, firstText), botTextIndexes(messages, secondText)
	cards := secretCardIndexes(messages)
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("reply text must be stored exactly once: first=%v second=%v in %+v", first, second, messages)
	}
	if len(cards) != 3 {
		t.Fatalf("want 3 separate cards, got %d in %+v", len(cards), messages)
	}
	if first[0] > cards[0] || cards[0] > second[0] || second[0] > cards[1] || cards[1] > cards[2] {
		t.Fatalf("wrong transcript order: text1=%d card1=%d text2=%d card2=%d card3=%d", first[0], cards[0], second[0], cards[1], cards[2])
	}
	seen := map[uuid.UUID]bool{}
	for _, i := range cards {
		seen[messages[i].SecretRequest.SecretRequestId] = true
	}
	if len(seen) != 3 {
		t.Fatalf("cards must belong to different requests: %+v", seen)
	}
	if messages[cards[0]].SecretRequest.Status != apigen.SecretRequestStatusFulfilled || messages[cards[2]].SecretRequest.Status != apigen.SecretRequestStatusPending {
		t.Fatalf("unexpected card states: first=%s last=%s", messages[cards[0]].SecretRequest.Status, messages[cards[2]].SecretRequest.Status)
	}
	for _, m := range messages[cards[1]+1 : cards[2]] {
		if m.SenderType == apigen.ChatMessageSenderTypeBot && m.Kind == apigen.ChatMessageKindText {
			t.Fatalf("a request without preceding text must not store a reply: %+v", m)
		}
	}

	// A rejected request creates no card; the text is still stored once, by
	// the normal end-of-turn path.
	if r := h.request(http.MethodPost, base+"/secret-requests/"+messages[cards[2]].SecretRequest.SecretRequestId.String()+"/deny", nil, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("deny: %d %s", r.status, r.body)
	}
	drainTurns(t, worker, queue, 2)
	send("oversized")
	messages = visibleMessages(t, h, dmPath+"/messages", owner.AccessToken)
	if got := botTextIndexes(messages, failText); len(got) != 1 {
		t.Fatalf("failed request must keep its text exactly once, got %v", got)
	}
	if got := secretCardIndexes(messages); len(got) != 3 {
		t.Fatalf("failed request must not add a card, got %d", len(got))
	}
}

// Group control lines route work between bots and must not be shown when the
// text is stored early, before a secret card.
func TestSecretRequestPrecedingReplyStripsGroupDirectives(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 500})
	owner, _ := h.completeSetup("owner-order-group@example.com", "CorrectHorse123!", "Owner", "Workspace", "order-group")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-order")
	grp := askGroup(t, h, base, owner.AccessToken, "Order", atlas.Id, false, 20, []any{}, []any{groupBot(atlas.Id, "lead")})

	const body = "I need a GitHub token first."
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: func(_ context.Context, _ engine.Session, emit func(engine.Event) error) error {
		text := body + "\nHandoff to human: [\"" + owner.User.Id.String() + "\"]"
		return sayThen(emit, text, secretToolCall("call_g", secretrequests.KindCLIEgress, "github_api", "Read issues"))
	}}
	postGroup(t, h, base, owner.AccessToken, grp.Id, "@Atlas read the issues")
	drainTurns(t, worker, queue, 2)

	messages := visibleMessages(t, h, base+"/groups/"+grp.Id.String()+"/messages", owner.AccessToken)
	texts, cards := botTextIndexes(messages, body), secretCardIndexes(messages)
	if len(texts) != 1 || len(cards) != 1 || texts[0] > cards[0] {
		t.Fatalf("want stripped text before the card, got texts=%v cards=%v in %+v", texts, cards, messages)
	}
	for _, m := range messages {
		if strings.Contains(m.Content, "Handoff to human:") {
			t.Fatalf("control line leaked into the transcript: %q", m.Content)
		}
	}
}

func TestBrowserLoginCardFollowsPrecedingReply(t *testing.T) {
	svc := authbroker.NewService(authbroker.NewMemoryBrowserEngine())
	handler, err := authbroker.NewHTTPHandler(svc, "order-broker-token-min16")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()
	broker, err := authbroker.NewHTTPClient(srv.URL, "order-broker-token-min16")
	if err != nil {
		t.Fatal(err)
	}
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 500, authBroker: broker})
	svc.SetNow(h.clock.Now)
	owner, _ := h.completeSetup("owner-order-browser@example.com", "CorrectHorse123!", "Owner", "Workspace", "order-browser")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-order-browser")
	grp := askGroup(t, h, base, owner.AccessToken, "Browser order", atlas.Id, false, 20, []any{}, []any{groupBot(atlas.Id, "lead")})

	const text = "Opening the GitHub sign-in page."
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, AuthBroker: broker, Enqueue: queue.Enqueue, Execute: func(_ context.Context, _ engine.Session, emit func(engine.Event) error) error {
		return sayThen(emit, text, secretToolCall("call_b", secretrequests.KindBrowserLogin, "github_web", "Sign in to GitHub"))
	}}
	postGroup(t, h, base, owner.AccessToken, grp.Id, "@Atlas sign in")
	drainTurns(t, worker, queue, 2)

	messages := visibleMessages(t, h, base+"/groups/"+grp.Id.String()+"/messages", owner.AccessToken)
	texts, cards := botTextIndexes(messages, text), secretCardIndexes(messages)
	if len(texts) != 1 || len(cards) != 1 || texts[0] > cards[0] || messages[cards[0]].SecretRequest.Kind != apigen.BrowserLogin {
		t.Fatalf("want text before the browser_login card, got texts=%v cards=%v in %+v", texts, cards, messages)
	}
}

// The preceding reply is saved in the request transaction, so a request that
// cannot pause the turn leaves no orphan text behind.
func TestCreateRequestRollsBackPrecedingReply(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, nil, harnessOpts{turnQueue: &fakeTurnQueue{}, chatLimit: 500})
	owner, _ := h.completeSetup("owner-order-rollback@example.com", "CorrectHorse123!", "Owner", "Workspace", "order-rollback")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	bot := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-order-rollback")
	r := h.request(http.MethodPost, base+"/bots/"+bot.Id.String()+"/dm", nil, owner.AccessToken, nil, true)
	var dm apigen.ChatConversation
	r.decode(t, &dm)
	msgID := uuid.New()
	if _, err := h.queries.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID: pgUUID(msgID), WorkspaceID: pgUUID(ws), ConversationID: pgUUID(dm.Id),
		SenderType: "user", SenderUserID: pgUUID(owner.User.Id), Kind: "text", Content: "start", Metadata: []byte("{}"),
	}); err != nil {
		t.Fatal(err)
	}
	// A queued turn is not running, so the request cannot set waiting_secret.
	turn, err := h.queries.CreateBotTurn(ctx, db.CreateBotTurnParams{WorkspaceID: pgUUID(ws), BotID: pgUUID(bot.Id), ConversationID: pgUUID(dm.Id), MessageID: pgUUID(msgID)})
	if err != nil {
		t.Fatal(err)
	}
	const orphan = "text that must not survive a rollback"
	_, err = secretrequests.CreateRequest(ctx, h.pool, secretrequests.CreateInput{
		WorkspaceID: ws, BotID: bot.Id, ConversationID: dm.Id, TurnID: uuidFromPG(turn.ID),
		Kind: secretrequests.KindCLIEgress, AdapterID: "github_api", Reason: "Read", EnvPlaceholderName: "GH_TOKEN",
		PrecedingReply: orphan, Now: h.clock.Now(),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled for a turn that is not running, got %v", err)
	}
	messages := visibleMessages(t, h, base+"/conversations/"+dm.Id.String()+"/messages", owner.AccessToken)
	if got := botTextIndexes(messages, orphan); len(got) != 0 || len(secretCardIndexes(messages)) != 0 {
		t.Fatalf("rollback left messages behind: %+v", messages)
	}
}
