// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/contextsummary"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/groups"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SummaryRun turns a Session into a one-shot summary run of the bot's CLI
// (ADR-0062). The runner neither resumes nor saves a CLI session, adds no
// guidance, and turns tools and MCP servers off where the CLI allows it.
type SummaryRun struct {
	SystemPrompt string
	Prompt       string
	Model        string
	// Effort is low, medium, high or empty for the CLI's default.
	Effort string
}

// CLISummarizer runs summary requests with the bot's own CLI in its
// computer, so every model call leaves through the bot's egress worker with
// its credential, guardrails and metering. While it runs, the turn names the
// summary model, which lets admission meter it as summary usage.
func CLISummarizer(pool *pgxpool.Pool, execute ExecuteTurn) groups.Summarizer {
	return func(ctx context.Context, req contextsummary.Request) (string, error) {
		if pool == nil || execute == nil {
			return "", contextsummary.ErrUnsupported
		}
		q := db.New(pool)
		mark := func(ctx context.Context, model pgtype.Text) (int64, error) {
			return q.SetBotTurnSummaryModel(ctx, db.SetBotTurnSummaryModelParams{WorkspaceID: pgID(req.WorkspaceID), ID: pgID(req.TurnID), SummaryModel: model})
		}
		marked, err := mark(ctx, pgtype.Text{String: req.Model, Valid: true})
		if err != nil {
			return "", fmt.Errorf("mark summary run: %w", err)
		}
		if marked != 1 {
			return "", errors.New("summary run needs a running turn")
		}
		defer func() {
			// Clear the mark even when the run was cancelled, so the bot's
			// own CLI cannot use the summary model's exemption afterwards.
			clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, _ = mark(clearCtx, pgtype.Text{})
		}()
		system, user := contextsummary.Prompt(req)
		var text replyText
		err = execute(ctx, Session{
			WorkspaceID: req.WorkspaceID, BotID: req.BotID, ConversationID: req.ConversationID, TurnID: req.TurnID,
			Bot:     req.Bot,
			Summary: &SummaryRun{SystemPrompt: system, Prompt: user, Model: req.Model, Effort: req.Effort},
		}, text.Add)
		if err != nil {
			return "", &contextsummary.Failure{Reason: TurnFailureCode(err), Err: err}
		}
		summary := contextsummary.Clip(text.String())
		if summary == "" {
			return "", contextsummary.ErrEmpty
		}
		return summary, nil
	}
}
