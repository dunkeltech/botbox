// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"errors"
	"net/http"
	"time"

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

// threadSummary is what the transcript shows under a message that has replies.
type threadSummary struct {
	count       int64
	lastReplyAt *time.Time
	senders     []apigen.ThreadReplySender
	activity    *apigen.ThreadActivity
}

// apply copies the summary onto a thread root. Messages without replies stay
// unchanged so the main transcript payload does not grow for them.
func (t threadSummary) apply(message *apigen.ChatMessage) {
	if t.count > 0 {
		count := t.count
		message.ReplyCount = &count
		message.LastReplyAt = t.lastReplyAt
	}
	if len(t.senders) > 0 {
		senders := t.senders
		message.ReplySenders = &senders
	}
	message.ThreadActivity = t.activity
}

func (s *server) threadSummaries(ctx context.Context, workspaceID, conversationID pgtype.UUID, messages []db.Message) (map[pgtype.UUID]threadSummary, error) {
	roots := make([]pgtype.UUID, 0, len(messages))
	for _, message := range messages {
		if message.Kind == "text" && message.SenderType != "system" {
			roots = append(roots, message.ID)
		}
	}
	if len(roots) == 0 {
		return nil, nil
	}
	counts, err := s.queries.ListThreadSummaries(ctx, db.ListThreadSummariesParams{WorkspaceID: workspaceID, ConversationID: conversationID, RootIds: roots})
	if err != nil {
		return nil, err
	}
	senders, err := s.queries.ListThreadRecentSenders(ctx, db.ListThreadRecentSendersParams{WorkspaceID: workspaceID, ConversationID: conversationID, RootIds: roots})
	if err != nil {
		return nil, err
	}
	turns, err := s.queries.ListActiveThreadTurns(ctx, db.ListActiveThreadTurnsParams{WorkspaceID: workspaceID, ConversationID: conversationID, RootIds: roots})
	if err != nil {
		return nil, err
	}
	out := make(map[pgtype.UUID]threadSummary, len(counts))
	for _, row := range counts {
		summary := out[row.ThreadRootID]
		summary.count = row.ReplyCount
		if row.LastReplyAt.Valid {
			at := row.LastReplyAt.Time
			summary.lastReplyAt = &at
		}
		out[row.ThreadRootID] = summary
	}
	for _, row := range senders {
		summary := out[row.ThreadRootID]
		sender := apigen.ThreadReplySender{SenderType: apigen.ThreadReplySenderSenderType(row.SenderType)}
		if row.SenderUserID.Valid {
			id := fromPGUUID(row.SenderUserID)
			sender.SenderUserId = &id
		}
		if row.SenderBotID.Valid {
			id := fromPGUUID(row.SenderBotID)
			sender.SenderBotId = &id
		}
		summary.senders = append(summary.senders, sender)
		out[row.ThreadRootID] = summary
	}
	for _, row := range turns {
		summary := out[row.ThreadRootID]
		summary.activity = &apigen.ThreadActivity{BotId: fromPGUUID(row.BotID), Status: apigen.ThreadActivityStatus(row.Status)}
		out[row.ThreadRootID] = summary
	}
	return out, nil
}

func (s *server) sendThreadReply(w http.ResponseWriter, r *http.Request, workspaceID, conversationID, senderID, directBotID pgtype.UUID, req apigen.SendChatMessageRequest, attachmentIDs []uuid.UUID) {
	if *req.ThreadRootId == uuid.Nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid thread identifier")
		return
	}
	ctx := r.Context()
	messageID, rootID := toPGUUID(req.Id), toPGUUID(*req.ThreadRootId)
	if s.replayThreadReply(w, r, workspaceID, conversationID, senderID, messageID, rootID, req.Content, attachmentIDs) {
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
		if !s.replayThreadReply(w, r, workspaceID, conversationID, senderID, messageID, rootID, req.Content, attachmentIDs) {
			writeError(w, s.logger, http.StatusConflict, "chat.id_conflict", "message id already used")
		}
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	atts, err := bindUserMessageAttachments(ctx, q, workspaceID, conversationID, senderID, msg.ID, attachmentIDs)
	if errors.Is(err, errInvalidMessageAttachment) {
		writeError(w, s.logger, http.StatusBadRequest, "attachment.invalid", err.Error())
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
	out := chatMessage(msg)
	if len(atts) > 0 {
		out.Attachments = &atts
	}
	writeJSON(w, s.logger, http.StatusAccepted, out)
}

func (s *server) replayThreadReply(w http.ResponseWriter, r *http.Request, workspaceID, conversationID, senderID, messageID, rootID pgtype.UUID, content string, attachmentIDs []uuid.UUID) bool {
	previous, found, ok := s.existingChatMessage(w, r, workspaceID, messageID)
	if !ok {
		return true
	}
	if !found {
		return false
	}
	if previous.ConversationID != conversationID || previous.SenderUserID != senderID || previous.ThreadRootID != rootID || previous.Content != content {
		writeError(w, s.logger, http.StatusConflict, "chat.id_conflict", "message id already used")
		return true
	}
	atts, matched, attErr := attachmentsMatchIDs(r.Context(), s.queries, workspaceID, conversationID, previous.ID, attachmentIDs)
	if attErr != nil {
		s.chatFailure(w)
		return true
	}
	if !matched {
		writeError(w, s.logger, http.StatusConflict, "chat.id_conflict", "message id already used")
		return true
	}
	out := chatMessage(previous)
	if len(atts) > 0 {
		out.Attachments = &atts
	}
	writeJSON(w, s.logger, http.StatusAccepted, out)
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
