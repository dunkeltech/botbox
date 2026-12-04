// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"errors"
	"net/http"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *server) loadThread(w http.ResponseWriter, r *http.Request, q *db.Queries, workspaceID, conversationID, directBotID pgtype.UUID, id uuid.UUID) (db.Message, pgtype.UUID, bool) {
	ctx := r.Context()
	root, err := q.GetThreadRoot(ctx, db.GetThreadRootParams{WorkspaceID: workspaceID, ConversationID: conversationID, ID: toPGUUID(id)})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "chat.not_found", "thread not found")
		return root, pgtype.UUID{}, false
	}
	if err != nil {
		s.chatFailure(w)
		return root, pgtype.UUID{}, false
	}
	bot := directBotID
	if !bot.Valid && root.SenderType == "bot" {
		bot = root.SenderBotID
	}
	if bot.Valid {
		member, err := q.ThreadBotIsMember(ctx, db.ThreadBotIsMemberParams{WorkspaceID: workspaceID, ID: conversationID, BotID: bot})
		if err != nil {
			s.chatFailure(w)
			return root, pgtype.UUID{}, false
		}
		if !member {
			bot = pgtype.UUID{}
		}
	}
	return root, bot, true
}

func (s *server) threadReplyCounts(ctx context.Context, workspaceID, conversationID pgtype.UUID, messages []db.Message) (map[pgtype.UUID]int64, error) {
	roots := make([]pgtype.UUID, 0, len(messages))
	for _, message := range messages {
		if message.Kind == "text" && message.SenderType != "system" {
			roots = append(roots, message.ID)
		}
	}
	if len(roots) == 0 {
		return nil, nil
	}
	rows, err := s.queries.ListThreadReplyCounts(ctx, db.ListThreadReplyCountsParams{WorkspaceID: workspaceID, ConversationID: conversationID, RootIds: roots})
	if err != nil {
		return nil, err
	}
	counts := make(map[pgtype.UUID]int64, len(rows))
	for _, row := range rows {
		counts[row.ThreadRootID] = row.ReplyCount
	}
	return counts, nil
}

func (s *server) sendThreadReply(w http.ResponseWriter, r *http.Request, workspaceID, conversationID, senderID, directBotID pgtype.UUID, req apigen.SendChatMessageRequest) {
	if *req.ThreadRootId == uuid.Nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid thread identifier")
		return
	}
	ctx := r.Context()
	messageID, rootID := toPGUUID(req.Id), toPGUUID(*req.ThreadRootId)
	if s.replayThreadReply(w, r, workspaceID, conversationID, senderID, messageID, rootID, req.Content) {
		return
	}
	if !s.chatRL.Allow(fromPGUUID(workspaceID).String() + "/" + fromPGUUID(senderID).String()) {
		writeError(w, s.logger, http.StatusTooManyRequests, "chat.rate_limited", "message rate limit exceeded")
		return
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.chatFailure(w)
		return
	}
	defer rollbackTx(ctx, tx)
	q := s.queries.WithTx(tx)
	_, bot, ok := s.loadThread(w, r, q, workspaceID, conversationID, directBotID, *req.ThreadRootId)
	if !ok {
		return
	}
	msg, err := q.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID: messageID, WorkspaceID: workspaceID, ConversationID: conversationID, ThreadRootID: rootID,
		SenderType: "user", SenderUserID: senderID, Kind: "text", Content: req.Content, Metadata: []byte("{}"),
	})
	if isUniqueViolation(err) {
		_ = tx.Rollback(ctx)
		if !s.replayThreadReply(w, r, workspaceID, conversationID, senderID, messageID, rootID, req.Content) {
			writeError(w, s.logger, http.StatusConflict, "chat.id_conflict", "message id already used")
		}
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	if bot.Valid && !s.enqueueThreadTurn(w, r, q, msg, bot) {
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.chatFailure(w)
		return
	}
	writeJSON(w, s.logger, http.StatusAccepted, chatMessage(msg))
}

func (s *server) replayThreadReply(w http.ResponseWriter, r *http.Request, workspaceID, conversationID, senderID, messageID, rootID pgtype.UUID, content string) bool {
	previous, found, ok := s.existingChatMessage(w, r, workspaceID, messageID)
	if !ok {
		return true
	}
	if !found {
		return false
	}
	if previous.ConversationID != conversationID || previous.SenderUserID != senderID || previous.ThreadRootID != rootID || previous.Content != content {
		writeError(w, s.logger, http.StatusConflict, "chat.id_conflict", "message id already used")
	} else {
		writeJSON(w, s.logger, http.StatusAccepted, chatMessage(previous))
	}
	return true
}

func (s *server) enqueueThreadTurn(w http.ResponseWriter, r *http.Request, q *db.Queries, msg db.Message, bot pgtype.UUID) bool {
	ctx := r.Context()
	ws, botID := fromPGUUID(msg.WorkspaceID), fromPGUUID(bot)
	if s.turnQueue == nil {
		s.chatFailure(w)
		return false
	}
	if err := q.LockBotQueue(ctx, ws.String()+"/"+botID.String()); err != nil {
		s.chatFailure(w)
		return false
	}
	pending, err := q.CountPendingBotTurns(ctx, db.CountPendingBotTurnsParams{WorkspaceID: msg.WorkspaceID, BotID: bot})
	if err != nil {
		s.chatFailure(w)
		return false
	}
	if pending >= 100 {
		writeError(w, s.logger, http.StatusTooManyRequests, "chat.queue_full", "bot queue is full")
		return false
	}
	turn, err := q.CreateBotTurn(ctx, db.CreateBotTurnParams{
		WorkspaceID: msg.WorkspaceID, BotID: bot, ConversationID: msg.ConversationID, MessageID: msg.ID,
	})
	if err != nil {
		s.chatFailure(w)
		return false
	}
	// A publish failure rolls back the reply and its turn together.
	if err := s.turnQueue.Enqueue(ctx, ws, botID, fromPGUUID(turn.ID)); err != nil {
		s.chatFailure(w)
		return false
	}
	return true
}
