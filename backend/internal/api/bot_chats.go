// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type botChatScope struct {
	workspaceID, userID, botID pgtype.UUID
}

func (s *server) loadBotChatScope(w http.ResponseWriter, r *http.Request, action workspaces.Action) (botChatScope, bool) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, action)
	if !ok {
		return botChatScope{}, false
	}
	botID, err := uuid.Parse(chi.URLParam(r, "botID"))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid bot identifier")
		return botChatScope{}, false
	}
	scope := botChatScope{workspaceID: ws.ID, userID: toPGUUID(claims.Subject), botID: toPGUUID(botID)}
	_, err = s.queries.GetBotByWorkspaceAndID(r.Context(), db.GetBotByWorkspaceAndIDParams{WorkspaceID: scope.workspaceID, ID: scope.botID})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "bot.not_found", "bot not found")
		return botChatScope{}, false
	}
	if err != nil {
		s.chatFailure(w)
		return botChatScope{}, false
	}
	return scope, true
}

func (s *server) handleOpenDM(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.loadBotChatScope(w, r, workspaces.ActionCreateBot)
	if !ok {
		return
	}
	c, err := s.createDirectChat(r.Context(), scope, nil)
	if err != nil {
		s.chatFailure(w)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, apigen.ChatConversation{Id: fromPGUUID(c.ID), BotId: fromPGUUID(c.BotID)})
}

func (s *server) handleListBotChats(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.loadBotChatScope(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	rows, err := s.queries.ListBotChats(r.Context(), db.ListBotChatsParams{WorkspaceID: scope.workspaceID, UserID: scope.userID, BotID: scope.botID})
	if err != nil {
		s.chatFailure(w)
		return
	}
	out := make([]apigen.BotChat, 0, len(rows))
	for _, row := range rows {
		out = append(out, presentBotChat(row))
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

func (s *server) handleCreateBotChat(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.loadBotChatScope(w, r, workspaces.ActionCreateBot)
	if !ok {
		return
	}
	settings, ok := s.readBotChatSettings(w, r, false)
	if !ok {
		return
	}
	c, err := s.createDirectChat(r.Context(), scope, &settings)
	if err != nil {
		s.chatFailure(w)
		return
	}
	writeJSON(w, s.logger, http.StatusCreated, presentBotChat(c))
}

func (s *server) handleUpdateBotChat(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.loadBotChatScope(w, r, workspaces.ActionCreateBot)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "conversationID"))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid conversation identifier")
		return
	}
	settings, ok := s.readBotChatSettings(w, r, true)
	if !ok {
		return
	}
	c, err := s.queries.UpdateBotChat(r.Context(), db.UpdateBotChatParams{
		WorkspaceID: scope.workspaceID, UserID: scope.userID, BotID: scope.botID, ID: toPGUUID(id),
		ChatName: settings.name, Instructions: settings.instructions,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "chat.not_found", "conversation not found")
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, presentBotChat(c))
}

type botChatSettings struct {
	name, instructions pgtype.Text
}

func (s *server) readBotChatSettings(w http.ResponseWriter, r *http.Request, update bool) (botChatSettings, bool) {
	var body *struct {
		Name         json.RawMessage `json:"name"`
		Instructions json.RawMessage `json:"instructions"`
	}
	if !decodeJSON(w, r, s.logger, &body) {
		return botChatSettings{}, false
	}
	if body == nil || (update && body.Name == nil && body.Instructions == nil) {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "chat settings must be an object with at least one field when updating")
		return botChatSettings{}, false
	}
	name, nameOK := readChatSetting(body.Name, 100, 400)
	instructions, instructionsOK := readChatSetting(body.Instructions, 4000, 4096)
	if !nameOK || !instructionsOK {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid chat name or instructions")
		return botChatSettings{}, false
	}
	return botChatSettings{name: name, instructions: instructions}, true
}

func readChatSetting(raw json.RawMessage, maxChars, maxBytes int) (pgtype.Text, bool) {
	if raw == nil {
		return pgtype.Text{}, true
	}
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return pgtype.Text{}, false
	}
	trimmed := strings.TrimSpace(*value)
	if len(*value) > maxBytes || utf8.RuneCountInString(*value) > maxChars || strings.ContainsRune(*value, 0) {
		return pgtype.Text{}, false
	}
	return pgtype.Text{String: trimmed, Valid: true}, true
}

func (s *server) createDirectChat(ctx context.Context, scope botChatScope, settings *botChatSettings) (db.Conversation, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return db.Conversation{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.queries.WithTx(tx)
	var c db.Conversation
	if settings == nil {
		c, err = q.OpenDirectMessage(ctx, db.OpenDirectMessageParams{
			WorkspaceID: scope.workspaceID, UserID: scope.userID, BotID: scope.botID,
		})
	} else {
		c, err = q.CreateBotChat(ctx, db.CreateBotChatParams{
			WorkspaceID: scope.workspaceID, UserID: scope.userID, BotID: scope.botID,
			ChatName: settings.name.String, Instructions: settings.instructions.String,
		})
	}
	if err != nil {
		return c, err
	}
	for _, m := range []struct {
		kind string
		id   pgtype.UUID
	}{{"user", scope.userID}, {"bot", scope.botID}} {
		if err = q.AddDirectMessageMember(ctx, db.AddDirectMessageMemberParams{
			WorkspaceID: scope.workspaceID, ConversationID: c.ID, MemberType: m.kind, MemberID: m.id,
		}); err != nil {
			return c, err
		}
	}
	return c, tx.Commit(ctx)
}

func presentBotChat(c db.Conversation) apigen.BotChat {
	return apigen.BotChat{
		Id: fromPGUUID(c.ID), BotId: fromPGUUID(c.BotID), Name: c.Name.String,
		Instructions: c.ChatInstructions.String, IsDefault: c.IsDefaultDm, CreatedAt: c.CreatedAt.Time,
	}
}
