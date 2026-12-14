// SPDX-License-Identifier: AGPL-3.0-only

package groups

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/contextsummary"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/orchestrator"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Summarizer updates a bot's summary of older group messages (ADR-0062).
type Summarizer func(context.Context, contextsummary.Request) (string, error)

const (
	// summaryWindow is how many recent messages a full brief keeps verbatim
	// when a model summary covers the older ones.
	summaryWindow = 20
	// summaryInputBytes bounds the new messages of one summary request. The
	// sandbox agent accepts at most 64 KiB of prompt, which must also hold
	// the previous summary and, for some CLIs, the instructions.
	summaryInputBytes = 40 * 1024
	// summaryLineBytes keeps one long message from filling the input.
	summaryLineBytes = 8 * 1024
	// summaryTimeout bounds the extra wait before a fresh session's turn,
	// including the CLI start in the bot's computer.
	summaryTimeout = 2 * time.Minute
)

// modelSummary returns the bot's model summary of every transcript row
// before the summary window and updates it first when newer rows fell out of
// the window. It reports false when the brief must keep the copied summary
// and the longer window: no summary model, nothing old enough, or a failed
// update. A stale summary is never used, because rows between it and the
// window would be missing from the brief.
func modelSummary(ctx context.Context, q *db.Queries, req BriefRequest, roster []orchestrator.Member, transcript []db.ListGroupTranscriptRow) (string, bool) {
	bot := req.Bot
	if req.Summarize == nil || !bot.SummaryModel.Valid || !bots.SummarySupported(bot.LlmProvider) || len(transcript) <= summaryWindow {
		return "", false
	}
	older := transcript[:len(transcript)-summaryWindow]
	through := older[len(older)-1].Position
	logArgs := []any{"workspace_id", uuid.UUID(req.WorkspaceID.Bytes).String(), "bot_id", uuid.UUID(req.BotID.Bytes).String(), "conversation_id", uuid.UUID(req.ConversationID.Bytes).String()}
	key := db.GetBotConversationSummaryParams{WorkspaceID: req.WorkspaceID, BotID: req.BotID, ConversationID: req.ConversationID}
	stored, err := q.GetBotConversationSummary(ctx, key)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("group summary unavailable", append(logArgs, "reason", "read_failed")...)
		return "", false
	}
	var previous string
	var covered int64
	if err == nil {
		if stored.ThroughPosition >= through {
			return stored.Summary, true
		}
		previous, covered = stored.Summary, stored.ThroughPosition
	}
	pending := make([]db.ListGroupTranscriptRow, 0, len(older))
	for _, row := range older {
		if row.Position > covered {
			pending = append(pending, row)
		}
	}
	var notesByMsg map[pgtype.UUID][]string
	if len(pending) > 0 {
		if loaded, noteErr := transcriptAttachmentNotes(ctx, q, req.WorkspaceID, req.ConversationID, pending, false); noteErr == nil {
			notesByMsg = loaded
		}
	}
	lines, skipped := summaryLinesWithNotes(roster, pending, notesByMsg)
	callCtx, cancel := context.WithTimeout(ctx, summaryTimeout)
	defer cancel()
	text, err := req.Summarize(callCtx, contextsummary.Request{
		WorkspaceID:    uuid.UUID(req.WorkspaceID.Bytes),
		BotID:          uuid.UUID(req.BotID.Bytes),
		ConversationID: uuid.UUID(req.ConversationID.Bytes),
		TurnID:         uuid.UUID(req.TurnID.Bytes),
		Bot:            bot,
		Model:          bot.SummaryModel.String,
		Effort:         bot.SummaryEffort.String,
		BotName:        bot.Name,
		BotRole:        botRole(roster, uuid.UUID(req.BotID.Bytes), bot.Description),
		Previous:       previous,
		Lines:          lines,
		Skipped:        skipped,
	})
	if err != nil {
		// Only a fixed reason is logged: the error must not carry chat text.
		slog.Warn("group summary unavailable", append(logArgs, "reason", summaryFailure(err))...)
		return "", false
	}
	if err = q.UpsertBotConversationSummary(ctx, db.UpsertBotConversationSummaryParams{
		WorkspaceID: req.WorkspaceID, BotID: req.BotID, ConversationID: req.ConversationID,
		Summary: text, ThroughPosition: through, Model: bot.SummaryModel.String,
		UpdatedAt: pgtype.Timestamptz{Time: req.Now, Valid: true},
	}); err != nil {
		// The text is still valid for this turn; the next fresh session
		// summarizes the same rows again.
		slog.Warn("group summary not stored", logArgs...)
	}
	return text, true
}

// summaryLinesWithNotes renders pending rows oldest first. When they exceed
// the input budget, the newest rows win and the count of dropped older rows is
// returned, so the prompt can say that they are missing.
func summaryLinesWithNotes(roster []orchestrator.Member, rows []db.ListGroupTranscriptRow, notesByMsg map[pgtype.UUID][]string) ([]contextsummary.Line, int) {
	remaining := summaryInputBytes
	start := len(rows)
	for start > 0 {
		row := rows[start-1]
		body := appendAttachmentNotes(row.Content, notesByMsg[row.ID])
		size := len(speakerName(roster, row)) + min(len(body), summaryLineBytes) + 3
		if size > remaining {
			break
		}
		remaining -= size
		start--
	}
	lines := make([]contextsummary.Line, 0, len(rows)-start)
	for _, row := range rows[start:] {
		body := appendAttachmentNotes(row.Content, notesByMsg[row.ID])
		lines = append(lines, contextsummary.Line{Speaker: speakerName(roster, row), Body: clipStart(body, summaryLineBytes)})
	}
	return lines, start
}

// botRole combines the bot's group role and global role for the prompt.
func botRole(roster []orchestrator.Member, botID uuid.UUID, description string) string {
	var parts []string
	for _, member := range roster {
		if member.Kind == orchestrator.MemberBot && member.ID == botID && strings.TrimSpace(member.Role) != "" {
			parts = append(parts, "Group role: "+strings.TrimSpace(member.Role))
		}
	}
	if desc := strings.TrimSpace(description); desc != "" {
		parts = append(parts, desc)
	}
	return strings.Join(parts, "\n")
}

// summaryFailure maps an error to a fixed log reason.
func summaryFailure(err error) string {
	var failure *contextsummary.Failure
	switch {
	case errors.Is(err, contextsummary.ErrUnsupported):
		return "unsupported"
	case errors.Is(err, contextsummary.ErrEmpty):
		return "empty"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &failure) && failure.Reason != "":
		return failure.Reason
	default:
		return "failed"
	}
}

// clipStart keeps the beginning of text within limit bytes on a rune boundary.
func clipStart(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "")
}
