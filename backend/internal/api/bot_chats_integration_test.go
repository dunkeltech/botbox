// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestBotChatSettingsAndAccess(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-multiple")
	otherBot := createPiBot(t, h, base, owner.AccessToken, "Atlas", "other-multiple")
	var otherWS apigen.WorkspaceSummary
	h.request(http.MethodPost, "/api/workspaces", map[string]string{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true).decode(t, &otherWS)
	botPath := base + "/bots/" + atlas.Id.String()
	chatsPath := botPath + "/chats"
	openDefault := func() apigen.ChatConversation {
		t.Helper()
		var result apigen.ChatConversation
		h.request(http.MethodPost, botPath+"/dm", nil, owner.AccessToken, nil, true).decode(t, &result)
		return result
	}
	defaultChat := openDefault()
	created := h.request(http.MethodPost, chatsPath, map[string]string{"name": "  Export QA ", "instructions": "Check edge cases"}, owner.AccessToken, nil, true)
	if created.status != http.StatusCreated {
		t.Fatalf("create=%d %s", created.status, created.body)
	}
	var chat apigen.BotChat
	created.decode(t, &chat)
	if chat.Id == defaultChat.Id || chat.IsDefault || chat.Name != "Export QA" || chat.Instructions != "Check edge cases" {
		t.Fatalf("unexpected chat: %+v", chat)
	}
	if reopened := openDefault(); reopened.Id != defaultChat.Id {
		t.Fatalf("default DM changed to %s", reopened.Id)
	}
	var legacy []apigen.ChatConversation
	h.request(http.MethodGet, base+"/conversations", nil, owner.AccessToken, nil, false).decode(t, &legacy)
	if len(legacy) != 1 || legacy[0].Id != defaultChat.Id {
		t.Fatalf("legacy default DMs: %+v", legacy)
	}

	chatPath := chatsPath + "/" + chat.Id.String()
	for _, tc := range []struct {
		name, method, path, token string
		body                      any
		status                    int
	}{
		{"anonymous list", "GET", chatsPath, "", nil, 401},
		{"anonymous create", "POST", chatsPath, "", map[string]string{}, 401},
		{"anonymous update", "PATCH", chatPath, "", map[string]string{"name": "Change"}, 401},
		{"viewer create", "POST", chatsPath, viewer.AccessToken, map[string]string{}, 403},
		{"viewer update", "PATCH", chatPath, viewer.AccessToken, map[string]string{"name": "Change"}, 403},
		{"member cannot edit someone else's chat", "PATCH", chatPath, member.AccessToken, map[string]string{"name": "Change"}, 404},
		{"admin cannot edit someone else's chat", "PATCH", chatPath, admin.AccessToken, map[string]string{"name": "Change"}, 404},
		{"other bot with same name", "PATCH", base + "/bots/" + otherBot.Id.String() + "/chats/" + chat.Id.String(), owner.AccessToken, map[string]string{"name": "Change"}, 404},
		{"cross-workspace list", "GET", "/api/workspaces/" + otherWS.Id.String() + "/bots/" + atlas.Id.String() + "/chats", owner.AccessToken, nil, 404},
		{"cross-workspace update", "PATCH", "/api/workspaces/" + otherWS.Id.String() + "/bots/" + atlas.Id.String() + "/chats/" + chat.Id.String(), owner.AccessToken, map[string]string{"name": "Change"}, 404},
		{"invalid bot", "GET", base + "/bots/invalid/chats", owner.AccessToken, nil, 400},
		{"invalid chat", "PATCH", chatsPath + "/invalid", owner.AccessToken, map[string]string{"name": "Change"}, 400},
		{"missing body", "POST", chatsPath, owner.AccessToken, nil, 400},
		{"null field", "POST", chatsPath, owner.AccessToken, map[string]any{"instructions": nil}, 400},
		{"wrong type", "POST", chatsPath, owner.AccessToken, map[string]any{"name": 3}, 400},
		{"unsupported field", "POST", chatsPath, owner.AccessToken, map[string]any{"botId": otherBot.Id}, 400},
		{"name limit", "POST", chatsPath, owner.AccessToken, map[string]string{"name": strings.Repeat("x", 101)}, 400},
		{"instruction character limit", "POST", chatsPath, owner.AccessToken, map[string]string{"instructions": strings.Repeat("x", 4001)}, 400},
		{"instruction byte limit", "POST", chatsPath, owner.AccessToken, map[string]string{"instructions": strings.Repeat("😀", 1025)}, 400},
		{"nul instruction", "POST", chatsPath, owner.AccessToken, map[string]string{"instructions": "before\x00after"}, 400},
		{"empty patch", "PATCH", chatPath, owner.AccessToken, map[string]string{}, 400},
		{"member cannot read someone else's transcript", "GET", base + "/conversations/" + chat.Id.String() + "/messages", member.AccessToken, nil, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := h.request(tc.method, tc.path, tc.body, tc.token, nil, true)
			if result.status != tc.status {
				t.Fatalf("got %d %s, want %d", result.status, result.body, tc.status)
			}
		})
	}
	for _, token := range []string{admin.AccessToken, member.AccessToken, viewer.AccessToken} {
		var own []apigen.BotChat
		h.request(http.MethodGet, chatsPath, nil, token, nil, false).decode(t, &own)
		if len(own) != 0 {
			t.Fatalf("list exposed private chats: %+v", own)
		}
	}

	h.request(http.MethodPatch, chatPath, map[string]string{"name": "QA checklist"}, owner.AccessToken, nil, true).decode(t, &chat)
	if chat.Name != "QA checklist" || chat.Instructions != "Check edge cases" {
		t.Fatalf("rename lost instructions: %+v", chat)
	}
	h.request(http.MethodPatch, chatPath, map[string]string{"instructions": ""}, owner.AccessToken, nil, true).decode(t, &chat)
	if chat.Name != "QA checklist" || chat.Instructions != "" {
		t.Fatalf("clear lost chat name or retained instructions: %+v", chat)
	}
	var own []apigen.BotChat
	h.request(http.MethodGet, chatsPath, nil, owner.AccessToken, nil, false).decode(t, &own)
	if len(own) != 2 || !own[0].IsDefault || own[0].Id != defaultChat.Id || own[1].Id != chat.Id {
		t.Fatalf("own chats: %+v", own)
	}
}

func TestBotChatsKeepTurnHistoryAndInstructionsSeparate(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-context")
	path := base + "/bots/" + atlas.Id.String() + "/chats"
	messagePath := func(id uuid.UUID) string { return base + "/conversations/" + id.String() + "/messages" }
	create := func(instructions string) apigen.BotChat {
		t.Helper()
		var result apigen.BotChat
		response := h.request(http.MethodPost, path, map[string]string{"instructions": instructions}, owner.AccessToken, nil, true)
		if response.status != http.StatusCreated {
			t.Fatalf("create=%d %s", response.status, response.body)
		}
		response.decode(t, &result)
		return result
	}
	first, second := create("Write release notes"), create("Write a QA checklist")
	contexts := make(map[uuid.UUID]engine.Session)
	worker := &engine.Worker{
		Pool: h.pool,
		Now:  h.clock.Now,
		Execute: func(_ context.Context, session engine.Session, emit func(engine.Event) error) error {
			contexts[session.ConversationID] = session
			return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Bot reply"})
		},
	}
	postAndRun := func(id uuid.UUID, message string) {
		t.Helper()
		response := h.request(http.MethodPost, messagePath(id), map[string]any{"id": uuid.New(), "content": message}, owner.AccessToken, nil, true)
		if response.status != http.StatusAccepted {
			t.Fatalf("send=%d %s", response.status, response.body)
		}
		job := queue.jobs[len(queue.jobs)-1]
		if err := worker.Process(t.Context(), job); err != nil {
			t.Fatal(err)
		}
	}
	postAndRun(first.Id, "Customer-facing exports")
	var empty apigen.ChatHistory
	h.request(http.MethodGet, messagePath(second.Id), nil, owner.AccessToken, nil, false).decode(t, &empty)
	if len(empty.Messages) != 0 || len(empty.Turns) != 0 {
		t.Fatalf("second chat inherited history: %+v", empty)
	}

	saved := db.UpsertBotSessionParams{WorkspaceID: pgUUID(ws), BotID: pgUUID(atlas.Id), ConversationID: pgUUID(first.Id), Runner: "pi", ExternalSessionID: "existing-session"}
	if err := h.queries.UpsertBotSession(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	if _, err := h.queries.GetBotSession(t.Context(), db.GetBotSessionParams{
		WorkspaceID: saved.WorkspaceID, BotID: saved.BotID, ConversationID: pgUUID(second.Id),
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("second chat reused the first runner session: %v", err)
	}

	queue.err = errors.New("fixture queue unavailable")
	failed := h.request(http.MethodPost, messagePath(second.Id), map[string]any{
		"id": uuid.New(), "content": "Uncommitted QA input",
	}, owner.AccessToken, nil, true)
	if failed.status != http.StatusServiceUnavailable || strings.Contains(string(failed.body), queue.err.Error()) {
		t.Fatalf("unexpected queue error response: %d %s", failed.status, failed.body)
	}
	h.request(http.MethodGet, messagePath(second.Id), nil, owner.AccessToken, nil, false).decode(t, &empty)
	if len(empty.Messages) != 0 || len(empty.Turns) != 0 {
		t.Fatalf("failed enqueue persisted QA input: %+v", empty)
	}
	queue.err = nil
	postAndRun(second.Id, "QA edge cases")
	for _, tc := range []struct {
		chat                 apigen.BotChat
		message, instruction string
	}{{first, "Customer-facing exports", "Write release notes"}, {second, "QA edge cases", "Write a QA checklist"}} {
		got := contexts[tc.chat.Id]
		if got.ChatInstructions == nil || *got.ChatInstructions != tc.instruction || len(got.Messages) != 1 || got.Messages[0].Content != tc.message {
			t.Fatalf("turn picked the wrong context for %s: %+v", tc.chat.Id, got)
		}
	}

	response := h.request(http.MethodPatch, path+"/"+first.Id.String(), map[string]string{"instructions": ""}, owner.AccessToken, nil, true)
	if response.status != http.StatusOK {
		t.Fatalf("update=%d %s", response.status, response.body)
	}
	postAndRun(first.Id, "Follow-up")
	got := contexts[first.Id]
	if got.ChatInstructions == nil || *got.ChatInstructions != "" || len(got.Messages) != 3 || got.Messages[2].Content != "Customer-facing exports" {
		t.Fatalf("cleared instructions or earlier history did not reach next turn: %+v", got)
	}
}
