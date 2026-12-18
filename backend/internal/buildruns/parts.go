// SPDX-License-Identifier: AGPL-3.0-only

package buildruns

import (
	"context"
	"fmt"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// maxParts bounds a split. More parts would only queue on the same bots.
const maxParts = 6

func (e *Engine) visitParts(ctx context.Context, q *db.Queries, r *run) ([]db.BuildRunSubtask, error) {
	rows, err := q.ListBuildRunSubtasks(ctx, db.ListBuildRunSubtasksParams{WorkspaceID: r.WorkspaceID, RunID: r.ID})
	if err != nil {
		return nil, fmt.Errorf("list parts of build run: %w", err)
	}
	var out []db.BuildRunSubtask
	for _, p := range rows {
		if p.Visit == r.Visit {
			out = append(out, p)
		}
	}
	return out, nil
}

// partLimit is how many parts the lead may name: one for each bot of the
// role, at most maxParts.
func (e *Engine) partLimit(ctx context.Context, q *db.Queries, r *run) (int, error) {
	bots, err := q.ListBuildLineBots(ctx, r.WorkspaceID)
	if err != nil {
		return 0, fmt.Errorf("list bots of build line: %w", err)
	}
	n := 0
	for _, b := range bots {
		if b.LineID == r.LineID && b.RoleKey == r.current().Role {
			n++
		}
	}
	return max(1, min(n, maxParts)), nil
}

// restart starts the work of the current visit again, after a failed turn,
// a deleted bot or a wait for a free bot.
func (e *Engine) restart(ctx context.Context, q *db.Queries, r *run, parts []db.BuildRunSubtask) (bool, []uuid.UUID, error) {
	switch {
	case r.Phase == phaseSplit:
		return e.dispatchLead(ctx, q, r, "split")
	case r.Phase == phaseIntegrate:
		return e.dispatchLead(ctx, q, r, "integrate")
	case len(parts) > 0:
		turns, err := q.ListBuildRunVisitTurns(ctx, db.ListBuildRunVisitTurnsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit})
		if err != nil {
			return false, nil, fmt.Errorf("list turns of build run: %w", err)
		}
		latest := map[pgtype.UUID]db.ListBuildRunVisitTurnsRow{}
		for _, t := range turns {
			latest[t.SubtaskID] = t
		}
		return e.dispatchParts(ctx, q, r, parts, latest)
	}
	return e.dispatch(ctx, q, r, "step", uuid.Nil, "")
}

func (e *Engine) retryNoBot(ctx context.Context, q *db.Queries, r *run) (bool, []uuid.UUID, error) {
	parts, err := e.visitParts(ctx, q, r)
	if err != nil {
		return false, nil, err
	}
	return e.restart(ctx, q, r, parts)
}

// dispatchLead gives the lead bot of the line a split or merge turn.
func (e *Engine) dispatchLead(ctx context.Context, q *db.Queries, r *run, purpose string) (bool, []uuid.UUID, error) {
	row, err := q.GetBuildLine(ctx, db.GetBuildLineParams{WorkspaceID: r.WorkspaceID, ID: r.LineID})
	if err != nil {
		return false, nil, fmt.Errorf("load line of build run: %w", err)
	}
	if !row.LeadBotID.Valid {
		return e.noBot(ctx, q, r, "lead")
	}
	state, err := q.CountActiveTurnsOfBots(ctx, db.CountActiveTurnsOfBotsParams{WorkspaceID: r.WorkspaceID, BotIds: []pgtype.UUID{row.LeadBotID}})
	if err != nil {
		return false, nil, fmt.Errorf("read lead activity: %w", err)
	}
	if len(state) != 1 || state[0].Paused || state[0].EnvironmentStatus != "running" {
		return e.noBot(ctx, q, r, "lead")
	}
	line, rows, err := e.promptInput(ctx, q, r)
	if err != nil {
		return false, nil, err
	}
	var prompt string
	if purpose == "split" {
		limit, err := e.partLimit(ctx, q, r)
		if err != nil {
			return false, nil, err
		}
		prompt = e.splitPrompt(r, line, rows, limit)
	} else {
		parts, err := e.visitParts(ctx, q, r)
		if err != nil {
			return false, nil, err
		}
		prompt = e.integratePrompt(r, line, rows, parts)
	}
	return e.startTurn(ctx, q, r, uuid.UUID(row.LeadBotID.Bytes), purpose, prompt, pgtype.UUID{})
}

// nudgeLead reminds the lead once to report, then fails the step.
func (e *Engine) nudgeLead(ctx context.Context, q *db.Queries, r *run, lead db.ListBuildRunVisitTurnsRow, reason string) (bool, []uuid.UUID, error) {
	if r.Nudged || !lead.BotID.Valid {
		return e.fail(ctx, q, r, reason)
	}
	r.Nudged = true
	prompt := nudgePrompt
	if r.Phase == phaseSplit {
		prompt = nudgeSplitPrompt
	}
	return e.startTurn(ctx, q, r, uuid.UUID(lead.BotID.Bytes), "nudge", prompt, pgtype.UUID{})
}

// dispatchParts starts a turn for every part that has no result and no turn
// in progress. Each part goes to another bot while one is free.
func (e *Engine) dispatchParts(ctx context.Context, q *db.Queries, r *run, parts []db.BuildRunSubtask, latest map[pgtype.UUID]db.ListBuildRunVisitTurnsRow) (bool, []uuid.UUID, error) {
	results, err := e.visitResults(ctx, q, r)
	if err != nil {
		return false, nil, err
	}
	done := map[pgtype.UUID]bool{}
	for _, res := range results {
		done[res.SubtaskID] = true
	}
	busy := map[uuid.UUID]bool{}
	for _, t := range latest {
		if t.SubtaskID.Valid && (t.Status == "queued" || t.Status == "running" || t.Status == "waiting_secret") {
			busy[t.BotID.Bytes] = true
		}
	}
	line, rows, err := e.promptInput(ctx, q, r)
	if err != nil {
		return false, nil, err
	}
	for _, part := range parts {
		t, started := latest[part.ID]
		if done[part.ID] || (started && (t.Status == "queued" || t.Status == "running" || t.Status == "waiting_secret")) {
			continue
		}
		bot, ok, err := e.pickBot(ctx, q, r, r.current(), uuid.UUID(part.BotID.Bytes), busy)
		if err != nil {
			return false, nil, err
		}
		if !ok {
			return e.noBot(ctx, q, r, r.roleName(r.current().Role))
		}
		busy[bot] = true
		if err := q.SetBuildRunSubtaskBot(ctx, db.SetBuildRunSubtaskBotParams{WorkspaceID: r.WorkspaceID, ID: part.ID, BotID: pgID(bot)}); err != nil {
			return false, nil, fmt.Errorf("assign part: %w", err)
		}
		if _, _, err := e.startTurn(ctx, q, r, bot, "subtask", e.partPrompt(r, line, rows, part), part.ID); err != nil {
			return false, nil, err
		}
	}
	return false, nil, nil
}

// afterParts waits for every part, reminds a bot once that ended without a
// result, and hands the parts to the lead when all are done.
func (e *Engine) afterParts(ctx context.Context, q *db.Queries, r *run, parts []db.BuildRunSubtask, latest map[pgtype.UUID]db.ListBuildRunVisitTurnsRow, results []result) (bool, []uuid.UUID, error) {
	done := map[pgtype.UUID]bool{}
	for _, res := range results {
		done[res.SubtaskID] = true
	}
	missing := false
	for _, part := range parts {
		if done[part.ID] {
			continue
		}
		missing = true
		t, started := latest[part.ID]
		if !started {
			return e.dispatchParts(ctx, q, r, parts, latest)
		}
		if part.Nudged {
			return e.fail(ctx, q, r, fmt.Sprintf("The part %q ended twice without a result.", part.Title))
		}
		if err := q.MarkBuildRunSubtaskNudged(ctx, db.MarkBuildRunSubtaskNudgedParams{WorkspaceID: r.WorkspaceID, ID: part.ID}); err != nil {
			return false, nil, fmt.Errorf("mark part reminded: %w", err)
		}
		if _, _, err := e.startTurn(ctx, q, r, uuid.UUID(t.BotID.Bytes), "nudge", nudgePrompt, part.ID); err != nil {
			return false, nil, err
		}
	}
	if missing {
		return false, nil, nil
	}
	r.Phase, r.Nudged = phaseIntegrate, false
	if err := e.event(ctx, q, r, "bot.Box", fmt.Sprintf("all %d parts of %s are done", len(parts), r.current().Name)); err != nil {
		return false, nil, err
	}
	return e.dispatchLead(ctx, q, r, "integrate")
}
