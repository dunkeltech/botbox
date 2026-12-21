// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/approvals"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/gitdiff"
	"github.com/dunkeltech/botbox/backend/internal/notify"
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

func (w *Worker) finalizeTurn(ctx context.Context, q *db.Queries, events *turnEvents, outcome turnOutcome, inputReply bool, gitEnvID compute.EnvID, gitBaseline gitdiff.Baseline) error {
	finalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
	defer cancel()

	turn := events.turn
	kind, err := q.GetConversationType(finalCtx, db.GetConversationTypeParams{WorkspaceID: turn.WorkspaceID, ID: turn.ConversationID})
	if err != nil {
		return err
	}
	pendingAtts, err := q.ListPendingTurnChatAttachments(finalCtx, db.ListPendingTurnChatAttachmentsParams{
		WorkspaceID: turn.WorkspaceID,
		TurnID:      turn.ID,
	})
	if err != nil {
		return fmt.Errorf("list pending turn attachments: %w", err)
	}
	var reply db.Message
	if events.text.Len() > 0 || (len(pendingAtts) > 0 && outcome.status == "completed") {
		content := visibleReply(kind, events.text.String())
		reply, err = q.CreateChatMessage(finalCtx, db.CreateChatMessageParams{
			ID: pgID(uuid.New()), WorkspaceID: turn.WorkspaceID, ConversationID: turn.ConversationID,
			ThreadRootID: nullablePGID(events.session.ThreadRootID), SenderType: "bot", SenderBotID: turn.BotID, Kind: "text", Content: content, Metadata: replyMetadata(turn.ID),
		})
		if err != nil {
			return fmt.Errorf("persist bot reply: %w", err)
		}
		if len(pendingAtts) > 0 && outcome.status == "completed" {
			if _, err = q.AttachTurnChatAttachmentsToMessage(finalCtx, db.AttachTurnChatAttachmentsToMessageParams{
				WorkspaceID: turn.WorkspaceID,
				TurnID:      turn.ID,
				MessageID:   reply.ID,
			}); err != nil {
				return fmt.Errorf("attach bot reply images: %w", err)
			}
		}
	}
	if outcome.status == "waiting_secret" {
		if w.Metrics != nil {
			w.Metrics.TurnsTotal.WithLabelValues(uuidID(turn.WorkspaceID).String(), uuidID(turn.BotID).String(), outcome.status).Inc()
		}
		return events.publish(finalCtx, *events.session, Event{Kind: EventKindStatus, Status: "idle"})
	}
	if outcome.status != "completed" && len(pendingAtts) > 0 {
		_, _ = q.DeleteUnattachedTurnChatAttachments(finalCtx, db.DeleteUnattachedTurnChatAttachmentsParams{
			WorkspaceID: turn.WorkspaceID,
			TurnID:      turn.ID,
		})
	}

	if w.Compute != nil && gitEnvID != "" && gitBaseline.Captured && (outcome.status == "completed" || outcome.status == "interrupted" || outcome.status == "budget_exceeded") {
		w.recordTurnGitSnapshots(finalCtx, q, events, gitEnvID, gitBaseline)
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
	if kind == "group" && events.session.RunID != uuid.Nil && reply.ID.Valid && outcome.status == "completed" {
		if err := w.routeRunReply(finalCtx, turn, reply); err != nil {
			return err
		}
	} else if kind == "group" && events.session.ThreadRootID == uuid.Nil && reply.ID.Valid && outcome.status == "completed" {
		if err := w.routeGroupReply(finalCtx, turn, reply, events.text.String(), inputReply); err != nil {
			return err
		}
	} else if kind == "dm" && reply.ID.Valid && outcome.status == "completed" {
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

// routeRunReply finishes a build run step. The run engine decides what comes
// next, so mentions in the reply notify people but never queue another bot.
func (w *Worker) routeRunReply(ctx context.Context, turn db.BotTurn, reply db.Message) error {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	if _, err = q.GetGroupForUpdate(ctx, db.GetGroupForUpdateParams{WorkspaceID: turn.WorkspaceID, ID: turn.ConversationID}); err != nil {
		return err
	}
	if _, err = q.LockRunningBotTurnForFinalization(ctx, db.LockRunningBotTurnForFinalizationParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID}); errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	ids, err := notify.HumanMentions(ctx, q, turn.WorkspaceID, turn.ConversationID, reply.ID, reply.Content)
	if err != nil {
		return err
	}
	if err = q.FinishRunningBotTurn(ctx, db.FinishRunningBotTurnParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID, Status: "completed"}); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	w.Signal.Send(ctx, uuidID(turn.WorkspaceID), uuidID(turn.ConversationID), ids)
	return nil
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

func (w *Worker) recordTurnGitSnapshots(ctx context.Context, q *db.Queries, events *turnEvents, envID compute.EnvID, baseline gitdiff.Baseline) {
	snapCtx, cancel := context.WithTimeout(ctx, gitdiff.TurnSnapshotTimeout)
	defer cancel()

	turn := events.turn
	secretValues := gitdiff.LoadSecretValues(snapCtx, q, w.KeyRing, uuidID(turn.WorkspaceID), uuidID(turn.BotID))
	snapshots, err := gitdiff.CaptureTurnSnapshots(snapCtx, w.Compute, envID, baseline, secretValues)
	if err != nil {
		slog.Debug("git turn snapshot skipped", "bot_id", uuidID(turn.BotID).String(), "err", err)
		return
	}
	if events.session.RunID != uuid.Nil && len(snapshots) > 0 {
		// Scope build-run diff cards to the build line's repository so unrelated
		// projects inside the same bot sandbox never leak into this run's chat.
		runRow, runErr := q.GetBuildRun(snapCtx, db.GetBuildRunParams{WorkspaceID: turn.WorkspaceID, ID: pgID(events.session.RunID)})
		if runErr != nil {
			slog.Warn("git turn snapshot build run lookup failed", "run_id", events.session.RunID.String(), "err", runErr)
			return
		}
		lineRow, lineErr := q.GetBuildLine(snapCtx, db.GetBuildLineParams{WorkspaceID: turn.WorkspaceID, ID: runRow.LineID})
		if lineErr != nil {
			slog.Warn("git turn snapshot build line lookup failed", "run_id", events.session.RunID.String(), "err", lineErr)
			return
		}
		snapshots = filterSnapshotsForBuildLine(snapCtx, w.Compute, envID, snapshots, lineRow.BuildLine.GitOrigin, lineRow.BuildLine.ProjectPath)
	}
	for _, snap := range snapshots {
		filesBytes, err := json.Marshal(snap.Files)
		if err != nil {
			continue
		}
		untracked := snap.UntrackedFiles
		if untracked == nil {
			untracked = []string{}
		}
		untrackedBytes, err := json.Marshal(untracked)
		if err != nil {
			continue
		}
		if _, err := q.CreateBotTurnGitSnapshot(snapCtx, db.CreateBotTurnGitSnapshotParams{
			ID:             pgID(snap.ID),
			WorkspaceID:    turn.WorkspaceID,
			BotID:          turn.BotID,
			ConversationID: turn.ConversationID,
			TurnID:         turn.ID,
			RepoPath:       snap.RepoPath,
			RepoName:       snap.RepoName,
			Branch:         snap.Branch,
			HeadSha:        snap.HeadSHA,
			BaseSha:        snap.BaseSHA,
			FilesChanged:   int32(snap.FilesChanged), //nolint:gosec // bounded by MaxFilesPerSnapshot (100)
			Additions:      int32(snap.Additions),    //nolint:gosec // bounded by MaxTotalDiffBytes
			Deletions:      int32(snap.Deletions),    //nolint:gosec // bounded by MaxTotalDiffBytes
			FilesJson:      filesBytes,
			UntrackedFiles: untrackedBytes,
			DiffText:       snap.DiffText,
			Truncated:      snap.Truncated,
		}); err != nil {
			slog.Warn("persist git snapshot", "bot_id", uuidID(turn.BotID).String(), "err", err)
			continue
		}
		previewFiles := snap.Files
		if previewFiles == nil {
			previewFiles = []gitdiff.FileSummary{}
		}
		if len(previewFiles) > 5 {
			previewFiles = previewFiles[:5]
		}
		meta := gitdiff.ChatGitChangesMetadata{
			SnapshotID:   snap.ID,
			TurnID:       uuidID(turn.ID),
			BotID:        uuidID(turn.BotID),
			RepoPath:     snap.RepoPath,
			RepoName:     snap.RepoName,
			Branch:       snap.Branch,
			HeadSHA:      snap.HeadSHA,
			FilesChanged: snap.FilesChanged,
			Additions:    snap.Additions,
			Deletions:    snap.Deletions,
			Files:        previewFiles,
			Truncated:    snap.Truncated,
		}
		metaBytes, err := json.Marshal(meta)
		if err != nil {
			continue
		}
		summaryText := fmt.Sprintf("%s: %d files changed (+%d -%d)", snap.RepoName, snap.FilesChanged, snap.Additions, snap.Deletions)
		if err := events.persistMessage(snapCtx, "bot", "git_changes", summaryText, metaBytes); err != nil {
			slog.Warn("persist git_changes chat card", "bot_id", uuidID(turn.BotID).String(), "err", err)
			continue
		}
		_ = events.publish(snapCtx, *events.session, Event{Kind: EventKindCard, Text: summaryText, Metadata: metaBytes})
	}
}

func filterSnapshotsForBuildLine(ctx context.Context, exec gitdiff.ExecRunner, envID compute.EnvID, snapshots []gitdiff.TurnSnapshot, gitOrigin, projectPath string) []gitdiff.TurnSnapshot {
	filtered := make([]gitdiff.TurnSnapshot, 0, len(snapshots))
	for _, snap := range snapshots {
		if gitdiff.RepoMatchesRemote(ctx, exec, envID, snap.RepoPath, gitOrigin, projectPath) {
			filtered = append(filtered, snap)
		}
	}
	return filtered
}

// replyMetadata links a reply to its turn, so the chat can show which knowledge
// entries the bot has read for it (ADR-0068).
func replyMetadata(turnID pgtype.UUID) []byte {
	return fmt.Appendf(nil, `{"turnId":%q}`, uuidID(turnID))
}
