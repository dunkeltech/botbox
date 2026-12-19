// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/budgets"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/engine/enginetest"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// budgetStopBody is the proxy's whole answer at a budget stop. The sandbox
// reads it, so it names no amount, turn, approval or credential.
const budgetStopBody = `{"error":{"code":"budget_exceeded","message":"budget exhausted"}}` + "\n"

// budgetStopReply is the partial text a bot wrote before its budget ran out.
const budgetStopReply = "Starting the task."

// budgetStopGuard only bounds a broken test. The worker polls every 500 ms.
const budgetStopGuard = 20 * time.Second

type budgetStopRoute struct {
	botProvider, path, model, auth string
	subscription                   bool
	usage                          string
	contentType                    string
}

var (
	claudeSubscriptionRoute = budgetStopRoute{
		botProvider: "anthropic", path: "/llm/anthropic/v1/messages?beta=true", model: "claude-sonnet-fixture",
		auth: llmproxy.AuthKindClaudeOAuth, subscription: true, contentType: "text/event-stream",
		// 70 input and 40 output tokens cost 110 microdollars at the fixture price.
		usage: "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":70,\"output_tokens\":0}}}\n\n" +
			"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":40}}\n\ndata: {\"type\":\"message_stop\"}\n\n",
	}
	codexAPIKeyRoute = budgetStopRoute{
		botProvider: "codex", path: "/llm/openai/v1/responses", model: "fixture-codex",
		auth: llmproxy.AuthKindBearer, contentType: "application/json",
		usage: `{"usage":{"input_tokens":70,"output_tokens":40}}`,
	}
)

type budgetStopTurn struct {
	h        *testHarness
	queue    *fakeTurnQueue
	token    string
	ws       uuid.UUID
	base     string
	bot      apigen.Bot
	conv     apigen.ChatConversation
	proxy    http.Handler
	route    budgetStopRoute
	mu       sync.Mutex
	upstream []upstreamReply
	calls    int
}

type upstreamReply struct {
	status      int
	contentType string
	body        string
}

// newBudgetStopTurn queues one DM turn for a bot with a daily cap and a
// scoped LLM proxy whose upstream answers with the given replies in order.
func newBudgetStopTurn(t *testing.T, route budgetStopRoute, limitMicros int64, upstream []upstreamReply) *budgetStopTurn {
	t.Helper()
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	s := &budgetStopTurn{h: h, queue: queue, token: owner.AccessToken, ws: ws, base: "/api/workspaces/" + ws.String(), route: route, upstream: upstream}
	r := h.request(http.MethodPost, s.base+"/bots", map[string]any{"name": "Atlas", "avatarSeed": "atlas-seed", "llmMode": "cli", "llmProvider": route.botProvider, "llmModel": route.model}, s.token, nil, true)
	r.decode(t, &s.bot)
	priceProvider := "openai"
	if route.botProvider == "anthropic" {
		priceProvider = "anthropic"
	}
	for path, body := range map[string]any{
		"/budgets":                    map[string]any{"botId": s.bot.Id, "period": "day", "limitMicros": limitMicros},
		"/model-prices":               map[string]any{"provider": priceProvider, "model": route.model, "inputMicrosPerMillion": 1000000, "outputMicrosPerMillion": 1000000, "cacheMicrosPerMillion": 1000000},
		"/subscription-budget-policy": map[string]any{"enabled": route.subscription},
	} {
		if r = h.request(http.MethodPut, s.base+path, body, s.token, nil, true); r.status != http.StatusOK && r.status != http.StatusNoContent {
			t.Fatalf("PUT %s: %d %s", path, r.status, r.body)
		}
	}
	r = h.request(http.MethodPost, s.base+"/bots/"+s.bot.Id.String()+"/dm", nil, s.token, nil, true)
	r.decode(t, &s.conv)
	r = h.request(http.MethodPost, s.base+"/conversations/"+s.conv.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "Run the long task"}, s.token, nil, true)
	if r.status != http.StatusAccepted || len(queue.jobs) != 1 {
		t.Fatalf("send: %d %s", r.status, r.body)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.calls == len(s.upstream) {
			t.Error("a denied request reached the provider")
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		reply := s.upstream[s.calls]
		s.calls++
		w.Header().Set("Content-Type", reply.contentType)
		w.WriteHeader(reply.status)
		_, _ = io.WriteString(w, reply.body)
	}))
	t.Cleanup(server.Close)
	proxy, err := llmproxy.NewScopedHandler(ws.String(), s.bot.Id.String(), func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
		return &llmproxy.SecretConfig{UpstreamURL: server.URL, AuthKind: route.auth, SecretValue: "fixture-outside-key"}, nil
	}, &llmproxy.Options{Admit: budgets.ProxyAdmission(h.pool, ws, s.bot.Id, h.clock.Now), Client: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	s.proxy = proxy
	return s
}

// send is one model request of the CLI through the bot's proxy.
func (s *budgetStopTurn) send(ctx context.Context) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, s.route.path, strings.NewReader(`{"model":"`+s.route.model+`","stream":true}`)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer botbox-placeholder")
	rec := httptest.NewRecorder()
	s.proxy.ServeHTTP(rec, req)
	return rec
}

func (s *budgetStopTurn) providerCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *budgetStopTurn) history(t *testing.T) apigen.ChatHistory {
	t.Helper()
	r := s.h.request(http.MethodGet, s.base+"/conversations/"+s.conv.Id.String()+"/messages", nil, s.token, nil, false)
	if r.status != http.StatusOK {
		t.Fatalf("history: %d %s", r.status, r.body)
	}
	var history apigen.ChatHistory
	r.decode(t, &history)
	return history
}

func (s *budgetStopTurn) budgetStopped(t *testing.T) bool {
	t.Helper()
	turn := s.queue.jobs[0].TurnID
	state, err := s.h.queries.GetBotTurnStopState(context.Background(), db.GetBotTurnStopStateParams{
		WorkspaceID: pgtype.UUID{Bytes: s.ws, Valid: true}, ID: pgtype.UUID{Bytes: turn, Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	return state.BudgetStopped
}

func (s *budgetStopTurn) budgetApprovals(t *testing.T) int {
	t.Helper()
	var count int
	if err := s.h.pool.QueryRow(context.Background(), "SELECT count(*) FROM approvals WHERE workspace_id=$1 AND bot_id=$2 AND kind='raise_budget' AND status='pending'", s.ws, s.bot.Id).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// retryUntilStopped replays Claude Code's recorded retry records and then
// keeps "retrying" like the real CLI, which waits up to minutes. Only the
// worker's cancellation ends it, as the agent kills the process group.
func retryUntilStopped(t *testing.T, stdout string) func(context.Context, engine.Session, func(engine.Event) error) error {
	return func(ctx context.Context, _ engine.Session, emit func(engine.Event) error) error {
		if err := engine.Stream(ctx, "claude", io.NopCloser(strings.NewReader(stdout)), io.NopCloser(strings.NewReader("")), emit); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("CLI process killed")
		case <-time.After(budgetStopGuard):
			t.Error("the worker did not stop a CLI that retries the budget stop")
			return errors.New("fake CLI gave up")
		}
	}
}

// TestBudgetStopEndsCLITurn reproduces a daily cap that runs out during a CLI
// turn. The first model request spends the cap. The proxy denies the next one
// with 429 budget_exceeded, which Claude Code retries for minutes and Codex
// exits on. Both turns must end as budget_exceeded, keep the bot's partial
// reply, and leave one raise_budget approval (ADR-0048).
func TestBudgetStopEndsCLITurn(t *testing.T) {
	claudeRetries := readEngineFixture(t, "budget_stop_claude.jsonl")
	codexFailure := readEngineFixture(t, "budget_stop_codex.jsonl")
	failCLI := func(context.Context, engine.Session, func(engine.Event) error) error {
		return errors.New("fake CLI exited unsuccessfully")
	}
	for _, tc := range []struct {
		name        string
		route       budgetStopRoute
		limit       int64
		upstream    []upstreamReply
		statuses    []int
		beforeRetry func(*testing.T, *budgetStopTurn)
		cli         func(*testing.T) func(context.Context, engine.Session, func(engine.Event) error) error
		status      string
		code        string
		stopped     bool
		approvals   int
	}{
		{
			name: "claude subscription retries", route: claudeSubscriptionRoute, limit: 100,
			upstream: []upstreamReply{{200, "text/event-stream", claudeSubscriptionRoute.usage}},
			statuses: []int{200, 429},
			cli: func(t *testing.T) func(context.Context, engine.Session, func(engine.Event) error) error {
				return retryUntilStopped(t, claudeRetries)
			},
			status: "budget_exceeded", code: "budget_exceeded", stopped: true, approvals: 1,
		},
		{
			name: "codex exits on the 429", route: codexAPIKeyRoute, limit: 100,
			upstream: []upstreamReply{{200, "application/json", codexAPIKeyRoute.usage}},
			statuses: []int{200, 429},
			cli: func(*testing.T) func(context.Context, engine.Session, func(engine.Event) error) error {
				return enginetest.CLI{Name: "codex", Stdout: codexFailure, ExitCode: 1}.Run
			},
			status: "budget_exceeded", code: "budget_exceeded", stopped: true, approvals: 1,
		},
		{
			// A CLI that finished its reply keeps it: only a failed or stopped
			// run becomes budget_exceeded.
			name: "reply finished before the stop", route: codexAPIKeyRoute, limit: 100,
			upstream: []upstreamReply{{200, "application/json", codexAPIKeyRoute.usage}},
			statuses: []int{200, 429},
			cli: func(*testing.T) func(context.Context, engine.Session, func(engine.Event) error) error {
				return func(context.Context, engine.Session, func(engine.Event) error) error { return nil }
			},
			status: "completed", stopped: true, approvals: 1,
		},
		{
			// Removing the model price triggers a real 503 model_price_required
			// from the budget service, which must not mark the turn budget_stopped.
			name: "budget service unavailable stays 503", route: claudeSubscriptionRoute, limit: 100,
			upstream: []upstreamReply{{200, "text/event-stream", "data: {\"type\":\"message_stop\"}\n\n"}},
			statuses: []int{200, 503},
			beforeRetry: func(t *testing.T, s *budgetStopTurn) {
				t.Helper()
				if _, err := s.h.pool.Exec(context.Background(), "DELETE FROM model_prices WHERE workspace_id=$1", s.ws); err != nil {
					t.Fatal(err)
				}
			},
			cli:    func(*testing.T) func(context.Context, engine.Session, func(engine.Event) error) error { return failCLI },
			status: "failed", code: engine.FailureTurn,
		},
		{
			name: "provider rate limit keeps its 429", route: codexAPIKeyRoute, limit: 1000000,
			upstream: []upstreamReply{{429, "application/json", `{"error":{"type":"rate_limit_error","message":"fixture-outside-key"}}`}},
			statuses: []int{429},
			cli: func(*testing.T) func(context.Context, engine.Session, func(engine.Event) error) error {
				return enginetest.CLI{Name: "codex", Stdout: codexFailure, ExitCode: 1}.Run
			},
			status: "failed", code: engine.FailureTurn,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newBudgetStopTurn(t, tc.route, tc.limit, tc.upstream)
			cli := tc.cli(t)
			worker := &engine.Worker{Pool: s.h.pool, Now: s.h.clock.Now, Execute: func(ctx context.Context, session engine.Session, emit func(engine.Event) error) error {
				if err := emit(engine.Event{Kind: engine.EventKindTextDelta, Text: budgetStopReply}); err != nil {
					return err
				}
				for i, want := range tc.statuses {
					if i == 1 && tc.beforeRetry != nil {
						tc.beforeRetry(t, s)
					}
					rec := s.send(ctx)
					if rec.Code != want {
						t.Errorf("request %d: status %d want %d: %s", i, rec.Code, want, rec.Body.String())
					}
					body := rec.Body.String()
					if want == http.StatusTooManyRequests && tc.stopped && body != budgetStopBody {
						t.Errorf("budget stop body changed: %q", body)
					}
					for _, private := range []string{"fixture-outside-key", s.ws.String(), s.bot.Id.String(), session.TurnID.String()} {
						if strings.Contains(body, private) {
							t.Errorf("request %d leaked %q into the sandbox: %s", i, private, body)
						}
					}
					// x-should-retry: false makes Claude Code print "not your
					// usage limit" into the chat (ADR-0048).
					if rec.Header().Get("x-should-retry") != "" || rec.Header().Get("Retry-After") != "" {
						t.Errorf("request %d changed retry headers: %v", i, rec.Header())
					}
				}
				return cli(ctx, session, emit)
			}}
			ctx, cancel := context.WithTimeout(t.Context(), 2*budgetStopGuard)
			defer cancel()
			if err := worker.Process(ctx, s.queue.jobs[0]); err != nil {
				t.Fatal(err)
			}

			history := s.history(t)
			if len(history.Turns) != 1 || string(history.Turns[0].Status) != tc.status || history.Turns[0].ErrorCode != tc.code {
				t.Fatalf("turn = %+v, want %s/%s", history.Turns, tc.status, tc.code)
			}
			replies := 0
			for _, message := range history.Messages {
				if message.SenderType != "bot" {
					continue
				}
				if message.Content == budgetStopReply {
					replies++
				}
				// The worker stops Claude Code before it prints its own
				// rate-limit text into the chat.
				if strings.Contains(message.Content, "API Error") || strings.Contains(message.Content, "usage limit") {
					t.Errorf("CLI error text reached the chat: %q", message.Content)
				}
			}
			if replies != 1 {
				t.Errorf("partial reply was not kept: %+v", history.Messages)
			}
			if got := s.budgetStopped(t); got != tc.stopped {
				t.Errorf("budget_stopped = %v, want %v", got, tc.stopped)
			}
			if got := s.budgetApprovals(t); got != tc.approvals {
				t.Errorf("raise_budget approvals = %d, want %d", got, tc.approvals)
			}
			if got := s.providerCalls(); got != len(tc.upstream) {
				t.Errorf("provider calls = %d, want %d", got, len(tc.upstream))
			}
		})
	}
}

// TestBudgetStopStaysInWorkspace checks that neither the stop flag nor the
// stopped turn crosses a workspace boundary.
func TestBudgetStopStaysInWorkspace(t *testing.T) {
	s := newBudgetStopTurn(t, codexAPIKeyRoute, 100, []upstreamReply{{200, "application/json", codexAPIKeyRoute.usage}})
	r := s.h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, s.token, nil, true)
	var other apigen.WorkspaceSummary
	r.decode(t, &other)
	otherWS := pgtype.UUID{Bytes: other.Id, Valid: true}
	turnID := pgtype.UUID{Bytes: s.queue.jobs[0].TurnID, Valid: true}

	worker := &engine.Worker{Pool: s.h.pool, Now: s.h.clock.Now, Execute: func(ctx context.Context, _ engine.Session, _ func(engine.Event) error) error {
		// Another workspace's proxy cannot mark this running turn, not
		// even with this bot's ID.
		if err := s.h.queries.MarkBotTurnBudgetStopped(ctx, db.MarkBotTurnBudgetStoppedParams{WorkspaceID: otherWS, ID: turnID}); err != nil {
			return err
		}
		if _, err := s.h.queries.GetBotTurnStopState(ctx, db.GetBotTurnStopStateParams{WorkspaceID: otherWS, ID: turnID}); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("stop state readable from another workspace: %v", err)
		}
		foreign := budgets.ProxyAdmission(s.h.pool, other.Id, s.bot.Id, s.h.clock.Now)
		for range 2 {
			settle, err := foreign(ctx, "openai", codexAPIKeyRoute.model, "/v1/responses")
			if err == nil {
				_ = settle(llmproxy.Usage{Known: true})
				t.Error("cross-workspace admission")
			}
			if errors.Is(err, llmproxy.ErrBudgetExceeded) {
				t.Error("cross-workspace admission reported this workspace's budget")
			}
		}
		if rec := s.send(ctx); rec.Code != http.StatusOK {
			t.Errorf("own request: %d %s", rec.Code, rec.Body.String())
		}
		return errors.New("fake CLI exited unsuccessfully")
	}}
	if err := worker.Process(t.Context(), s.queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	if s.budgetStopped(t) {
		t.Fatal("another workspace marked the turn")
	}
	if turns := s.history(t).Turns; len(turns) != 1 || turns[0].Status != "failed" || turns[0].ErrorCode != engine.FailureTurn {
		t.Fatalf("turn = %+v", turns)
	}

	// The spent budget now stops the bot, but only its own workspace sees the turn.
	r = s.h.request(http.MethodGet, "/api/workspaces/"+other.Id.String()+"/conversations/"+s.conv.Id.String()+"/messages", nil, s.token, nil, false)
	if r.status != http.StatusNotFound {
		t.Fatalf("foreign workspace history: %d %s", r.status, r.body)
	}
	if rec := s.send(t.Context()); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("spent budget admitted: %d", rec.Code)
	}
}
