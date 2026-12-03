// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"errors"
	"net/http"
	"testing"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestResetBotSessionInConversation(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-reset")
	nova := createPiBot(t, h, base, member.AccessToken, "Nova", "nova-reset")
	otherBot := createPiBot(t, h, base, owner.AccessToken, "Other", "other-reset")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Shared", lead: atlas.Id, turnLimit: 20,
		members: []any{groupBot(atlas.Id, "lead"), groupBot(nova.Id, "peer"), groupUser(admin.User.Id, ""), groupUser(member.User.Id, ""), groupUser(viewer.User.Id, "")},
	})
	otherGroup := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Private group", lead: atlas.Id, turnLimit: 20, members: []any{groupBot(atlas.Id, "lead")},
	})
	var otherWS apigen.WorkspaceSummary
	h.request(http.MethodPost, "/api/workspaces", map[string]string{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true).decode(t, &otherWS)
	var dm apigen.ChatConversation
	h.request(http.MethodPost, base+"/bots/"+atlas.Id.String()+"/dm", nil, owner.AccessToken, nil, true).decode(t, &dm)

	session := func(chat, bot uuid.UUID) db.GetBotSessionParams {
		return db.GetBotSessionParams{WorkspaceID: pgUUID(ws), ConversationID: pgUUID(chat), BotID: pgUUID(bot)}
	}
	for _, scope := range []db.GetBotSessionParams{session(group.Id, atlas.Id), session(group.Id, nova.Id), session(dm.Id, atlas.Id)} {
		if err := h.queries.UpsertBotSession(t.Context(), db.UpsertBotSessionParams{
			WorkspaceID: scope.WorkspaceID, ConversationID: scope.ConversationID, BotID: scope.BotID,
			Runner: "pi", ExternalSessionID: "saved-cli-session-fixture",
		}); err != nil {
			t.Fatal(err)
		}
	}

	sessionPath := func(chatID, botID string) string { return "/conversations/" + chatID + "/bots/" + botID + "/session" }
	target := sessionPath(group.Id.String(), atlas.Id.String())
	dmTarget := sessionPath(dm.Id.String(), atlas.Id.String())
	for _, tc := range []struct {
		name, path, token string
		status            int
	}{
		{"unauthenticated", base + target, "", http.StatusUnauthorized},
		{"viewer", base + target, viewer.AccessToken, http.StatusForbidden},
		{"member does not own bot", base + target, member.AccessToken, http.StatusForbidden},
		{"admin outside group", base + sessionPath(otherGroup.Id.String(), atlas.Id.String()), admin.AccessToken, http.StatusNotFound},
		{"admin outside DM", base + dmTarget, admin.AccessToken, http.StatusNotFound},
		{"different workspace", "/api/workspaces/" + otherWS.Id.String() + target, owner.AccessToken, http.StatusNotFound},
		{"bot outside group", base + sessionPath(group.Id.String(), otherBot.Id.String()), owner.AccessToken, http.StatusNotFound},
		{"wrong DM bot", base + sessionPath(dm.Id.String(), nova.Id.String()), owner.AccessToken, http.StatusNotFound},
		{"invalid chat", base + sessionPath("invalid", atlas.Id.String()), owner.AccessToken, http.StatusBadRequest},
		{"invalid bot", base + sessionPath(group.Id.String(), "invalid"), owner.AccessToken, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := h.request(http.MethodDelete, tc.path, nil, tc.token, nil, true)
			if resp.status != tc.status {
				t.Errorf("reset=%d, want %d", resp.status, tc.status)
			}
		})
	}

	postGroup(t, h, base, owner.AccessToken, group.Id, "@Atlas check the docs")
	if len(queue.jobs) != 1 {
		t.Fatalf("expected one queued turn, got %d", len(queue.jobs))
	}
	setTurnStatus := func(status string) {
		t.Helper()
		if err := h.queries.UpdateBotTurn(t.Context(), db.UpdateBotTurnParams{
			WorkspaceID: pgUUID(ws), ID: pgUUID(queue.jobs[0].TurnID), Status: status,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, status := range []string{"running", "waiting_secret"} {
		setTurnStatus(status)
		resp := h.request(http.MethodDelete, base+target, nil, admin.AccessToken, nil, true)
		if resp.status != http.StatusConflict || resp.errorCode(t) != "chat.session_busy" {
			t.Errorf("reset during %s = %d, want session busy", status, resp.status)
		}
		if _, err := h.queries.GetBotSession(t.Context(), session(group.Id, atlas.Id)); err != nil {
			t.Fatalf("active turn lost its session: %v", err)
		}
	}

	setTurnStatus("queued")
	for range 2 {
		if resp := h.request(http.MethodDelete, base+target, nil, admin.AccessToken, nil, true); resp.status != http.StatusNoContent {
			t.Fatalf("reset=%d, want 204", resp.status)
		}
	}
	if _, err := h.queries.GetBotSession(t.Context(), session(group.Id, atlas.Id)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("reset kept the old CLI session: %v", err)
	}
	for _, scope := range []db.GetBotSessionParams{session(group.Id, nova.Id), session(dm.Id, atlas.Id)} {
		if _, err := h.queries.GetBotSession(t.Context(), scope); err != nil {
			t.Fatalf("another session was affected: %v", err)
		}
	}
	history := groupHistory(t, h, base, owner.AccessToken, group.Id)
	if len(history.Messages) != 1 || history.Messages[0].Content != "@Atlas check the docs" ||
		len(history.Turns) != 1 || history.Turns[0].Status != apigen.ChatTurnStatusQueued {
		t.Fatal("reset changed the group transcript or queued turn")
	}
	if resp := h.request(http.MethodDelete, base+sessionPath(group.Id.String(), nova.Id.String()), nil, member.AccessToken, nil, true); resp.status != http.StatusNoContent {
		t.Errorf("member-owned bot reset=%d, want 204", resp.status)
	}
	if resp := h.request(http.MethodDelete, base+dmTarget, nil, owner.AccessToken, nil, true); resp.status != http.StatusNoContent {
		t.Errorf("DM session reset=%d, want 204", resp.status)
	}
}
