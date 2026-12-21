// SPDX-License-Identifier: AGPL-3.0-only

package buildruns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Advance moves one run as far as it can go now. It is idempotent: a second
// call without news changes nothing.
func (e *Engine) Advance(ctx context.Context, workspaceID, runID uuid.UUID) error {
	// A passed step can start a merge step, whose gates are checked at once.
	// The bound keeps one call short even for a long line of merge steps.
	for pass := 0; pass < 4; pass++ {
		var check bool
		err := e.inTx(ctx, workspaceID, runID, func(q *db.Queries, r *run) ([]uuid.UUID, error) {
			if finished(r.Status) {
				return nil, nil
			}
			var err error
			var notes []uuid.UUID
			if check, notes, err = e.step(ctx, q, r); err != nil {
				return nil, err
			}
			return notes, r.save(ctx, q)
		})
		if err != nil || !check {
			return err
		}
		moved, err := e.check(ctx, workspaceID, runID)
		if err != nil || !moved {
			return err
		}
	}
	return nil
}

// step handles everything that needs no Git host. It reports whether the
// gates of the current step must be checked.
func (e *Engine) step(ctx context.Context, q *db.Queries, r *run) (bool, []uuid.UUID, error) {
	if r.Status == StatusQueued {
		return e.startQueued(ctx, q, r)
	}
	if r.Status == StatusRunning {
		if r.DeadlineAt.Valid && e.now().After(r.DeadlineAt.Time) {
			e.wait(r, WaitTime)
			_, err := say(ctx, q, r, fmt.Sprintf("Run for #%d stopped: it reached its time limit. A person can give it more time or cancel it.", r.IssueNumber), nil)
			return false, nil, err
		}
		if r.BudgetMicros.Valid {
			spent, err := q.BuildRunSpend(ctx, db.BuildRunSpendParams{WorkspaceID: r.WorkspaceID, RunID: r.ID})
			if err != nil {
				return false, nil, fmt.Errorf("read spend of build run: %w", err)
			}
			if spent >= r.BudgetMicros.Int64 {
				e.wait(r, WaitBudget)
				_, err := say(ctx, q, r, fmt.Sprintf("Run for #%d stopped: it used its budget. A person can raise the budget or cancel the run.", r.IssueNumber), nil)
				return false, nil, err
			}
		}
	}
	if r.Status == StatusWaiting {
		switch r.WaitReason {
		case WaitQuestion:
			return e.deliverAnswers(ctx, q, r)
		case WaitApproval, WaitGitHost:
			return true, nil, nil
		case WaitNoBot:
			return e.retryNoBot(ctx, q, r)
		}
		return false, nil, nil
	}
	if r.Phase == phaseCheck {
		return true, nil, nil
	}
	return e.afterWork(ctx, q, r)
}

func (e *Engine) startQueued(ctx context.Context, q *db.Queries, r *run) (bool, []uuid.UUID, error) {
	line, err := q.GetBuildLineForRun(ctx, db.GetBuildLineForRunParams{WorkspaceID: r.WorkspaceID, ID: r.LineID})
	if err != nil {
		return false, nil, fmt.Errorf("load line of build run: %w", err)
	}
	busy, err := q.CountBusyBuildRuns(ctx, db.CountBusyBuildRunsParams{WorkspaceID: r.WorkspaceID, LineID: r.LineID})
	if err != nil {
		return false, nil, fmt.Errorf("count busy build runs: %w", err)
	}
	first, err := q.FirstQueuedBuildRun(ctx, db.FirstQueuedBuildRunParams{WorkspaceID: r.WorkspaceID, LineID: r.LineID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, nil, fmt.Errorf("find next queued build run: %w", err)
	}
	// Runs of a line start in order, and only as many as the line allows.
	if busy >= int64(line.MaxParallelRuns) || first != r.ID {
		return false, nil, nil
	}
	now := e.now()
	r.Status, r.StartedAt = StatusRunning, ts(now)
	r.DeadlineAt = ts(now.Add(time.Duration(r.TimeLimitMinutes) * time.Minute))
	if err := e.event(ctx, q, r, "bot.Box", "started the run"); err != nil {
		return false, nil, err
	}
	return e.startStep(ctx, q, r, r.def.Steps[0].Key, "")
}

// startStep begins a new visit of a step.
func (e *Engine) startStep(ctx context.Context, q *db.Queries, r *run, key, feedback string) (bool, []uuid.UUID, error) {
	step, _, ok := r.step(key)
	if !ok {
		return false, nil, fmt.Errorf("build run step %q missing", key)
	}
	r.Visit++
	r.StepKey, r.Nudged, r.Feedback = key, false, feedback
	if err := q.ExpireBuildRunDecisions(ctx, db.ExpireBuildRunDecisionsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit, Sha: r.HeadSha}); err != nil {
		return false, nil, fmt.Errorf("expire old approvals: %w", err)
	}
	switch {
	case step.Kind == buildlines.StepMerge:
		r.Phase = phaseCheck
		return true, nil, e.event(ctx, q, r, "bot.Box", "checks the gates before the merge")
	case step.Split:
		r.Phase = phaseSplit
		return e.dispatchLead(ctx, q, r, "split")
	}
	r.Phase = phaseWork
	return e.dispatch(ctx, q, r, "step", uuid.Nil, "")
}

// afterWork looks at the turns of the current visit once they ended. A split
// step has one track for the lead and one for each part.
func (e *Engine) afterWork(ctx context.Context, q *db.Queries, r *run) (bool, []uuid.UUID, error) {
	turns, err := q.ListBuildRunVisitTurns(ctx, db.ListBuildRunVisitTurnsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit})
	if err != nil {
		return false, nil, fmt.Errorf("list turns of build run: %w", err)
	}
	parts, err := e.visitParts(ctx, q, r)
	if err != nil {
		return false, nil, err
	}
	if len(turns) == 0 {
		// The bot of the turn was deleted. Another bot takes the step.
		return e.restart(ctx, q, r, parts)
	}
	latest := map[pgtype.UUID]db.ListBuildRunVisitTurnsRow{}
	for _, t := range turns {
		latest[t.SubtaskID] = t
	}
	for _, t := range latest {
		if t.Status == "queued" || t.Status == "running" || t.Status == "waiting_secret" {
			return false, nil, nil
		}
	}
	for _, t := range latest {
		if t.Status != "completed" {
			e.wait(r, WaitTurnFailed)
			r.ErrorCode = t.ErrorCode
			_, err := say(ctx, q, r, fmt.Sprintf("Run for #%d: a bot could not finish the step %s (%s). A person can start the step again or cancel the run.", r.IssueNumber, r.current().Name, t.ErrorCode), nil)
			return false, nil, err
		}
	}
	questions, err := e.visitQuestions(ctx, q, r)
	if err != nil {
		return false, nil, err
	}
	for _, question := range questions {
		if !question.Answer.Valid {
			e.wait(r, WaitQuestion)
			return false, nil, nil
		}
	}
	for _, question := range questions {
		if !question.Delivered {
			return e.deliverAnswers(ctx, q, r)
		}
	}
	results, err := e.visitResults(ctx, q, r)
	if err != nil {
		return false, nil, err
	}
	lead := latest[pgtype.UUID{}]
	switch {
	case r.Phase == phaseSplit && len(parts) > 0:
		r.Phase, r.Nudged = phaseWork, false
		return e.dispatchParts(ctx, q, r, parts, latest)
	case r.Phase == phaseSplit:
		return e.nudgeLead(ctx, q, r, lead, "The lead ended the split without naming the parts.")
	case r.Phase == phaseWork && len(parts) > 0:
		return e.afterParts(ctx, q, r, parts, latest, results)
	}
	// A plain step, or the merge of the parts. Results of parts do not count.
	var own []result
	for _, res := range results {
		if !res.SubtaskID.Valid {
			own = append(own, res)
		}
	}
	if len(own) > 0 {
		r.Phase = phaseCheck
		for i := len(own) - 1; i >= 0; i-- {
			if n := own[i].payload.MergeRequest; n > 0 {
				// The tool accepts at most 1<<30, so the number fits.
				mr := int32(n) // #nosec G115 -- bounded by the tool schema check
				if !r.MergeRequest.Valid || r.MergeRequest.Int32 != mr {
					r.MergeRequest, r.HeadSha = pgtype.Int4{Int32: mr, Valid: true}, ""
				}
				break
			}
		}
		return true, nil, nil
	}
	if r.Phase == phaseIntegrate {
		return e.nudgeLead(ctx, q, r, lead, "The lead ended the merge of the parts without reporting a result.")
	}
	if !r.Nudged {
		r.Nudged = true
		return e.startTurn(ctx, q, r, uuid.UUID(lead.BotID.Bytes), "nudge", nudgePrompt, pgtype.UUID{})
	}
	return e.fail(ctx, q, r, "The bot ended the step twice without reporting a result.")
}

// deliverAnswers starts a turn for each bot that asked once every question of
// the visit has an answer. A part keeps its own track.
func (e *Engine) deliverAnswers(ctx context.Context, q *db.Queries, r *run) (bool, []uuid.UUID, error) {
	questions, err := e.visitQuestions(ctx, q, r)
	if err != nil {
		return false, nil, err
	}
	type asker struct {
		bot  uuid.UUID
		part pgtype.UUID
	}
	var order []asker
	lines := map[asker][]string{}
	for _, question := range questions {
		if !question.Answer.Valid {
			return false, nil, nil
		}
		if question.Delivered {
			continue
		}
		rt, err := q.GetBuildRunTurn(ctx, db.GetBuildRunTurnParams{WorkspaceID: r.WorkspaceID, TurnID: question.TurnID})
		if err != nil {
			return false, nil, fmt.Errorf("load turn of question: %w", err)
		}
		key := asker{bot: question.BotID.Bytes, part: rt.SubtaskID}
		if _, seen := lines[key]; !seen {
			order = append(order, key)
		}
		lines[key] = append(lines[key], fmt.Sprintf("Question: %s\nAnswer from %s: %s", question.Question, question.AnsweredByName, question.Answer.String))
	}
	if len(order) == 0 {
		return false, nil, nil
	}
	if err := q.MarkBuildRunQuestionsDelivered(ctx, db.MarkBuildRunQuestionsDeliveredParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit}); err != nil {
		return false, nil, fmt.Errorf("mark answers delivered: %w", err)
	}
	if r.Status == StatusWaiting {
		e.resume(r)
	}
	for _, a := range order {
		if _, _, err := e.startTurn(ctx, q, r, a.bot, "answer", answerPrompt(lines[a]), a.part); err != nil {
			return false, nil, err
		}
	}
	return false, nil, nil
}

// fail counts a failed check of the current step. The reason goes back to
// the step the line names, or to a person after the last attempt.
func (e *Engine) fail(ctx context.Context, q *db.Queries, r *run, reason string) (bool, []uuid.UUID, error) {
	// A failed check ends any wait, for example for the approval of a merge
	// that the Git host then refused.
	if r.Status == StatusWaiting {
		e.resume(r)
	}
	step := r.current()
	r.attempts[step.Key]++
	eventText := fmt.Sprintf("%s failed its check: %s", step.Name, reason)
	if strings.Contains(reason, "\n") {
		eventText = fmt.Sprintf("%s failed its check:\n%s", step.Name, reason)
	}
	if err := e.event(ctx, q, r, "bot.Box", eventText); err != nil {
		return false, nil, err
	}
	if r.attempts[step.Key] >= step.MaxAttempts {
		r.Feedback = reason
		e.wait(r, WaitAttempts)
		_, err := say(ctx, q, r, fmt.Sprintf("Run for #%d: %s failed %d of %d attempts. A person decides whether to try again.\n%s", r.IssueNumber, step.Name, r.attempts[step.Key], step.MaxAttempts, reason), map[string]any{"gateFailed": true})
		return false, nil, err
	}
	target, _, _ := r.step(step.OnFail)
	if _, err := say(ctx, q, r, fmt.Sprintf("Run for #%d: %s failed its check, back to %s (attempt %d of %d).\n%s", r.IssueNumber, step.Name, target.Name, r.attempts[step.Key]+1, step.MaxAttempts, reason), map[string]any{"gateFailed": true}); err != nil {
		return false, nil, err
	}
	return e.startStep(ctx, q, r, step.OnFail, reason)
}

// next moves on after all gates of the current step passed.
func (e *Engine) next(ctx context.Context, q *db.Queries, r *run) (bool, []uuid.UUID, error) {
	_, i, _ := r.step(r.StepKey)
	if err := e.event(ctx, q, r, "bot.Box", r.current().Name+" passed all gates"); err != nil {
		return false, nil, err
	}
	if i+1 < len(r.def.Steps) {
		return e.startStep(ctx, q, r, r.def.Steps[i+1].Key, "")
	}
	e.finish(r, StatusSucceeded)
	_, err := say(ctx, q, r, fmt.Sprintf("Run for #%d finished: all steps passed.", r.IssueNumber), nil)
	return false, nil, err
}

type candidate struct {
	id     uuid.UUID
	active int64
	order  int
}

// pickBot chooses the next free bot with the role of the step. A bot that
// already worked on the run never judges it. preferred keeps the same bot,
// and its session, when it can still do the step. Bots in busy are taken
// only when no other bot is free.
func (e *Engine) pickBot(ctx context.Context, q *db.Queries, r *run, step buildlines.Step, preferred uuid.UUID, busy ...map[uuid.UUID]bool) (uuid.UUID, bool, error) {
	bots, err := q.ListBuildLineBots(ctx, r.WorkspaceID)
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("list bots of build line: %w", err)
	}
	var ids []pgtype.UUID
	order := map[uuid.UUID]int{}
	for i, b := range bots {
		if b.LineID == r.LineID && b.RoleKey == step.Role {
			ids = append(ids, b.ID)
			order[b.ID.Bytes] = i
		}
	}
	exclude := map[uuid.UUID]bool{}
	if judges(step) {
		authors, err := q.ListBuildRunAuthors(ctx, db.ListBuildRunAuthorsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, StepKeys: producingSteps(r.def)})
		if err != nil {
			return uuid.Nil, false, fmt.Errorf("list authors of build run: %w", err)
		}
		for _, a := range authors {
			exclude[a.Bytes] = true
		}
	}
	rows, err := q.CountActiveTurnsOfBots(ctx, db.CountActiveTurnsOfBotsParams{WorkspaceID: r.WorkspaceID, BotIds: ids})
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("read bot activity: %w", err)
	}
	var free []candidate
	for _, row := range rows {
		id := uuid.UUID(row.ID.Bytes)
		if row.Paused || row.EnvironmentStatus != "running" || exclude[id] {
			continue
		}
		if id == preferred {
			return id, true, nil
		}
		taken := int64(0)
		if len(busy) > 0 && busy[0][id] {
			taken = 1 << 20
		}
		free = append(free, candidate{id: id, active: row.Active + taken, order: order[id]})
	}
	if len(free) == 0 {
		return uuid.Nil, false, nil
	}
	slices.SortFunc(free, func(a, b candidate) int {
		if a.active != b.active {
			return int(a.active - b.active)
		}
		return a.order - b.order
	})
	return free[0].id, true, nil
}

// judges is true for a step whose gates need a bot that wrote nothing.
func judges(step buildlines.Step) bool {
	for _, g := range step.Gates {
		if g.Type == buildlines.GateBotReview || g.Type == buildlines.GateCriteriaEvidence {
			return true
		}
	}
	return false
}

func producingSteps(def buildlines.Definition) []string {
	var keys []string
	for _, s := range def.Steps {
		if s.Kind == buildlines.StepBot && !judges(s) {
			keys = append(keys, s.Key)
		}
	}
	return keys
}

// dispatch starts a bot turn for the current visit with the next free bot of
// the step's role. extra replaces the step prompt for nudges and answers.
func (e *Engine) dispatch(ctx context.Context, q *db.Queries, r *run, purpose string, preferred uuid.UUID, extra string) (bool, []uuid.UUID, error) {
	step := r.current()
	bot, ok, err := e.pickBot(ctx, q, r, step, preferred)
	if err != nil {
		return false, nil, err
	}
	if !ok {
		return e.noBot(ctx, q, r, r.roleName(step.Role))
	}
	prompt := extra
	if prompt == "" {
		line, rows, err := e.promptInput(ctx, q, r)
		if err != nil {
			return false, nil, err
		}
		prompt = e.stepPrompt(r, line, rows)
	}
	return e.startTurn(ctx, q, r, bot, purpose, prompt, pgtype.UUID{})
}

func (e *Engine) noBot(ctx context.Context, q *db.Queries, r *run, role string) (bool, []uuid.UUID, error) {
	if r.WaitReason != WaitNoBot {
		e.wait(r, WaitNoBot)
		_, err := say(ctx, q, r, fmt.Sprintf("Run for #%d waits: no %s bot is free with a running computer.", r.IssueNumber, role), nil)
		return false, nil, err
	}
	return false, nil, nil
}

func (e *Engine) promptInput(ctx context.Context, q *db.Queries, r *run) (db.BuildLine, []db.BuildRunResult, error) {
	line, err := q.GetBuildLineForRun(ctx, db.GetBuildLineForRunParams{WorkspaceID: r.WorkspaceID, ID: r.LineID})
	if err != nil {
		return line, nil, fmt.Errorf("load line of build run: %w", err)
	}
	rows, err := q.ListBuildRunResults(ctx, db.ListBuildRunResultsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID})
	if err != nil {
		return line, nil, fmt.Errorf("list results of build run: %w", err)
	}
	return line, rows, nil
}

// startTurn posts the line that starts a turn, creates the turn and queues it.
func (e *Engine) startTurn(ctx context.Context, q *db.Queries, r *run, bot uuid.UUID, purpose, prompt string, part pgtype.UUID) (bool, []uuid.UUID, error) {
	step := r.current()
	name, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: r.WorkspaceID, ID: pgID(bot)})
	if err != nil {
		return false, nil, fmt.Errorf("load bot of build run: %w", err)
	}
	turnID := uuid.New()
	prompt = strings.ReplaceAll(prompt, turnIDPlaceholder, turnID.String())
	verb := map[string]string{"step": "works on", "nudge": "finishes", "answer": "continues", "split": "splits", "subtask": "builds a part of", "integrate": "merges the parts of"}[purpose]
	msg, err := sayTurn(ctx, q, r, fmt.Sprintf("Run for #%d · %s: @%s %s it.", r.IssueNumber, step.Name, name.Name, verb), step.Key)
	if err != nil {
		return false, nil, err
	}
	if _, err := q.CreateBuildRunBotTurn(ctx, db.CreateBuildRunBotTurnParams{
		ID: pgID(turnID), WorkspaceID: r.WorkspaceID, BotID: pgID(bot), ConversationID: r.ConversationID, MessageID: msg.ID, ContinuationPrompt: prompt,
	}); err != nil {
		return false, nil, fmt.Errorf("create build run turn: %w", err)
	}
	if err := q.InsertBuildRunTurn(ctx, db.InsertBuildRunTurnParams{
		WorkspaceID: r.WorkspaceID, TurnID: pgID(turnID), RunID: r.ID, Visit: r.Visit, StepKey: step.Key, BotID: pgID(bot), Purpose: purpose, SubtaskID: part,
	}); err != nil {
		return false, nil, fmt.Errorf("record build run turn: %w", err)
	}
	if err := e.event(ctx, q, r, name.Name, verb+" "+step.Name); err != nil {
		return false, nil, err
	}
	if r.WaitReason == WaitNoBot {
		e.resume(r)
	}
	// Publish before commit: a failed queue write rolls the turn back.
	if e.Queue != nil {
		if err := e.Queue.Enqueue(ctx, uuid.UUID(r.WorkspaceID.Bytes), bot, turnID); err != nil {
			return false, nil, fmt.Errorf("queue build run turn: %w", err)
		}
	}
	return false, nil, nil
}

type result struct {
	db.BuildRunResult
	payload resultPayload
}

func (e *Engine) visitResults(ctx context.Context, q *db.Queries, r *run) ([]result, error) {
	rows, err := q.ListBuildRunResults(ctx, db.ListBuildRunResultsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID})
	if err != nil {
		return nil, fmt.Errorf("list results of build run: %w", err)
	}
	var out []result
	for _, row := range decodeResults(rows) {
		if row.Visit == r.Visit {
			out = append(out, row)
		}
	}
	return out, nil
}

func decodeResults(rows []db.BuildRunResult) []result {
	out := make([]result, 0, len(rows))
	for _, row := range rows {
		var p resultPayload
		if json.Unmarshal(row.Payload, &p) == nil {
			out = append(out, result{BuildRunResult: row, payload: p})
		}
	}
	return out
}

func (e *Engine) visitQuestions(ctx context.Context, q *db.Queries, r *run) ([]db.ListBuildRunQuestionsRow, error) {
	rows, err := q.ListBuildRunQuestions(ctx, db.ListBuildRunQuestionsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID})
	if err != nil {
		return nil, fmt.Errorf("list questions of build run: %w", err)
	}
	var out []db.ListBuildRunQuestionsRow
	for _, row := range rows {
		if row.Visit == r.Visit {
			out = append(out, row)
		}
	}
	return out, nil
}
