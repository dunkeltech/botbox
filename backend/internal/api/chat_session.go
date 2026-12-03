// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"errors"
	"net/http"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s *server) handleResetBotSession(w http.ResponseWriter, r *http.Request) {
	ws, claims, role, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	conversationID, conversationErr := uuid.Parse(chi.URLParam(r, "conversationID"))
	botID, botErr := uuid.Parse(chi.URLParam(r, "botID"))
	if conversationErr != nil || conversationID == uuid.Nil || botErr != nil || botID == uuid.Nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "valid conversation and bot identifiers are required")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.chatFailure(w)
		return
	}
	defer rollbackTx(ctx, tx)
	q := s.queries.WithTx(tx)
	conv, bot := toPGUUID(conversationID), toPGUUID(botID)
	target, err := q.GetBotSessionResetTarget(ctx, db.GetBotSessionResetTargetParams{
		WorkspaceID: ws.ID, ConversationID: conv, BotID: bot, ActorID: toPGUUID(claims.Subject),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "chat.not_found", "bot not found in conversation")
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	if !s.requireManageBot(w, role, claims.Subject, target, "reset bot sessions") {
		return
	}
	if target.LlmMode != "cli" {
		writeError(w, s.logger, http.StatusConflict, "chat.session_not_supported", "only CLI bots have a resumable session")
		return
	}
	wsID := fromPGUUID(ws.ID)
	// Match the worker's conversation-before-queue lock order. A turn must
	// either claim the saved session before the reset or start after it.
	if err = q.LockBotQueue(ctx, wsID.String()+"/"+botID.String()); err != nil {
		s.chatFailure(w)
		return
	}
	busy, err := q.IsBotSessionBusy(ctx, db.IsBotSessionBusyParams{WorkspaceID: ws.ID, BotID: bot, ConversationID: conv})
	if err != nil {
		s.chatFailure(w)
		return
	}
	if busy {
		writeError(w, s.logger, http.StatusConflict, "chat.session_busy", "finish or stop the active turn before resetting its session")
		return
	}
	deleted, err := q.DeleteBotSessionInConversation(ctx, db.DeleteBotSessionInConversationParams{WorkspaceID: ws.ID, BotID: bot, ConversationID: conv})
	if err != nil {
		s.chatFailure(w)
		return
	}
	if deleted != 0 {
		err = recordAudit(ctx, q, &wsID, &claims.Subject, "bot.session_reset", "bot", &botID, map[string]any{
			"conversation_id": conversationID,
		})
		if err != nil {
			s.chatFailure(w)
			return
		}
	}
	if err = tx.Commit(ctx); err != nil {
		s.chatFailure(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
