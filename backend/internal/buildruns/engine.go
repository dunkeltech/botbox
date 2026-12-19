// SPDX-License-Identifier: AGPL-3.0-only

// Package buildruns takes one issue through a build line (ADR-0070). A state
// machine starts each step as a bot turn, evaluates the quality gates itself and
// merges. Bots report results through tools; a chat message never passes a gate.
package buildruns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/dunkeltech/botbox/backend/internal/notify"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Run states and the reasons a run waits for a person.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusWaiting   = "waiting"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"

	WaitQuestion   = "question"
	WaitApproval   = "approval"
	WaitAttempts   = "attempts"
	WaitBudget     = "budget"
	WaitTime       = "time"
	WaitTurnFailed = "turn_failed"
	WaitNoBot      = "no_bot"
	WaitGitHost    = "git_host"

	phaseWork      = "work"
	phaseCheck     = "check"
	phaseSplit     = "split"
	phaseIntegrate = "integrate"

	maxQuestionsPerVisit = 3
	maxFeedbackChars     = 4000
)

var (
	// ErrNotFound covers missing runs, lines and those of other workspaces.
	ErrNotFound = errors.New("build run not found")
	// ErrForbidden means the caller may not do this with the run.
	ErrForbidden = errors.New("insufficient permissions for this build run")
	// ErrNotReady means the line misses bots, a lead or an access token.
	ErrNotReady = errors.New("the build line is not ready")
	// ErrIssueBusy rejects a second unfinished run for the same issue.
	ErrIssueBusy = errors.New("this issue already has an unfinished run")
	// ErrIssueClosed rejects closed issues and pull requests.
	ErrIssueClosed = errors.New("the issue is closed or not an issue")
	// ErrState means the run is not in a state that allows this action.
	ErrState = errors.New("the build run is not in a state for this action")
	// ErrValidation rejects invalid input.
	ErrValidation = errors.New("invalid build run request")
)

// TurnQueue schedules a bot turn. Workers retry a notification that arrives
// before the transaction commits.
type TurnQueue interface {
	Enqueue(ctx context.Context, workspaceID, botID, turnID uuid.UUID) error
}

// HostFactory opens a repository. Tests replace it with a fake host.
type HostFactory func(repo githost.Repository, token string) (githost.Host, error)

// Engine advances build runs. It is safe for concurrent use: each step takes
// the row lock of its run.
type Engine struct {
	Pool   *pgxpool.Pool
	Ring   *secrets.KeyRing
	Queue  TurnQueue
	Hosts  HostFactory
	Signal notify.Signal
	Now    func() time.Time
	Logger *slog.Logger

	kickOnce sync.Once
	kick     chan runRef
}

type runRef struct{ workspace, run uuid.UUID }

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

func (e *Engine) logger() *slog.Logger {
	if e.Logger != nil {
		return e.Logger
	}
	return slog.Default()
}

func (e *Engine) host(ctx context.Context, q *db.Queries, line db.BuildLine) (githost.Host, error) {
	if !line.GitTokenSecretID.Valid {
		return nil, fmt.Errorf("%w: no access token", ErrNotReady)
	}
	secret, err := q.GetBuildLineTokenSecret(ctx, db.GetBuildLineTokenSecretParams{WorkspaceID: line.WorkspaceID, ID: line.GitTokenSecretID})
	if err != nil {
		return nil, fmt.Errorf("%w: access token missing", ErrNotReady)
	}
	if e.Ring == nil {
		return nil, fmt.Errorf("%w: no key ring", ErrNotReady)
	}
	plain, err := e.Ring.Decrypt(secrets.EnvelopeCiphertext{KeyID: secret.KekID, WrappedDEK: secret.WrappedDek, Ciphertext: secret.EncryptedValue},
		secrets.SecretAAD(uuid.UUID(line.WorkspaceID.Bytes), "workspace", uuid.UUID(secret.ID.Bytes)))
	if err != nil {
		return nil, fmt.Errorf("%w: access token unreadable", ErrNotReady)
	}
	repo := githost.Repository{Provider: githost.Provider(line.GitProvider), Origin: line.GitOrigin, Path: line.ProjectPath}
	factory := e.Hosts
	if factory == nil {
		factory = func(repo githost.Repository, token string) (githost.Host, error) {
			return githost.New(repo, token, githost.PublicClient())
		}
	}
	return factory(repo, strings.TrimSpace(string(plain)))
}

func (e *Engine) kicks() chan runRef {
	e.kickOnce.Do(func() { e.kick = make(chan runRef, 64) })
	return e.kick
}

// Kick asks the loop to advance a run soon, for example after a turn ended.
// Without a running loop the next tick picks the run up.
func (e *Engine) Kick(workspaceID, runID uuid.UUID) {
	select {
	case e.kicks() <- runRef{workspaceID, runID}:
	default:
	}
}

// Loop advances all unfinished runs every interval and kicked runs at once.
func (e *Engine) Loop(ctx context.Context, interval time.Duration) {
	kick := e.kicks()
	// Label checks wait for Git hosts. They run beside the runs, so a slow
	// host of one line does not stop the runs of all workspaces.
	var pickup sync.WaitGroup
	defer pickup.Wait()
	pickup.Go(func() { e.pickUpLoop(ctx, interval) })
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ref := <-kick:
			e.advanceLogged(ctx, ref.workspace, ref.run)
		case <-ticker.C:
			if err := e.Tick(ctx); err != nil && ctx.Err() == nil {
				e.logger().Warn("build run tick failed", "err", err)
			}
		}
	}
}

// Tick advances every unfinished run once.
func (e *Engine) Tick(ctx context.Context) error {
	refs, err := db.New(e.Pool).ListActiveBuildRuns(ctx)
	if err != nil {
		return fmt.Errorf("list unfinished build runs: %w", err)
	}
	for _, r := range refs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		e.advanceLogged(ctx, r.WorkspaceID.Bytes, r.ID.Bytes)
	}
	return nil
}

func (e *Engine) advanceLogged(ctx context.Context, workspaceID, runID uuid.UUID) {
	passCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := e.Advance(passCtx, workspaceID, runID); err != nil && ctx.Err() == nil {
		e.logger().Warn("build run step failed", "run_id", runID.String(), "err", err)
	}
}

// run is a locked run row with its decoded definition and step attempts.
type run struct {
	db.BuildRun
	def      buildlines.Definition
	attempts map[string]int
}

func decodeRun(row db.BuildRun) (*run, error) {
	r := &run{BuildRun: row, attempts: map[string]int{}}
	if err := json.Unmarshal(row.Definition, &r.def); err != nil {
		return nil, fmt.Errorf("decode run definition: %w", err)
	}
	if err := json.Unmarshal(row.Attempts, &r.attempts); err != nil {
		return nil, fmt.Errorf("decode run attempts: %w", err)
	}
	return r, nil
}

func (r *run) step(key string) (buildlines.Step, int, bool) {
	for i, s := range r.def.Steps {
		if s.Key == key {
			return s, i, true
		}
	}
	return buildlines.Step{}, -1, false
}

func (r *run) current() buildlines.Step {
	s, _, _ := r.step(r.StepKey)
	return s
}

func (r *run) roleName(key string) string {
	for _, role := range r.def.Roles {
		if role.Key == key {
			return role.Name
		}
	}
	return key
}

func (r *run) save(ctx context.Context, q *db.Queries) error {
	attempts, err := json.Marshal(r.attempts)
	if err != nil {
		return err
	}
	if err := q.SaveBuildRun(ctx, db.SaveBuildRunParams{
		WorkspaceID: r.WorkspaceID, ID: r.ID, Status: r.Status, WaitReason: r.WaitReason, Phase: r.Phase,
		StepKey: r.StepKey, Visit: r.Visit, Attempts: attempts, Nudged: r.Nudged, Feedback: clip(r.Feedback, maxFeedbackChars),
		MergeRequest: r.MergeRequest, Branch: r.Branch, HeadSha: r.HeadSha, BudgetMicros: r.BudgetMicros,
		DeadlineAt: r.DeadlineAt, WaitingSince: r.WaitingSince, ErrorCode: r.ErrorCode, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
	}); err != nil {
		return fmt.Errorf("save build run: %w", err)
	}
	return nil
}

func (e *Engine) event(ctx context.Context, q *db.Queries, r *run, actor, text string) error {
	if err := q.InsertBuildRunEvent(ctx, db.InsertBuildRunEventParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Actor: clip(actor, 100), Text: clip(text, 1000)}); err != nil {
		return fmt.Errorf("record build run event: %w", err)
	}
	return nil
}

// say posts a system line in the chat of the run.
func say(ctx context.Context, q *db.Queries, r *run, text string, meta map[string]any) (db.Message, error) {
	if meta == nil {
		meta = map[string]any{}
	}
	meta["buildRunId"] = uuid.UUID(r.ID.Bytes).String()
	raw, err := json.Marshal(meta)
	if err != nil {
		return db.Message{}, err
	}
	msg, err := q.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID: pgID(uuid.New()), WorkspaceID: r.WorkspaceID, ConversationID: r.ConversationID,
		SenderType: "system", Kind: "system", Content: text, Metadata: raw,
	})
	if err != nil {
		return db.Message{}, fmt.Errorf("post build run message: %w", err)
	}
	return msg, nil
}

// sayTurn posts the line that starts a bot turn. The worker accepts only
// marked system text as the input of a turn.
func sayTurn(ctx context.Context, q *db.Queries, r *run, text, step string) (db.Message, error) {
	raw, err := json.Marshal(map[string]any{"source": engine.BuildRunSource, "buildRunId": uuid.UUID(r.ID.Bytes).String(), "buildStep": step})
	if err != nil {
		return db.Message{}, err
	}
	msg, err := q.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID: pgID(uuid.New()), WorkspaceID: r.WorkspaceID, ConversationID: r.ConversationID,
		SenderType: "system", Kind: "text", Content: text, Metadata: raw,
	})
	if err != nil {
		return db.Message{}, fmt.Errorf("post build run message: %w", err)
	}
	return msg, nil
}

// card posts a build card that people answer with buttons. The mentions in
// the text notify the people of the chat.
func (e *Engine) card(ctx context.Context, q *db.Queries, r *run, text string, meta map[string]any) (db.Message, []uuid.UUID, error) {
	meta["buildRunId"] = uuid.UUID(r.ID.Bytes).String()
	raw, err := json.Marshal(meta)
	if err != nil {
		return db.Message{}, nil, err
	}
	people, err := q.ListBuildRunMembers(ctx, db.ListBuildRunMembersParams{WorkspaceID: r.WorkspaceID, ConversationID: r.ConversationID})
	if err != nil {
		return db.Message{}, nil, fmt.Errorf("list people of build run chat: %w", err)
	}
	var mentions []string
	for _, p := range people {
		if p.Role != "viewer" && p.DisplayName != "" {
			mentions = append(mentions, "@"+p.DisplayName)
		}
	}
	content := strings.TrimSpace(strings.Join(mentions, " ") + " " + text)
	msg, err := q.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID: pgID(uuid.New()), WorkspaceID: r.WorkspaceID, ConversationID: r.ConversationID,
		SenderType: "system", Kind: "build_card", Content: content, Metadata: raw,
	})
	if err != nil {
		return db.Message{}, nil, fmt.Errorf("post build card: %w", err)
	}
	ids, err := notify.HumanMentions(ctx, q, r.WorkspaceID, r.ConversationID, msg.ID, msg.Content)
	if err != nil {
		return db.Message{}, nil, fmt.Errorf("notify people of build card: %w", err)
	}
	return msg, ids, nil
}

// inTx runs fn with the locked run. fn returns the notifications to publish
// after commit.
func (e *Engine) inTx(ctx context.Context, workspaceID, runID uuid.UUID, fn func(q *db.Queries, r *run) ([]uuid.UUID, error)) error {
	tx, err := e.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin build run change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	row, err := q.LockBuildRun(ctx, db.LockBuildRunParams{WorkspaceID: pgID(workspaceID), ID: pgID(runID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock build run: %w", err)
	}
	r, err := decodeRun(row)
	if err != nil {
		return err
	}
	notes, err := fn(q, r)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit build run change: %w", err)
	}
	if len(notes) > 0 {
		e.Signal.Send(ctx, workspaceID, uuid.UUID(r.ConversationID.Bytes), notes)
	}
	return nil
}

func finished(status string) bool {
	return status == StatusSucceeded || status == StatusFailed || status == StatusCancelled
}

func (e *Engine) wait(r *run, reason string) {
	if r.Status != StatusWaiting {
		r.WaitingSince = ts(e.now())
	}
	r.Status, r.WaitReason = StatusWaiting, reason
}

// resume ends a wait. Time spent waiting for a person moves the deadline.
func (e *Engine) resume(r *run) {
	if r.WaitingSince.Valid && r.DeadlineAt.Valid {
		r.DeadlineAt = ts(r.DeadlineAt.Time.Add(e.now().Sub(r.WaitingSince.Time)))
	}
	r.Status, r.WaitReason, r.WaitingSince, r.ErrorCode = StatusRunning, "", pgtype.Timestamptz{}, ""
}

func (e *Engine) finish(r *run, status string) {
	r.Status, r.WaitReason, r.WaitingSince, r.FinishedAt = status, "", pgtype.Timestamptz{}, ts(e.now())
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func pgID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

func clip(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit-1]) + "…"
}
