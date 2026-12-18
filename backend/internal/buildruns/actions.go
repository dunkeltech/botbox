// SPDX-License-Identifier: AGPL-3.0-only

package buildruns

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// ErrSecret rejects an answer that holds a credential. Answers reach prompts.
var ErrSecret = errors.New("the answer contains a credential or secret value")

type member struct {
	role workspaces.Role
}

func (e *Engine) member(ctx context.Context, q *db.Queries, workspaceID, userID uuid.UUID) (member, error) {
	m, err := q.GetWorkspaceMember(ctx, db.GetWorkspaceMemberParams{WorkspaceID: pgID(workspaceID), UserID: pgID(userID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return member{}, ErrNotFound
	}
	if err != nil {
		return member{}, fmt.Errorf("load workspace member: %w", err)
	}
	return member{role: workspaces.Role(m.Role)}, nil
}

// manageLine checks that the caller may start and steer runs of the line:
// the same people who may change it, because runs spend its bots' budget.
func (e *Engine) manageLine(ctx context.Context, q *db.Queries, workspaceID, userID, lineID uuid.UUID) (db.GetBuildLineRow, error) {
	m, err := e.member(ctx, q, workspaceID, userID)
	if err != nil {
		return db.GetBuildLineRow{}, err
	}
	line, err := q.GetBuildLine(ctx, db.GetBuildLineParams{WorkspaceID: pgID(workspaceID), ID: pgID(lineID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return line, ErrNotFound
	}
	if err != nil {
		return line, fmt.Errorf("load build line: %w", err)
	}
	if !workspaces.Can(m.role, workspaces.ActionManageBuildLine, line.BuildLine.CreatedByUserID == pgID(userID)) {
		return line, ErrForbidden
	}
	return line, nil
}

// Issues lists open issues of the line's repository for the start dialog.
func (e *Engine) Issues(ctx context.Context, workspaceID, userID, lineID uuid.UUID, search string) ([]githost.Issue, error) {
	q := db.New(e.Pool)
	line, err := e.manageLine(ctx, q, workspaceID, userID, lineID)
	if err != nil {
		return nil, err
	}
	host, err := e.host(ctx, q, line.BuildLine)
	if err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(search) > 200 {
		return nil, ErrValidation
	}
	return host.OpenIssues(ctx, search)
}

// ready checks that every role has a bot and the line has a lead.
func (e *Engine) ready(ctx context.Context, q *db.Queries, line db.GetBuildLineRow) error {
	if !line.LeadBotID.Valid {
		return fmt.Errorf("%w: the line has no lead", ErrNotReady)
	}
	bots, err := q.ListBuildLineBots(ctx, line.BuildLine.WorkspaceID)
	if err != nil {
		return fmt.Errorf("list bots of build line: %w", err)
	}
	r, err := decodeRun(db.BuildRun{Definition: line.BuildLine.Definition, Attempts: []byte("{}")})
	if err != nil {
		return err
	}
	for _, role := range r.def.Roles {
		found := false
		for _, b := range bots {
			found = found || (b.LineID == line.BuildLine.ID && b.RoleKey == role.Key)
		}
		if !found {
			return fmt.Errorf("%w: the role %s has no bot", ErrNotReady, role.Name)
		}
	}
	return nil
}

// queueRun records a queued run for an open issue and wakes the engine.
func (e *Engine) queueRun(ctx context.Context, line db.BuildLine, issue githost.Issue, actor string, startedBy pgtype.UUID) (uuid.UUID, error) {
	if issue.Number < 1 || issue.Number > 1<<30 {
		return uuid.Nil, ErrValidation
	}
	var id uuid.UUID
	err := e.inLineTx(ctx, func(q *db.Queries) error {
		row, err := q.InsertBuildRun(ctx, db.InsertBuildRunParams{
			WorkspaceID: line.WorkspaceID, LineID: line.ID, ConversationID: line.ConversationID,
			IssueNumber: int32(issue.Number), // #nosec G115 -- checked to be at most 1<<30 above
			IssueTitle:  clip(strings.TrimSpace(issue.Title), 255), IssueUrl: clip(issue.URL, 1024),
			IssueBody: clip(issue.Body, 16000), Definition: line.Definition, BudgetMicros: line.RunBudgetMicros,
			TimeLimitMinutes: line.RunTimeLimitMinutes, StartedByUserID: startedBy,
		})
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrIssueBusy
		}
		if err != nil {
			return fmt.Errorf("create build run: %w", err)
		}
		id = row.ID.Bytes
		r, err := decodeRun(row)
		if err != nil {
			return err
		}
		if err := e.event(ctx, q, r, actor, fmt.Sprintf("queued #%d", issue.Number)); err != nil {
			return err
		}
		_, err = say(ctx, q, r, fmt.Sprintf("%s queued a run for #%d %s.", actor, issue.Number, r.IssueTitle), nil)
		return err
	})
	if err == nil {
		e.Kick(line.WorkspaceID.Bytes, id)
	}
	return id, err
}

// Start queues a run for an open issue. The engine starts it when the line
// has room.
func (e *Engine) Start(ctx context.Context, workspaceID, userID, lineID uuid.UUID, number int) (uuid.UUID, error) {
	if number < 1 || number > 1<<30 {
		return uuid.Nil, ErrValidation
	}
	q := db.New(e.Pool)
	line, err := e.manageLine(ctx, q, workspaceID, userID, lineID)
	if err != nil {
		return uuid.Nil, err
	}
	if err := e.ready(ctx, q, line); err != nil {
		return uuid.Nil, err
	}
	host, err := e.host(ctx, q, line.BuildLine)
	if err != nil {
		return uuid.Nil, err
	}
	issue, err := host.Issue(ctx, number)
	if errors.Is(err, githost.ErrNotFound) {
		return uuid.Nil, ErrIssueClosed
	}
	if err != nil {
		return uuid.Nil, err
	}
	if !issue.Open {
		return uuid.Nil, ErrIssueClosed
	}
	person, err := q.GetUserByID(ctx, pgID(userID))
	if err != nil {
		return uuid.Nil, fmt.Errorf("load user: %w", err)
	}
	return e.queueRun(ctx, line.BuildLine, issue, person.DisplayName, pgID(userID))
}

func (e *Engine) inLineTx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := e.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(db.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// steer runs fn on a locked run after checking that the caller manages its line.
func (e *Engine) steer(ctx context.Context, workspaceID, userID, runID uuid.UUID, fn func(q *db.Queries, r *run, name string) error) error {
	err := e.inTx(ctx, workspaceID, runID, func(q *db.Queries, r *run) ([]uuid.UUID, error) {
		if _, err := e.manageLine(ctx, q, workspaceID, userID, r.LineID.Bytes); err != nil {
			return nil, err
		}
		person, err := q.GetUserByID(ctx, pgID(userID))
		if err != nil {
			return nil, err
		}
		if err := fn(q, r, person.DisplayName); err != nil {
			return nil, err
		}
		return nil, r.save(ctx, q)
	})
	if err == nil {
		e.Kick(workspaceID, runID)
	}
	return err
}

// Cancel ends a run. Running turns get a stop request; queued turns never start.
func (e *Engine) Cancel(ctx context.Context, workspaceID, userID, runID uuid.UUID) error {
	return e.steer(ctx, workspaceID, userID, runID, func(q *db.Queries, r *run, name string) error {
		if finished(r.Status) {
			return ErrState
		}
		e.finish(r, StatusCancelled)
		if err := q.InterruptQueuedBuildRunTurns(ctx, db.InterruptQueuedBuildRunTurnsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID}); err != nil {
			return err
		}
		if err := q.StopRunningBuildRunTurns(ctx, db.StopRunningBuildRunTurnsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID}); err != nil {
			return err
		}
		if err := q.ExpireBuildRunDecisions(ctx, db.ExpireBuildRunDecisionsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: -1, Sha: ""}); err != nil {
			return err
		}
		if err := e.event(ctx, q, r, name, "cancelled the run"); err != nil {
			return err
		}
		_, err := say(ctx, q, r, fmt.Sprintf("%s cancelled the run for #%d.", name, r.IssueNumber), nil)
		return err
	})
}

// ResumeInput answers the reason a run waits. BudgetMicros raises the run
// budget, RemoveBudget drops it.
type ResumeInput struct {
	BudgetMicros *int64
	RemoveBudget bool
}

// Resume lets a waiting run continue after a person looked at it.
func (e *Engine) Resume(ctx context.Context, workspaceID, userID, runID uuid.UUID, in ResumeInput) error {
	return e.steer(ctx, workspaceID, userID, runID, func(q *db.Queries, r *run, name string) error {
		if r.Status != StatusWaiting {
			return ErrState
		}
		if in.RemoveBudget && in.BudgetMicros != nil {
			return ErrValidation
		}
		switch r.WaitReason {
		case WaitQuestion, WaitApproval:
			// People answer these with their own buttons.
			return ErrState
		case WaitBudget:
			spent, err := q.BuildRunSpend(ctx, db.BuildRunSpendParams{WorkspaceID: r.WorkspaceID, RunID: r.ID})
			if err != nil {
				return err
			}
			switch {
			case in.RemoveBudget:
				r.BudgetMicros = pgtype.Int8{}
			case in.BudgetMicros != nil && *in.BudgetMicros > spent && *in.BudgetMicros <= 1_000_000_000_000:
				r.BudgetMicros = pgtype.Int8{Int64: *in.BudgetMicros, Valid: true}
			default:
				return ErrValidation
			}
		case WaitTime:
			r.DeadlineAt = ts(e.now().Add(time.Duration(r.TimeLimitMinutes) * time.Minute))
			r.WaitingSince = pgtype.Timestamptz{}
		}
		reason := r.WaitReason
		e.resume(r)
		if err := e.event(ctx, q, r, name, "let the run continue"); err != nil {
			return err
		}
		switch reason {
		case WaitAttempts:
			step := r.current()
			r.attempts[step.Key] = 0
			_, _, err := e.startStep(ctx, q, r, step.OnFail, r.Feedback)
			return err
		case WaitTurnFailed:
			parts, err := e.visitParts(ctx, q, r)
			if err != nil {
				return err
			}
			_, _, err = e.restart(ctx, q, r, parts)
			return err
		}
		return nil
	})
}

// canDecide is true for people of the chat with write access and for
// workspace owners and admins, as for group approvals.
func (e *Engine) canDecide(ctx context.Context, q *db.Queries, r *run, userID uuid.UUID) error {
	m, err := e.member(ctx, q, r.WorkspaceID.Bytes, userID)
	if err != nil {
		return err
	}
	if m.role == workspaces.RoleOwner || m.role == workspaces.RoleAdmin {
		return nil
	}
	in, err := q.IsBuildRunChatMember(ctx, db.IsBuildRunChatMemberParams{WorkspaceID: r.WorkspaceID, ConversationID: r.ConversationID, MemberID: pgID(userID)})
	if err != nil {
		return err
	}
	if !in || m.role == workspaces.RoleViewer {
		return ErrForbidden
	}
	return nil
}

// Answer records the answer to a bot's question. The bot gets it in a new
// turn once every question of its step has an answer.
func (e *Engine) Answer(ctx context.Context, workspaceID, userID, runID, questionID uuid.UUID, answer string) error {
	answer = strings.TrimSpace(answer)
	err := e.inTx(ctx, workspaceID, runID, func(q *db.Queries, r *run) ([]uuid.UUID, error) {
		// Access comes first, so a stranger learns nothing from a bad body.
		if err := e.canDecide(ctx, q, r, userID); err != nil {
			return nil, err
		}
		if n := utf8.RuneCountInString(answer); n < 1 || n > 2000 || strings.ContainsRune(answer, 0) {
			return nil, ErrValidation
		}
		question, err := q.LockBuildRunQuestion(ctx, db.LockBuildRunQuestionParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, ID: pgID(questionID)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if question.Answer.Valid || finished(r.Status) || question.Visit != r.Visit {
			return nil, ErrState
		}
		if err := memory.CheckWorkspaceZeroSecret(ctx, q, e.Ring, workspaceID, answer); err != nil {
			if errors.Is(err, memory.ErrSecretDetected) {
				return nil, ErrSecret
			}
			return nil, err
		}
		if err := q.AnswerBuildRunQuestion(ctx, db.AnswerBuildRunQuestionParams{WorkspaceID: r.WorkspaceID, ID: question.ID, Answer: pgtype.Text{String: answer, Valid: true}, AnsweredByUserID: pgID(userID)}); err != nil {
			return nil, err
		}
		person, err := q.GetUserByID(ctx, pgID(userID))
		if err != nil {
			return nil, err
		}
		if err := e.event(ctx, q, r, person.DisplayName, "answered a question"); err != nil {
			return nil, err
		}
		_, err = say(ctx, q, r, fmt.Sprintf("%s answered: %s", person.DisplayName, answer), map[string]any{"questionId": questionID.String()})
		return nil, err
	})
	if err == nil {
		e.Kick(workspaceID, runID)
	}
	return err
}

// Decide approves or rejects the current commit of a step.
func (e *Engine) Decide(ctx context.Context, workspaceID, userID, runID, decisionID uuid.UUID, approve bool, comment string) error {
	comment = strings.TrimSpace(comment)
	err := e.inTx(ctx, workspaceID, runID, func(q *db.Queries, r *run) ([]uuid.UUID, error) {
		if err := e.canDecide(ctx, q, r, userID); err != nil {
			return nil, err
		}
		if utf8.RuneCountInString(comment) > 2000 || strings.ContainsRune(comment, 0) {
			return nil, ErrValidation
		}
		d, err := q.LockBuildRunDecision(ctx, db.LockBuildRunDecisionParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, ID: pgID(decisionID)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		// An approval holds for the commit it names. After a new push the
		// request expires and a new one is posted.
		if d.Status != "pending" || d.Visit != r.Visit || d.Sha != r.HeadSha || finished(r.Status) {
			return nil, ErrState
		}
		if comment != "" {
			if err := memory.CheckWorkspaceZeroSecret(ctx, q, e.Ring, workspaceID, comment); err != nil {
				if errors.Is(err, memory.ErrSecretDetected) {
					return nil, ErrSecret
				}
				return nil, err
			}
		}
		status, verb := "rejected", "rejected"
		if approve {
			status, verb = "approved", "approved"
		}
		if err := q.DecideBuildRunDecision(ctx, db.DecideBuildRunDecisionParams{WorkspaceID: r.WorkspaceID, ID: d.ID, Status: status, Comment: comment, DecidedByUserID: pgID(userID)}); err != nil {
			return nil, err
		}
		person, err := q.GetUserByID(ctx, pgID(userID))
		if err != nil {
			return nil, err
		}
		text := fmt.Sprintf("%s %s %s", person.DisplayName, verb, r.current().Name)
		if d.Sha != "" {
			text += " at commit " + short(d.Sha)
		}
		if err := e.event(ctx, q, r, person.DisplayName, verb+" "+r.current().Name); err != nil {
			return nil, err
		}
		if comment != "" {
			text += ": " + comment
		}
		_, err = say(ctx, q, r, text, map[string]any{"decisionId": decisionID.String()})
		return nil, err
	})
	if err == nil {
		e.Kick(workspaceID, runID)
	}
	return err
}
