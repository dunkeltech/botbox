// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/approvals"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/orchestrator"
	"github.com/dunkeltech/botbox/backend/internal/secretrequests"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type turnOutcome struct {
	status string
	code   string
}

func outcomeForTurn(err error, waitingSecret bool) turnOutcome {
	switch {
	case waitingSecret || errors.Is(err, ErrTurnWaitingSecret):
		return turnOutcome{status: "waiting_secret"}
	case errors.Is(err, llmproxy.ErrBudgetExceeded):
		return turnOutcome{status: "budget_exceeded", code: "budget_exceeded"}
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return turnOutcome{status: "interrupted", code: "engine.interrupted"}
	case err != nil:
		return turnOutcome{status: "failed", code: TurnFailureCode(err)}
	default:
		return turnOutcome{status: "completed"}
	}
}

func (w *Worker) finalizeTurn(ctx context.Context, q *db.Queries, events *turnEvents, outcome turnOutcome, inputReply bool) error {
	finalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	turn := events.turn
	kind, err := q.GetConversationType(finalCtx, db.GetConversationTypeParams{WorkspaceID: turn.WorkspaceID, ID: turn.ConversationID})
	if err != nil {
		return err
	}
	var reply db.Message
	if events.text.Len() > 0 {
		content := visibleReply(kind, events.text.String())
		reply, err = q.CreateChatMessage(finalCtx, db.CreateChatMessageParams{
			ID: pgID(uuid.New()), WorkspaceID: turn.WorkspaceID, ConversationID: turn.ConversationID,
			ThreadRootID: nullablePGID(events.session.ThreadRootID), SenderType: "bot", SenderBotID: turn.BotID, Kind: "text", Content: content, Metadata: []byte("{}"),
		})
		if err != nil {
			return fmt.Errorf("persist bot reply: %w", err)
		}
	}
	if outcome.status == "waiting_secret" {
		if w.Metrics != nil {
			w.Metrics.TurnsTotal.WithLabelValues(uuidID(turn.WorkspaceID).String(), uuidID(turn.BotID).String(), outcome.status).Inc()
		}
		return events.publish(finalCtx, *events.session, Event{Kind: EventKindStatus, Status: "idle"})
	}

	// Terminal completion revokes short-lived grants before another turn can start.
	if _, err := q.RevokeSecretLeasesForTurn(finalCtx, db.RevokeSecretLeasesForTurnParams{
		WorkspaceID: turn.WorkspaceID,
		TurnID:      turn.ID,
		RevokedAt:   pgtype.Timestamptz{Time: w.now(), Valid: true},
		Reason:      "turn_" + outcome.status,
	}); err != nil {
		return err
	}
	if err := secretrequests.CancelForTurnWithBroker(finalCtx, w.Pool, w.AuthBroker, uuidID(turn.WorkspaceID), uuidID(turn.ID)); err != nil {
		return err
	}
	if kind == "group" && events.session.ThreadRootID == uuid.Nil && events.text.Len() > 0 && outcome.status == "completed" {
		if err := w.routeGroupReply(finalCtx, turn, reply, events.text.String(), inputReply); err != nil {
			return err
		}
	} else if kind == "dm" && events.text.Len() > 0 && outcome.status == "completed" {
		if err := w.routeDMReply(finalCtx, turn, reply.Content); err != nil {
			return err
		}
	} else if err := q.FinishRunningBotTurn(finalCtx, db.FinishRunningBotTurnParams{
		WorkspaceID: turn.WorkspaceID, ID: turn.ID, Status: outcome.status, ErrorCode: outcome.code,
	}); err != nil {
		return err
	}
	if w.Metrics != nil {
		w.Metrics.TurnsTotal.WithLabelValues(uuidID(turn.WorkspaceID).String(), uuidID(turn.BotID).String(), outcome.status).Inc()
	}
	_ = q.TouchEnvironmentActivity(finalCtx, db.TouchEnvironmentActivityParams{
		WorkspaceID: turn.WorkspaceID,
		BotID:       turn.BotID,
		AsOf:        pgtype.Timestamptz{Time: w.now(), Valid: true},
	})
	return events.publish(finalCtx, *events.session, Event{Kind: EventKindStatus, Status: "idle"})
}

// visibleReply prepares stored chat text without exposing group routing instructions.
func visibleReply(kind, content string) string {
	if kind == "group" {
		content, _, _, _ = orchestrator.ExtractControlDirectives(content)
	}
	return escapeChatNullBytes(content)
}

func (w *Worker) routeDMReply(ctx context.Context, turn db.BotTurn, content string) error {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	stop, err := q.LockRunningBotTurnForFinalization(ctx, db.LockRunningBotTurnForFinalizationParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	if !stop {
		ids, err = approvals.NoteReply(ctx, q, turn, content)
		if err != nil {
			return err
		}
	}
	if err = q.FinishRunningBotTurn(ctx, db.FinishRunningBotTurnParams{
		WorkspaceID: turn.WorkspaceID, ID: turn.ID, Status: "completed",
	}); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	w.Signal.Send(ctx, uuidID(turn.WorkspaceID), uuidID(turn.ConversationID), ids)
	return nil
}

func nullablePGID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: id != uuid.Nil}
}
