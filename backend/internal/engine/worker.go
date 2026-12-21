// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/approvals"
	"github.com/dunkeltech/botbox/backend/internal/authbroker"
	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/chatattachments"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/events"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/gitdiff"
	"github.com/dunkeltech/botbox/backend/internal/groups"
	"github.com/dunkeltech/botbox/backend/internal/knowledge"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/notify"
	"github.com/dunkeltech/botbox/backend/internal/observability"
	"github.com/dunkeltech/botbox/backend/internal/orchestrator"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// ErrTurnWaitingSecret indicates the turn paused on a durable secret_request
// and must remain in waiting_secret until fulfilled, denied, expired, or cancelled.
var ErrTurnWaitingSecret = errors.New("turn waiting for secret")

// ChatAttachment holds a validated image loaded for a bot turn.
type ChatAttachment struct {
	ID       uuid.UUID
	Filename string
	MIMEType string
	Data     []byte
}

// Session contains only one conversation's context and public bot configuration.
// Preface is the group brief for this turn. Direct messages leave it empty so
// a DM prompt is not wrapped in a second session (ADR-0015).
type Session struct {
	WorkspaceID, BotID, ConversationID, TurnID uuid.UUID
	// ThreadRootID scopes a turn's history, events and replies to one thread.
	ThreadRootID uuid.UUID
	Bot          db.Bot
	Messages     []db.Message
	// TurnAttachments holds up to MaxAttachmentsPerMessage images to stage into
	// the sandbox and send directly to vision-capable runners for this turn.
	TurnAttachments []ChatAttachment
	Preface         string
	// PrefaceSizes splits Preface into its parts for the context usage view.
	PrefaceSizes orchestrator.ContextSizes
	// BriefThrough is the highest group message position Preface accounts
	// for. The runner saves it with the CLI session (ADR-0061).
	BriefThrough int64
	// BriefDelta is true when Preface holds only messages the resumed CLI
	// session has not seen.
	BriefDelta bool
	// Summary selects a one-shot summary run instead of a chat turn
	// (ADR-0062). Messages and Preface are unused then.
	Summary            *SummaryRun
	AskBeforePrompt    string
	ContinuationPrompt string
	// MemoryPrompt injects always-in-context knowledge base entries and tool guidance.
	MemoryPrompt string
	// KnowledgePrompt explains the shared workspace knowledge base and holds its
	// always-in-context entries (ADR-0068).
	KnowledgePrompt string
	// ChatInstructions holds the current private-chat guidance, including an explicit clear.
	ChatInstructions *string
	// TeamTool is bound to the active turn. Group coordination requires a group.
	TeamTool func(context.Context, string, json.RawMessage) (string, error)
	// BuildTool is bound to the active turn and set only in a build run step.
	// Its text is safe for the model, also when the call fails (ADR-0070).
	BuildTool func(context.Context, string, json.RawMessage) (string, error)
	// MemoryTool is bound to the active turn across both DMs and groups.
	MemoryTool func(context.Context, string, json.RawMessage) (string, error)
	// KnowledgeTool runs a workspace knowledge tool for the active turn. Runners
	// without access to the egress worker's MCP endpoint use it.
	KnowledgeTool func(context.Context, string, json.RawMessage) (string, error)
	// RunID marks a step of a build run. The turn has its own CLI session per
	// run and gets the run context instead of the group brief (ADR-0070).
	RunID uuid.UUID
}

// BuildTools serves the tools that bots use in a build run step.
type BuildTools interface {
	Handles(name string) bool
	Call(ctx context.Context, workspaceID, botID uuid.UUID, name string, args json.RawMessage) (string, error)
	// Result turns an error into text that is safe for the model.
	Result(text string, err error) string
}

// ExecuteTurn runs one bounded turn and propagates event sink failures.
type ExecuteTurn func(context.Context, Session, func(Event) error) error

// Worker makes JetStream redelivery harmless using persisted turn states.
// Running turns are never replayed automatically because tools may have side effects.
type Worker struct {
	Now        func() time.Time
	mu         sync.Mutex
	active     map[string]context.CancelFunc
	Pool       *pgxpool.Pool
	KeyRing    *secrets.KeyRing
	AuthBroker authbroker.Client
	Compute    compute.Driver
	Execute    ExecuteTurn
	Publish    func(context.Context, Session, Event) error
	// Enqueue publishes the next group turn. Direct messages do not use it.
	Enqueue func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error
	// Summarize updates a bot's model summary of older group messages for a
	// fresh CLI session (ADR-0062). Nil keeps the copied summary.
	Summarize groups.Summarizer
	// Signal publishes notification ids on the conversation channel. Nil skips it.
	// The payload must not include message text (issue #17).
	Signal  notify.Signal
	Metrics *observability.Metrics
	// BuildTools handles build run tools for runners that call tools in this
	// process. Nil leaves them unavailable.
	BuildTools BuildTools
	// RunTurnDone wakes the build run engine after a run turn ended.
	RunTurnDone func(ctx context.Context, workspaceID, runID uuid.UUID)
}

func pgID(id uuid.UUID) pgtype.UUID   { return pgtype.UUID{Bytes: id, Valid: true} }
func uuidID(id pgtype.UUID) uuid.UUID { return uuid.UUID(id.Bytes) }

// Process handles one notification while a transaction lock serializes this bot.
func (w *Worker) Process(ctx context.Context, job events.TurnNotification) (err error) {
	ctx, span := observability.Tracer("botbox/engine").Start(ctx, "worker.Process",
		trace.WithAttributes(
			attribute.String("workspace_id", job.WorkspaceID.String()),
			attribute.String("bot_id", job.BotID.String()),
			attribute.String("turn_id", job.TurnID.String()),
		),
	)
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()
	if w.Pool == nil || w.Execute == nil {
		return errors.New("worker is not configured")
	}
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	// Scheduling locks the conversation before bot queues. Claim in the same
	// order so concurrent handoffs cannot deadlock another bot's claim.
	pending, err := q.GetBotTurn(ctx, db.GetBotTurnParams{WorkspaceID: pgID(job.WorkspaceID), ID: pgID(job.TurnID)})
	if err != nil {
		return err
	}
	if uuidID(pending.BotID) != job.BotID {
		return errors.New("turn identity mismatch")
	}
	if _, err = q.GetGroupForUpdate(ctx, db.GetGroupForUpdateParams{WorkspaceID: pending.WorkspaceID, ID: pending.ConversationID}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// Reclaim only after the saved deadline and cleanup grace have passed.
	if err = q.ExpireStaleBotTurns(ctx, db.ExpireStaleBotTurnsParams{WorkspaceID: pgID(job.WorkspaceID), BotID: pgID(job.BotID), AsOf: pgtype.Timestamptz{Time: w.now(), Valid: true}}); err != nil {
		return err
	}
	if err = q.LockBotQueue(ctx, job.WorkspaceID.String()+"/"+job.BotID.String()); err != nil {
		return err
	}
	runtime, err := q.GetBotRuntime(ctx, db.GetBotRuntimeParams{WorkspaceID: pgID(job.WorkspaceID), ID: pgID(job.BotID)})
	if err != nil {
		return err
	}
	if runtime.Paused || runtime.Controlled {
		return errors.New("bot execution is suspended")
	}
	notified, err := q.GetBotTurn(ctx, db.GetBotTurnParams{WorkspaceID: pgID(job.WorkspaceID), ID: pgID(job.TurnID)})
	if err != nil {
		return err
	}
	if uuidID(notified.BotID) != job.BotID {
		return errors.New("turn identity mismatch")
	}
	if notified.Status != "queued" {
		return nil
	}
	turn, err := q.NextQueuedBotTurn(ctx, db.NextQueuedBotTurnParams{WorkspaceID: pgID(job.WorkspaceID), BotID: pgID(job.BotID)})
	if err != nil {
		return err
	}
	if turn.ID != notified.ID {
		return errors.New("earlier turn is queued")
	}
	input, err := q.GetTurnMessage(ctx, db.GetTurnMessageParams{WorkspaceID: turn.WorkspaceID, ID: turn.MessageID})
	if err != nil {
		return err
	}
	var inputReply, allowed bool
	runTurn, err := q.GetBuildRunTurn(ctx, db.GetBuildRunTurnParams{WorkspaceID: turn.WorkspaceID, TurnID: turn.ID})
	isRunTurn := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if isRunTurn {
		// The run has its own limits. Group turn limits and input requests do
		// not count its steps, but a cancelled run starts nothing.
		allowed = runTurn.RunStatus == "running"
	} else if input.ThreadRootID.Valid {
		// Each thread turn follows a human reply and cannot hand work to a bot.
		// Recheck membership in case its author was removed after enqueue.
		allowed, err = q.ThreadBotIsMember(ctx, db.ThreadBotIsMemberParams{
			WorkspaceID: turn.WorkspaceID, ID: turn.ConversationID, BotID: turn.BotID,
		})
	} else {
		// Count and enforce the group cap while the locks are held.
		inputReply, allowed, err = groups.InputTurnClaim(ctx, q, turn, w.now())
		if err == nil && allowed {
			allowed, err = groups.NoteClaim(ctx, q, turn.WorkspaceID, turn.ConversationID)
		}
	}
	if err != nil {
		return err
	}
	if !allowed {
		if err = q.UpdateBotTurn(ctx, db.UpdateBotTurnParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID, Status: "interrupted", ErrorCode: "engine.interrupted"}); err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		if w.Publish != nil {
			if err = w.Publish(ctx, Session{WorkspaceID: job.WorkspaceID, BotID: job.BotID, ConversationID: uuidID(turn.ConversationID), TurnID: job.TurnID, ThreadRootID: uuidID(input.ThreadRootID)}, Event{Kind: EventKindStatus, Status: "idle", BotID: job.BotID.String(), TurnID: job.TurnID.String(), RunID: uuid.NewString(), Sequence: 1, ThreadRootID: threadEventRoot(uuidID(input.ThreadRootID))}); err != nil {
				return err
			}
		}
		if w.Metrics != nil {
			w.Metrics.TurnsTotal.WithLabelValues(job.WorkspaceID.String(), job.BotID.String(), "interrupted").Inc()
		}
		return nil
	}
	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: turn.WorkspaceID, ID: turn.BotID})
	if err != nil {
		return err
	}
	// Commit the running marker before any external side effect. The partial
	// unique index prevents another worker from claiming a second turn per bot.
	claimedAt := w.now()
	runTimeout := time.Duration(config.TurnTimeoutMinutes) * time.Minute
	runCtx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	if err = q.StartBotTurn(runCtx, db.StartBotTurnParams{
		WorkspaceID:   turn.WorkspaceID,
		ID:            turn.ID,
		AsOf:          pgtype.Timestamptz{Time: claimedAt, Valid: true},
		RunDeadlineAt: pgtype.Timestamptz{Time: claimedAt.Add(runTimeout), Valid: true},
	}); err != nil {
		return err
	}
	if err = q.TouchEnvironmentActivity(runCtx, db.TouchEnvironmentActivityParams{
		WorkspaceID: turn.WorkspaceID,
		BotID:       turn.BotID,
		AsOf:        pgtype.Timestamptz{Time: claimedAt, Valid: true},
	}); err != nil {
		return err
	}
	var runID uuid.UUID
	if isRunTurn {
		runID = runTurn.RunID.Bytes
	}
	return w.executeClaimed(runCtx, cancel, tx, turn, config, input, inputReply, runID)
}

func (w *Worker) executeClaimed(runCtx context.Context, cancel context.CancelFunc, tx pgx.Tx, turn db.BotTurn, bot db.Bot, input db.Message, inputReply bool, runID uuid.UUID) (resultErr error) {
	if err := tx.Commit(runCtx); err != nil {
		return err
	}
	q := db.New(w.Pool)
	publish := newTurnPublisher(w.Publish)
	// A failure after claim must not leave a healthy worker showing Thinking
	// forever. Conditional finalization cannot overwrite a secret-wait state.
	defer func() {
		if resultErr == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(runCtx), 5*time.Second)
		defer cancel()
		status, code := "failed", TurnFailureCode(resultErr)
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) && errors.Is(resultErr, context.DeadlineExceeded) {
			status, code = "interrupted", "engine.interrupted"
		}
		_ = q.FinishRunningBotTurn(cleanup, db.FinishRunningBotTurnParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID, Status: status, ErrorCode: code})
		_, _ = q.DeleteUnattachedTurnChatAttachments(cleanup, db.DeleteUnattachedTurnChatAttachmentsParams{WorkspaceID: turn.WorkspaceID, TurnID: turn.ID})
		_ = publish(cleanup, Session{WorkspaceID: uuidID(turn.WorkspaceID), BotID: uuidID(turn.BotID), ConversationID: uuidID(turn.ConversationID), TurnID: uuidID(turn.ID), ThreadRootID: uuidID(input.ThreadRootID)}, Event{Kind: EventKindStatus, Status: "idle"})
		w.runTurnDone(cleanup, turn, runID)
	}()
	history, err := turnContext(runCtx, q, input)
	if err != nil {
		return err
	}
	if runID != uuid.Nil {
		// The prompt carries the run context. The chat of a line mixes all its
		// issues, so its history stays out.
		history = []db.Message{input}
	}
	// Screen the group cap first: a fresh session's brief may call the
	// summary model, which must not run for a group that is out of budget.
	stop, err := groups.ScreenBudget(runCtx, w.Pool, turn.WorkspaceID, turn.ConversationID, turn.BotID, turn.MessageID, w.Signal)
	if err != nil {
		return err
	}
	if stop {
		if err = q.FinishRunningBotTurn(runCtx, db.FinishRunningBotTurnParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID, Status: "budget_exceeded", ErrorCode: "budget_exceeded"}); err != nil {
			return err
		}
		if w.Publish != nil {
			return publish(runCtx, Session{WorkspaceID: uuidID(turn.WorkspaceID), BotID: uuidID(turn.BotID), ConversationID: uuidID(turn.ConversationID), TurnID: uuidID(turn.ID), ThreadRootID: uuidID(input.ThreadRootID), Bot: bot}, Event{Kind: EventKindStatus, Status: "idle"})
		}
		return nil
	}
	// Threads always start a fresh CLI session, so they never resume a brief.
	var cursor int64
	if !input.ThreadRootID.Valid && runID == uuid.Nil {
		if cursor, err = groups.BriefCursor(runCtx, q, turn.WorkspaceID, turn.BotID, turn.ConversationID, bot.LlmProvider); err != nil {
			return err
		}
	}
	// A run step gets the run context in its prompt. The chat of a line holds
	// all of its issues, and their messages would mix up the step.
	var brief groups.Brief
	if runID == uuid.Nil {
		brief, err = groups.Preface(runCtx, q, groups.BriefRequest{
			WorkspaceID: turn.WorkspaceID, ConversationID: turn.ConversationID, BotID: turn.BotID, TurnID: turn.ID,
			Thread: input.ThreadRootID.Valid, Cursor: cursor, Now: w.now(),
			Bot: bot, Summarize: w.Summarize,
		})
		if err != nil {
			return err
		}
	}
	preface := brief.Text
	turnAtts, err := loadTurnAttachments(runCtx, q, turn.WorkspaceID, turn.ConversationID, input, history, brief.MessageIDs)
	if err != nil {
		return err
	}
	session := Session{
		WorkspaceID:        uuidID(turn.WorkspaceID),
		BotID:              uuidID(turn.BotID),
		ConversationID:     uuidID(turn.ConversationID),
		TurnID:             uuidID(turn.ID),
		ThreadRootID:       uuidID(input.ThreadRootID),
		Bot:                bot,
		Messages:           history,
		TurnAttachments:    turnAtts,
		Preface:            preface,
		PrefaceSizes:       brief.Sizes,
		BriefThrough:       brief.Through,
		BriefDelta:         brief.Delta,
		ContinuationPrompt: turn.ContinuationPrompt,
		RunID:              runID,
	}
	if preface == "" {
		session.AskBeforePrompt = formatAskBeforePrompt(bot.AskBefore)
		instructions, err := q.GetBotChatInstructions(runCtx, db.GetBotChatInstructionsParams{
			WorkspaceID: turn.WorkspaceID, BotID: turn.BotID, ID: turn.ConversationID,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("load chat instructions: %w", err)
		}
		if instructions.Valid {
			session.ChatInstructions = &instructions.String
		}
	}
	tools := groups.TeamTools{Pool: w.Pool, Now: w.now, Signal: w.Signal}
	scope := groups.TeamToolScope{WorkspaceID: session.WorkspaceID, BotID: session.BotID, TurnID: session.TurnID}
	session.TeamTool = func(ctx context.Context, name string, args json.RawMessage) (string, error) {
		return tools.Call(ctx, scope, name, args)
	}
	if w.BuildTools != nil && runID != uuid.Nil {
		session.BuildTool = w.buildTool(session.WorkspaceID, session.BotID, session.TurnID)
	}
	memSvc := memory.Service{Pool: w.Pool, Ring: w.KeyRing, Signal: w.Signal, Now: w.now}
	if memPrompt, memErr := memSvc.FormatPromptContext(runCtx, session.WorkspaceID, session.BotID, session.TurnID, true); memErr == nil {
		session.MemoryPrompt = memPrompt
	} else {
		return memErr
	}
	shared := knowledge.Service{Pool: w.Pool, Ring: w.KeyRing, Signal: w.Signal, Now: w.now}
	access := knowledge.ToolAccess{Server: knowledge.MemoryServer, TurnID: session.TurnID}
	if bot.LlmProvider == bots.AgyACPProvider {
		// The session of this runner is bound to the turn already (ADR-0041).
		access = knowledge.ToolAccess{Server: knowledge.NativeServer}
	}
	if session.KnowledgePrompt, err = shared.PromptSection(runCtx, session.WorkspaceID, access); err != nil {
		return err
	}
	memScope := memory.ToolScope{WorkspaceID: session.WorkspaceID, BotID: session.BotID, TurnID: session.TurnID}
	session.MemoryTool = func(ctx context.Context, name string, args json.RawMessage) (string, error) {
		return memSvc.Call(ctx, memScope, name, args)
	}
	session.KnowledgeTool = func(ctx context.Context, name string, args json.RawMessage) (string, error) {
		return shared.Call(ctx, memScope, name, args)
	}
	events := turnEvents{
		worker: w, queries: q, turn: turn, session: &session, publish: publish,
		savedCredentialTried: make(map[string]bool), teamToolCalls: make(map[string]bool),
	}
	emit := func(ev Event) error { return events.emit(runCtx, ev) }
	key := session.WorkspaceID.String() + "/" + session.BotID.String()
	w.mu.Lock()
	if w.active == nil {
		w.active = make(map[string]context.CancelFunc)
	}
	w.active[key] = cancel
	w.mu.Unlock()
	defer func() { w.mu.Lock(); delete(w.active, key); w.mu.Unlock() }()
	if w.Publish != nil {
		_ = publish(runCtx, session, Event{Kind: EventKindStatus, Status: "thinking"})
	}
	var gitBaseline gitdiff.Baseline
	var gitEnvID compute.EnvID
	if w.Compute != nil {
		gitEnvID = w.runningEnvID(runCtx, q, turn.WorkspaceID, turn.BotID)
		if gitEnvID != "" {
			baseCtx, baseCancel := context.WithTimeout(runCtx, gitdiff.TurnSnapshotTimeout)
			if captured, capErr := gitdiff.CaptureBaseline(baseCtx, w.Compute, gitEnvID); capErr == nil {
				gitBaseline = captured
			} else {
				slog.Debug("git turn baseline capture skipped", "bot_id", uuidID(turn.BotID).String(), "err", capErr)
			}
			baseCancel()
		}
	}
	// Recheck after registering cancellation: a pause between claim and
	// registration must not slip through a transient control notification.
	runtime, stateErr := q.GetBotRuntime(runCtx, db.GetBotRuntimeParams{WorkspaceID: turn.WorkspaceID, ID: turn.BotID})
	var runErr error
	if stateErr != nil {
		runErr = stateErr
	} else if runtime.Paused || runtime.Controlled {
		runErr = context.Canceled
	} else {
		stop := db.GetBotTurnStopStateParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID}
		state, err := q.GetBotTurnStopState(runCtx, stop)
		switch {
		case err != nil:
			runErr = err
		case state.StopRequested:
			runErr = context.Canceled
		case state.BudgetStopped:
			runErr = llmproxy.ErrBudgetExceeded
		default:
			go w.watchTurn(runCtx, q, stop, cancel, session.Preface != "")
			runErr = runWithLifecycle(runCtx, w.Execute, session, input, emit)
		}
		// Return only the placeholder through the same continuation path used
		// after human fulfillment. Keep the original turn and time limit.
		for errors.Is(runErr, errUseSavedCredential) && runCtx.Err() == nil {
			session.ContinuationPrompt = strings.TrimSpace(session.ContinuationPrompt + "\n" + events.savedCredentialPrompt)
			runErr = runWithLifecycle(runCtx, w.Execute, session, input, emit)
		}
		if errors.Is(runErr, errUseSavedCredential) {
			runErr = runCtx.Err()
		}
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		runErr = context.DeadlineExceeded
	}
	cancel()
	// Codex exits on the proxy's 429, and the watcher stops Claude Code while
	// it retries. Both would otherwise end as a provider failure or an
	// interruption, and the chat would not say that the budget ran out.
	if runErr != nil && turnBudgetStopped(runCtx, q, turn) {
		runErr = llmproxy.ErrBudgetExceeded
	}
	err = w.finalizeTurn(runCtx, q, &events, outcomeForTurn(runErr, events.waitingSecret), inputReply, gitEnvID, gitBaseline)
	if err == nil {
		w.runTurnDone(runCtx, turn, runID)
	}
	return err
}

func (w *Worker) runTurnDone(ctx context.Context, turn db.BotTurn, runID uuid.UUID) {
	if runID != uuid.Nil && w.RunTurnDone != nil {
		w.RunTurnDone(context.WithoutCancel(ctx), uuidID(turn.WorkspaceID), runID)
	}
}

func (w *Worker) runningEnvID(ctx context.Context, q *db.Queries, wsID, botID pgtype.UUID) compute.EnvID {
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	env, err := q.GetEnvironmentByWorkspaceAndBot(readCtx, db.GetEnvironmentByWorkspaceAndBotParams{
		WorkspaceID: wsID,
		ID:          botID,
	})
	if err != nil || env.Status != string(compute.StatusRunning) || env.EnvID == "" {
		return ""
	}
	return compute.EnvID(env.EnvID)
}

// turnBudgetStopped reports whether the LLM proxy denied a model request of
// this turn for budget (ADR-0048). A read error keeps the original outcome.
func turnBudgetStopped(ctx context.Context, q *db.Queries, turn db.BotTurn) bool {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	state, err := q.GetBotTurnStopState(readCtx, db.GetBotTurnStopStateParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID})
	return err == nil && state.BudgetStopped
}

func turnContext(ctx context.Context, q *db.Queries, input db.Message) ([]db.Message, error) {
	if !input.ThreadRootID.Valid {
		return q.ListTurnContext(ctx, db.ListTurnContextParams{
			WorkspaceID: input.WorkspaceID, ConversationID: input.ConversationID, UpToPosition: input.Position,
		})
	}
	history, err := q.ListThreadTurnContext(ctx, db.ListThreadTurnContextParams{
		WorkspaceID: input.WorkspaceID, ConversationID: input.ConversationID,
		UpToPosition: input.Position, ThreadRootID: input.ThreadRootID,
	})
	if err != nil {
		return nil, err
	}
	root, err := q.GetThreadRoot(ctx, db.GetThreadRootParams{
		WorkspaceID: input.WorkspaceID, ConversationID: input.ConversationID, ID: input.ThreadRootID,
	})
	if err != nil {
		return nil, err
	}
	return append(history, root), nil
}

func loadTurnAttachments(
	ctx context.Context,
	q *db.Queries,
	workspaceID, conversationID pgtype.UUID,
	input db.Message,
	history []db.Message,
	briefMessageIDs []uuid.UUID,
) ([]ChatAttachment, error) {
	ordered := make([]pgtype.UUID, 0, 2+len(briefMessageIDs))
	seen := make(map[uuid.UUID]struct{})
	addCandidate := func(id pgtype.UUID) {
		if !id.Valid {
			return
		}
		u := uuid.UUID(id.Bytes)
		if _, ok := seen[u]; ok {
			return
		}
		seen[u] = struct{}{}
		ordered = append(ordered, id)
	}
	addCandidate(input.ID)
	if input.ThreadRootID.Valid && len(history) > 0 {
		// turnContext places the thread root at the end of history.
		addCandidate(history[len(history)-1].ID)
	}
	for _, id := range briefMessageIDs {
		addCandidate(pgID(id))
	}
	if len(ordered) == 0 {
		return nil, nil
	}
	rows, err := q.ListChatAttachmentsWithDataByMessageIDs(ctx, db.ListChatAttachmentsWithDataByMessageIDsParams{
		WorkspaceID:    workspaceID,
		ConversationID: conversationID,
		MessageIds:     ordered,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	byMsg := make(map[uuid.UUID][]ChatAttachment)
	for _, row := range rows {
		if !row.MessageID.Valid {
			continue
		}
		msgID := uuid.UUID(row.MessageID.Bytes)
		byMsg[msgID] = append(byMsg[msgID], ChatAttachment{
			ID:       uuid.UUID(row.ID.Bytes),
			Filename: row.Filename,
			MIMEType: row.MimeType,
			Data:     row.Data,
		})
	}
	out := make([]ChatAttachment, 0, chatattachments.MaxAttachmentsPerMessage)
	for _, candidate := range ordered {
		for _, att := range byMsg[uuid.UUID(candidate.Bytes)] {
			out = append(out, att)
			if len(out) >= chatattachments.MaxAttachmentsPerMessage {
				return out, nil
			}
		}
	}
	return out, nil
}

var errForeignTurn = errors.New("this call names another turn; use the turn_id from your build step instructions")

// buildTool binds the build run tools to one turn. The tools accept any running
// turn of the bot, but a bot can work in several chats at the same time.
func (w *Worker) buildTool(workspaceID, botID, turnID uuid.UUID) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, name string, args json.RawMessage) (string, error) {
		var call struct {
			TurnID string `json:"turn_id"`
		}
		if json.Unmarshal(args, &call) != nil || !strings.EqualFold(call.TurnID, turnID.String()) {
			return errForeignTurn.Error(), errForeignTurn
		}
		out, err := w.BuildTools.Call(ctx, workspaceID, botID, name, args)
		return w.BuildTools.Result(out, err), err
	}
}

func isTeamTool(name string) bool {
	name = strings.ReplaceAll(name, "-", "_")
	for _, prefix := range []string{"mcp__botbox_team__", "botbox_team."} {
		name = strings.TrimPrefix(name, prefix)
	}
	switch name {
	case groups.TeamStatusTool, groups.TeamProgressTool, groups.SandboxAccessTool, groups.SandboxDestinationsTool, groups.EgressExplanationTool:
		return true
	default:
		return false
	}
}

func (w *Worker) watchTurn(ctx context.Context, q *db.Queries, turn db.GetBotTurnStopStateParams, cancel context.CancelFunc, group bool) {
	// The request is durable. A missed check or a temporary DB failure can
	// be retried without depending on a transient queue notification.
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	var heartbeat <-chan time.Time
	if group {
		lease := time.NewTicker(10 * time.Second)
		defer lease.Stop()
		heartbeat = lease.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat:
			_ = q.TouchBotTurnHeartbeat(ctx, db.TouchBotTurnHeartbeatParams{
				WorkspaceID: turn.WorkspaceID, ID: turn.ID, AsOf: pgtype.Timestamptz{Time: w.now(), Valid: true},
			})
		case <-ticker.C:
			// The LLM proxy sets budget_stopped from another process. The
			// CLI would keep retrying its 429, so the turn ends here.
			state, err := q.GetBotTurnStopState(ctx, turn)
			if err == nil && (state.StopRequested || state.BudgetStopped) {
				cancel()
				return
			}
		}
	}
}

func (w *Worker) routeGroupReply(ctx context.Context, turn db.BotTurn, reply db.Message, content string, inputReply bool) error {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	// Use the claim lock order. Holding the turn row makes the stop request
	// and routing side effects commit in a well-defined order.
	if _, err = q.GetGroupForUpdate(ctx, db.GetGroupForUpdateParams{WorkspaceID: turn.WorkspaceID, ID: turn.ConversationID}); err != nil {
		return err
	}
	stop, err := q.LockRunningBotTurnForFinalization(ctx, db.LockRunningBotTurnForFinalizationParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	var handoffErr error
	done := db.FinishRunningBotTurnParams{WorkspaceID: turn.WorkspaceID, ID: turn.ID, Status: "completed"}
	if !stop {
		ids, err = approvals.NoteReply(ctx, q, turn, reply.Content)
		if err != nil {
			return err
		}
		_, _, _, handoffIDs := orchestrator.ExtractControlDirectives(content)
		mentions, err := notify.HumanMentionsWithHandoff(ctx, q, turn.WorkspaceID, turn.ConversationID, reply.ID, reply.Content, handoffIDs)
		if err != nil {
			return err
		}
		ids = append(ids, mentions...)
		handoffErr = w.planGroupReply(ctx, tx, turn, reply, content, inputReply)
		if handoffErr != nil {
			// A handoff failure does not invalidate notices from the stored reply.
			done.Status, done.ErrorCode = "failed", TurnFailureCode(handoffErr)
		}
	}
	if err = q.FinishRunningBotTurn(ctx, done); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	w.Signal.Send(ctx, uuidID(turn.WorkspaceID), uuidID(turn.ConversationID), ids)
	return handoffErr
}

func (w *Worker) planGroupReply(ctx context.Context, tx pgx.Tx, turn db.BotTurn, reply db.Message, content string, inputReply bool) error {
	// Roll back a full handoff queue independently of the stored reply's
	// notifications and approvals.
	plan, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = plan.Rollback(ctx) }()
	next, err := groups.PlanBotReply(ctx, db.New(plan), turn, reply, content, inputReply, w.now())
	if errors.Is(err, groups.ErrQueueFull) {
		return plan.Rollback(ctx)
	}
	if err != nil {
		return err
	}
	if len(next) > 0 && w.Enqueue == nil {
		return errors.New("group turn queue is not configured")
	}
	for _, item := range next {
		if err = w.Enqueue(ctx, item.WorkspaceID, item.BotID, item.TurnID); err != nil {
			return err
		}
	}
	return plan.Commit(ctx)
}

// Interrupt cancels the active local turn; queued turns keep their position.
func (w *Worker) Interrupt(ws, bot uuid.UUID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if cancel := w.active[ws.String()+"/"+bot.String()]; cancel != nil {
		cancel()
	}
}

func formatAskBeforePrompt(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var rules []struct {
		Kind  string `json:"kind"`
		Label string `json:"label"`
	}
	if json.Unmarshal(raw, &rules) != nil || len(rules) == 0 {
		return ""
	}
	parts := make([]string, 0, len(rules))
	for _, rule := range rules {
		label := strings.TrimSpace(rule.Label)
		switch {
		case label != "" && rule.Kind == "push_protected":
			parts = append(parts, rule.Kind+" ("+label+")")
		case label != "":
			parts = append(parts, label)
		case rule.Kind != "":
			parts = append(parts, rule.Kind)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "Ask before: " + strings.Join(parts, ", ")
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}
