// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/gitdiff"
	"github.com/dunkeltech/botbox/backend/internal/guardrails"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/secretrequests"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// TurnQueue durably schedules a bot after its input has been stored in a transaction.
// Workers must retry notifications that arrive before the transaction commits.
type TurnQueue interface {
	Enqueue(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error
}

func (s *server) chatFailure(w http.ResponseWriter) {
	writeError(w, s.logger, http.StatusServiceUnavailable, "chat.unavailable", "chat service unavailable")
}

func (s *server) handleListDMs(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	rows, err := s.queries.ListDirectMessages(r.Context(), db.ListDirectMessagesParams{WorkspaceID: ws.ID, UserID: toPGUUID(claims.Subject)})
	if err != nil {
		s.chatFailure(w)
		return
	}
	out := make([]apigen.ChatConversation, 0, len(rows))
	for _, c := range rows {
		out = append(out, apigen.ChatConversation{Id: fromPGUUID(c.ID), BotId: fromPGUUID(c.BotID)})
	}
	writeJSON(w, s.logger, 200, out)
}

func (s *server) privateConversation(w http.ResponseWriter, r *http.Request, send bool) (db.Conversation, bool) {
	action := workspaces.ActionViewWorkspace
	if send {
		action = workspaces.ActionCreateBot
	}
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, action)
	if !ok {
		return db.Conversation{}, false
	}
	id, err := uuid.Parse(chi.URLParam(r, "conversationID"))
	if err != nil {
		writeError(w, s.logger, 400, "validation_error", "invalid conversation identifier")
		return db.Conversation{}, false
	}
	c, err := s.queries.GetPrivateConversation(r.Context(), db.GetPrivateConversationParams{WorkspaceID: ws.ID, ID: toPGUUID(id), UserID: toPGUUID(claims.Subject)})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, 404, "chat.not_found", "conversation not found")
		return c, false
	}
	if err != nil {
		s.chatFailure(w)
		return c, false
	}
	return c, true
}

func chatMessage(m db.Message) apigen.ChatMessage {
	// A group has several humans and bots. System rows have neither id.
	out := apigen.ChatMessage{Id: fromPGUUID(m.ID), Position: m.Position, SenderType: apigen.ChatMessageSenderType(m.SenderType), Kind: apigen.ChatMessageKind(m.Kind), Content: m.Content, CreatedAt: m.CreatedAt.Time}
	if m.ThreadRootID.Valid {
		id := fromPGUUID(m.ThreadRootID)
		out.ThreadRootId = &id
	}
	if m.SenderUserID.Valid {
		id := fromPGUUID(m.SenderUserID)
		out.SenderUserId = &id
	}
	if m.SenderBotID.Valid {
		id := fromPGUUID(m.SenderBotID)
		out.SenderBotId = &id
	}
	if m.Kind == "secret_request" && len(m.Metadata) > 0 {
		var card secretrequests.CardPayload
		if json.Unmarshal(m.Metadata, &card) == nil && card.SecretRequestID != "" {
			summary := presentSecretCard(card)
			out.SecretRequest = &summary
		}
	}
	if m.Kind == "tool" && len(m.Metadata) > 0 {
		out.Tool = parseToolCallMeta(m.Metadata)
	}
	if (m.Kind == "build_card" || m.SenderType == "system") && len(m.Metadata) > 0 {
		out.BuildCard, out.BuildRunId = parseBuildMeta(m.Kind, m.Metadata)
	}
	if m.Kind == "memory" && len(m.Metadata) > 0 {
		var card memory.ChatMemoryMetadata
		if json.Unmarshal(m.Metadata, &card) == nil && card.MemoryID != uuid.Nil && apigen.BotMemoryMode(card.Mode).Valid() {
			tags := card.Tags
			if tags == nil {
				tags = []string{}
			}
			out.Memory = &apigen.ChatMessageMemory{
				MemoryId:      card.MemoryID,
				Title:         card.Title,
				Content:       card.Content,
				Mode:          apigen.BotMemoryMode(card.Mode),
				Tags:          tags,
				TokenEstimate: int(card.TokenEstimate),
				SourceLabel:   card.SourceLabel,
				Deleted:       card.Deleted,
			}
		}
	}
	if m.Kind == "guardrail" && len(m.Metadata) > 0 {
		var card guardrails.ChatGuardrailMetadata
		if json.Unmarshal(m.Metadata, &card) == nil && card.EventID != uuid.Nil {
			out.Guardrail = toAPIChatGuardrail(card)
		}
	}
	if m.Kind == "git_changes" && len(m.Metadata) > 0 {
		var card gitdiff.ChatGitChangesMetadata
		if json.Unmarshal(m.Metadata, &card) == nil && card.SnapshotID != uuid.Nil {
			out.GitChanges = toAPIChatGitChanges(card)
		}
	}
	if m.Kind == "progress" || m.Kind == "team_status" {
		var update struct {
			Blocker bool                  `json:"blocker"`
			Status  *apigen.TeamBotStatus `json:"status"`
		}
		if json.Unmarshal(m.Metadata, &update) == nil {
			if m.Kind == "progress" && update.Blocker {
				out.ProgressBlocker = &update.Blocker
			}
			if m.Kind == "team_status" && update.Status != nil && update.Status.BotId != uuid.Nil && update.Status.State.Valid() {
				out.TeamStatus = update.Status
			}
		}
	}
	return out
}

// parseToolCallMeta extracts only pairing and status fields from persisted
// engine metadata so raw tool arguments and sandbox paths never reach API clients.
func parseToolCallMeta(raw []byte) *apigen.ToolCallMeta {
	var meta struct {
		Kind      string                            `json:"Kind"`
		TurnID    string                            `json:"TurnID"`
		ToolID    string                            `json:"ToolID"`
		IsError   bool                              `json:"IsError"`
		ErrorCode string                            `json:"ErrorCode"`
		Guardrail *guardrails.ChatGuardrailMetadata `json:"Guardrail"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return nil
	}
	var phase apigen.ToolCallPhase
	switch meta.Kind {
	case "tool_call":
		phase = apigen.Call
	case "tool_result", "guardrail_event":
		phase = apigen.Result
	default:
		return nil
	}
	out := &apigen.ToolCallMeta{
		Phase:   phase,
		IsError: meta.IsError,
	}
	if meta.TurnID != "" {
		out.TurnId = &meta.TurnID
	}
	if meta.ToolID != "" {
		out.ToolCallId = &meta.ToolID
	}
	if meta.ErrorCode != "" {
		out.ErrorCode = &meta.ErrorCode
	}
	if meta.Kind == "guardrail_event" && meta.Guardrail != nil && meta.Guardrail.EventID != uuid.Nil {
		out.Guardrail = toAPIChatGuardrail(*meta.Guardrail)
	}
	return out
}

func toAPIChatGuardrail(card guardrails.ChatGuardrailMetadata) *apigen.ChatMessageGuardrail {
	slugs := card.RuleSlugs
	if slugs == nil {
		slugs = []string{}
	}
	labels := card.MatchLabels
	if labels == nil {
		labels = []string{}
	}
	out := &apigen.ChatMessageGuardrail{
		EventId:     card.EventID,
		Direction:   apigen.ChatMessageGuardrailDirection(card.Direction),
		Action:      apigen.GuardrailEventAction(card.Action),
		Provider:    card.Provider,
		StatusCode:  card.StatusCode,
		LatencyMs:   card.LatencyMs,
		RuleSlugs:   slugs,
		MatchLabels: labels,
		MatchCount:  card.MatchCount,
		Summary:     card.Summary,
	}
	if card.TurnID != "" {
		out.TurnId = &card.TurnID
	}
	if card.Model != "" {
		out.Model = &card.Model
	}
	if card.RoutePath != "" {
		out.RoutePath = &card.RoutePath
	}
	if len(card.Findings) > 0 {
		findings := make([]apigen.GuardrailFinding, 0, len(card.Findings))
		for _, finding := range card.Findings {
			converted := apigen.GuardrailFinding{
				RuleSlug: finding.RuleSlug,
				Action:   apigen.GuardrailAction(finding.Action),
			}
			if finding.Label != "" {
				converted.Label = &finding.Label
			}
			if finding.Path != "" {
				converted.Path = &finding.Path
			}
			if finding.Source != "" {
				source := apigen.GuardrailFindingSource(finding.Source)
				converted.Source = &source
			}
			findings = append(findings, converted)
		}
		out.Findings = &findings
	}
	if card.FindingsTruncated {
		out.FindingsTruncated = &card.FindingsTruncated
	}
	return out
}

func (s *server) handleChatHistory(w http.ResponseWriter, r *http.Request) {
	c, ok := s.privateConversation(w, r, false)
	if !ok {
		return
	}
	s.writeConversationHistory(w, r, c.WorkspaceID, c.ID, c.BotID, false)
}

const historyPageLimit = 50

func (s *server) writeConversationHistory(w http.ResponseWriter, r *http.Request, workspaceID, conversationID, directBotID pgtype.UUID, group bool) {
	before := int64(math.MaxInt64)
	if raw := r.URL.Query().Get("before"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 {
			writeError(w, s.logger, 400, "validation_error", "invalid history cursor")
			return
		}
		before = n
	}
	var root db.Message
	var follower pgtype.UUID
	if r.URL.Query().Has("thread") {
		id, err := uuid.Parse(r.URL.Query().Get("thread"))
		if err != nil || id == uuid.Nil {
			writeError(w, s.logger, 400, "validation_error", "invalid thread identifier")
			return
		}
		var ok bool
		root, follower, ok = s.loadThread(w, r, s.queries, workspaceID, conversationID, directBotID, id)
		if !ok {
			return
		}
	}
	rows, err := s.queries.ListChatMessages(r.Context(), db.ListChatMessagesParams{WorkspaceID: workspaceID, ConversationID: conversationID, BeforePosition: before, PageLimit: historyPageLimit + 1, ThreadRootID: root.ID})
	if err != nil {
		s.chatFailure(w)
		return
	}
	hasMore := len(rows) > historyPageLimit
	if hasMore {
		rows = rows[:historyPageLimit]
	}
	turns, err := s.queries.ListConversationTurns(r.Context(), db.ListConversationTurnsParams{WorkspaceID: workspaceID, ConversationID: conversationID, ThreadRootID: root.ID})
	if err != nil {
		s.chatFailure(w)
		return
	}
	out := apigen.ChatHistory{Messages: make([]apigen.ChatMessage, 0, len(rows)), Turns: make([]apigen.ChatTurn, 0, len(turns)), HasMore: &hasMore}
	countRoots := rows
	if root.ID.Valid {
		countRoots = []db.Message{root}
	}
	msgIDs := make([]pgtype.UUID, 0, len(rows)+1)
	for _, row := range rows {
		msgIDs = append(msgIDs, row.ID)
	}
	if root.ID.Valid {
		msgIDs = append(msgIDs, root.ID)
	}
	attachmentsByMsg, err := loadMessageAttachments(r.Context(), s.queries, workspaceID, conversationID, msgIDs)
	if err != nil {
		s.chatFailure(w)
		return
	}
	summaries, err := s.threadSummaries(r.Context(), workspaceID, conversationID, countRoots)
	if err != nil {
		s.chatFailure(w)
		return
	}
	if root.ID.Valid {
		parent := chatMessage(root)
		if atts := attachmentsByMsg[root.ID]; len(atts) > 0 {
			parent.Attachments = &atts
		}
		summaries[root.ID].apply(&parent)
		count := summaries[root.ID].count
		parent.ReplyCount = &count
		out.ThreadRoot = &parent
		out.ThreadBotId = botIDPtr(follower)
	}
	var progress map[pgtype.UUID]*apigen.GroupInputRequest
	if group && !root.ID.Valid {
		progress, err = s.groupInputProgress(r.Context(), workspaceID, conversationID, rows)
		if err != nil {
			s.chatFailure(w)
			return
		}
	}
	shared, err := s.chatKnowledge(r.Context(), workspaceID, conversationID, rows)
	if err != nil {
		s.logger.Error("load knowledge for chat history", "err", err)
		s.chatFailure(w)
		return
	}
	for i := len(rows) - 1; i >= 0; i-- {
		message := chatMessage(rows[i])
		shared.apply(rows[i], &message)
		if atts := attachmentsByMsg[rows[i].ID]; len(atts) > 0 {
			message.Attachments = &atts
		}
		message.InputRequest = progress[rows[i].ID]
		summaries[rows[i].ID].apply(&message)
		out.Messages = append(out.Messages, message)
	}
	for _, t := range turns {
		turn := apigen.ChatTurn{Id: fromPGUUID(t.ID), BotId: botIDPtr(t.BotID), Status: apigen.ChatTurnStatus(t.Status), QueueAhead: t.QueueAhead, ErrorCode: t.ErrorCode}
		if t.Status == "running" && t.StopRequested {
			turn.StopRequested = &t.StopRequested
		}
		out.Turns = append(out.Turns, turn)
	}
	writeJSON(w, s.logger, 200, out)
}

func (s *server) handleStopChatTurn(w http.ResponseWriter, r *http.Request) {
	c, ok := s.privateConversation(w, r, true)
	if !ok {
		return
	}
	s.stopConversationTurn(w, r, c.WorkspaceID, c.ID)
}

func (s *server) stopConversationTurn(w http.ResponseWriter, r *http.Request, workspaceID, conversationID pgtype.UUID) {
	turnID, err := uuid.Parse(chi.URLParam(r, "turnID"))
	if err != nil || turnID == uuid.Nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid turn identifier")
		return
	}
	ctx := r.Context()
	turn, err := s.queries.GetBotTurn(ctx, db.GetBotTurnParams{WorkspaceID: workspaceID, ID: toPGUUID(turnID)})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && turn.ConversationID != conversationID) {
		writeError(w, s.logger, http.StatusNotFound, "chat.not_found", "turn not found")
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	if turn.Status == "running" {
		if err = s.queries.RequestBotTurnStop(ctx, db.RequestBotTurnStopParams{WorkspaceID: workspaceID, ConversationID: conversationID, ID: turn.ID}); err != nil {
			s.chatFailure(w)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleForceStopChatTurn(w http.ResponseWriter, r *http.Request) {
	c, ok := s.privateConversation(w, r, true)
	if !ok {
		return
	}
	s.forceStopConversationTurn(w, r, c.WorkspaceID, c.ID)
}

func (s *server) forceStopConversationTurn(w http.ResponseWriter, r *http.Request, workspaceID, conversationID pgtype.UUID) {
	turnID, err := uuid.Parse(chi.URLParam(r, "turnID"))
	if err != nil || turnID == uuid.Nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid turn identifier")
		return
	}
	ctx := r.Context()
	turn, err := s.queries.GetBotTurn(ctx, db.GetBotTurnParams{WorkspaceID: workspaceID, ID: toPGUUID(turnID)})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && turn.ConversationID != conversationID) {
		writeError(w, s.logger, http.StatusNotFound, "chat.not_found", "turn not found")
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	if turn.Status == "running" {
		claims, _ := claimsFromContext(ctx)
		if _, err = s.forceStopBotTurn(ctx, workspaceID, turn.BotID, &turn.ID, claims.Subject); err != nil {
			s.chatFailure(w)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// forceStopBotTurn transitions a running turn to interrupted when its worker is
// unreachable or deadlocked, then cleans up leases, secret requests, and UI state.
func (s *server) forceStopBotTurn(ctx context.Context, workspaceID, botID pgtype.UUID, targetTurnID *pgtype.UUID, actorID uuid.UUID) (bool, error) {
	if s.pool == nil {
		return false, errors.New("database pool unavailable")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackTx(ctx, tx)

	q := s.queries.WithTx(tx)
	wsUUID, botUUID := fromPGUUID(workspaceID), fromPGUUID(botID)
	if err = q.LockBotQueue(ctx, wsUUID.String()+"/"+botUUID.String()); err != nil {
		return false, err
	}
	var turnID pgtype.UUID
	if targetTurnID != nil {
		turnID = *targetTurnID
	} else {
		running, runErr := q.GetBotRunningTurn(ctx, db.GetBotRunningTurnParams{WorkspaceID: workspaceID, BotID: botID})
		if errors.Is(runErr, pgx.ErrNoRows) {
			return false, nil
		}
		if runErr != nil {
			return false, runErr
		}
		turnID = running.ID
	}

	now := s.now().UTC()
	stopped, err := q.ForceStopRunningBotTurn(ctx, db.ForceStopRunningBotTurnParams{
		WorkspaceID: workspaceID,
		ID:          turnID,
		AsOf:        toPGTimestamptz(now),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err = q.RevokeSecretLeasesForTurn(ctx, db.RevokeSecretLeasesForTurnParams{
		WorkspaceID: workspaceID,
		TurnID:      stopped.ID,
		RevokedAt:   toPGTimestamptz(now),
		Reason:      "turn_force_interrupted",
	}); err != nil {
		return false, err
	}
	if err = recordAudit(ctx, q, &wsUUID, &actorID, "bot.turn_force_stopped", "bot", &botUUID, map[string]any{
		"turn_id":         fromPGUUID(stopped.ID).String(),
		"conversation_id": fromPGUUID(stopped.ConversationID).String(),
	}); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}

	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if irq, ok := s.turnQueue.(interface {
		Interrupt(context.Context, uuid.UUID, uuid.UUID) error
	}); ok {
		if err = irq.Interrupt(cleanupCtx, wsUUID, botUUID); err != nil {
			s.logger.Warn("interrupt live worker after force-stop failed", "bot_id", botUUID.String(), "err", err)
		}
	}
	s.cleanupInterruptedTurn(cleanupCtx, stopped, "turn_force_interrupted")
	return true, nil
}

func (s *server) cleanupInterruptedTurn(ctx context.Context, turn db.BotTurn, leaseReason string) {
	wsUUID, botUUID, turnUUID := fromPGUUID(turn.WorkspaceID), fromPGUUID(turn.BotID), fromPGUUID(turn.ID)
	if _, err := s.queries.RevokeSecretLeasesForTurn(ctx, db.RevokeSecretLeasesForTurnParams{
		WorkspaceID: turn.WorkspaceID,
		TurnID:      turn.ID,
		RevokedAt:   toPGTimestamptz(s.now().UTC()),
		Reason:      leaseReason,
	}); err != nil {
		s.logger.Warn("revoke secret leases for interrupted turn failed", "turn_id", turnUUID.String(), "err", err)
	}
	if err := secretrequests.CancelForTurnWithBroker(ctx, s.pool, s.authBroker, wsUUID, turnUUID); err != nil {
		s.logger.Warn("cancel secret requests for interrupted turn failed", "turn_id", turnUUID.String(), "err", err)
	}
	if _, err := s.queries.DeleteUnattachedTurnChatAttachments(ctx, db.DeleteUnattachedTurnChatAttachmentsParams{
		WorkspaceID: turn.WorkspaceID,
		TurnID:      turn.ID,
	}); err != nil {
		s.logger.Warn("delete unattached turn attachments failed", "turn_id", turnUUID.String(), "err", err)
	}
	s.publishTurnIdle(ctx, turn)
	if s.turnQueue != nil {
		if nextID, err := s.queries.NextQueuedBotTurnID(ctx, db.NextQueuedBotTurnIDParams{WorkspaceID: turn.WorkspaceID, BotID: turn.BotID}); err == nil {
			if enqErr := s.turnQueue.Enqueue(ctx, wsUUID, botUUID, fromPGUUID(nextID)); enqErr != nil {
				s.logger.Warn("re-enqueue next queued turn failed", "bot_id", botUUID.String(), "turn_id", fromPGUUID(nextID).String(), "err", enqErr)
			}
		}
	}
}

func (s *server) publishTurnIdle(ctx context.Context, turn db.BotTurn) {
	pub, ok := s.chatEvents.(interface {
		PublishConversation(context.Context, uuid.UUID, uuid.UUID, []byte) error
	})
	if !ok {
		return
	}
	var threadRootID string
	if msg, err := s.queries.GetTurnMessage(ctx, db.GetTurnMessageParams{WorkspaceID: turn.WorkspaceID, ID: turn.MessageID}); err == nil && msg.ThreadRootID.Valid {
		threadRootID = fromPGUUID(msg.ThreadRootID).String()
	}
	payload, err := json.Marshal(engine.Event{
		Kind:         engine.EventKindStatus,
		Status:       "idle",
		BotID:        fromPGUUID(turn.BotID).String(),
		TurnID:       fromPGUUID(turn.ID).String(),
		ThreadRootID: threadRootID,
	})
	if err != nil {
		return
	}
	if err := pub.PublishConversation(ctx, fromPGUUID(turn.WorkspaceID), fromPGUUID(turn.ConversationID), payload); err != nil {
		s.logger.Warn("publish turn idle event failed", "turn_id", fromPGUUID(turn.ID).String(), "err", err)
	}
}

func (s *server) handleSendChat(w http.ResponseWriter, r *http.Request) {
	c, ok := s.privateConversation(w, r, true)
	if !ok {
		return
	}
	var req apigen.SendChatMessageRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}
	attachmentIDs, errMsg, valid := validateSendChatMessageRequest(req)
	if !valid {
		writeError(w, s.logger, 400, "validation_error", errMsg)
		return
	}
	if req.ThreadRootId != nil {
		s.sendThreadReply(w, r, c.WorkspaceID, c.ID, c.UserID, c.BotID, req, attachmentIDs)
		return
	}
	previous, err := s.queries.GetTurnMessage(r.Context(), db.GetTurnMessageParams{WorkspaceID: c.WorkspaceID, ID: toPGUUID(req.Id)})
	if err == nil {
		if previous.ConversationID != c.ID || previous.SenderUserID != c.UserID || previous.ThreadRootID.Valid || previous.Content != req.Content {
			writeError(w, s.logger, 409, "chat.id_conflict", "message id already used")
			return
		}
		atts, matched, attErr := attachmentsMatchIDs(r.Context(), s.queries, c.WorkspaceID, c.ID, previous.ID, attachmentIDs)
		if attErr != nil {
			s.chatFailure(w)
			return
		}
		if !matched {
			writeError(w, s.logger, 409, "chat.id_conflict", "message id already used")
			return
		}
		out := chatMessage(previous)
		if len(atts) > 0 {
			out.Attachments = &atts
		}
		writeJSON(w, s.logger, 202, out)
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) || s.turnQueue == nil {
		s.chatFailure(w)
		return
	}
	if !s.chatRL.Allow(fromPGUUID(c.WorkspaceID).String() + "/" + fromPGUUID(c.UserID).String()) {
		writeError(w, s.logger, http.StatusTooManyRequests, "chat.rate_limited", "message rate limit exceeded")
		return
	}
	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.chatFailure(w)
		return
	}
	defer func(ctx context.Context) { _ = tx.Rollback(ctx) }(r.Context())
	q := s.queries.WithTx(tx)
	if err = q.LockBotQueue(r.Context(), fromPGUUID(c.WorkspaceID).String()+"/"+fromPGUUID(c.BotID).String()); err != nil {
		s.chatFailure(w)
		return
	}
	pending, err := q.CountPendingBotTurns(r.Context(), db.CountPendingBotTurnsParams{WorkspaceID: c.WorkspaceID, BotID: c.BotID})
	if err != nil {
		s.chatFailure(w)
		return
	}
	if pending >= 100 {
		writeError(w, s.logger, http.StatusTooManyRequests, "chat.queue_full", "bot queue is full")
		return
	}

	msg, err := q.CreateChatMessage(r.Context(), db.CreateChatMessageParams{ID: toPGUUID(req.Id), WorkspaceID: c.WorkspaceID, ConversationID: c.ID, SenderType: "user", SenderUserID: c.UserID, Kind: "text", Content: req.Content, Metadata: []byte("{}")})
	if err != nil {
		s.chatFailure(w)
		return
	}
	atts, err := bindUserMessageAttachments(r.Context(), q, c.WorkspaceID, c.ID, c.UserID, msg.ID, attachmentIDs)
	if errors.Is(err, errInvalidMessageAttachment) {
		writeError(w, s.logger, http.StatusBadRequest, "attachment.invalid", err.Error())
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	turn, err := q.CreateBotTurn(r.Context(), db.CreateBotTurnParams{WorkspaceID: c.WorkspaceID, BotID: c.BotID, ConversationID: c.ID, MessageID: msg.ID})
	if err != nil {
		s.chatFailure(w)
		return
	}
	// Publish before commit: a failed publish rolls back input rather than losing work.
	if err = s.turnQueue.Enqueue(r.Context(), fromPGUUID(c.WorkspaceID), fromPGUUID(c.BotID), fromPGUUID(turn.ID)); err != nil {
		s.chatFailure(w)
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		s.chatFailure(w)
		return
	}
	out := chatMessage(msg)
	if len(atts) > 0 {
		out.Attachments = &atts
	}
	writeJSON(w, s.logger, 202, out)
}

func botIDPtr(id pgtype.UUID) *uuid.UUID {
	value := fromPGUUID(id)
	return &value
}
