// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/budgets"
	"github.com/dunkeltech/botbox/backend/internal/contextsummary"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
)

// TestSummaryRunIsMeteredOnTheTurn covers ADR-0062: the summary runs with the
// bot's CLI, its requests pass the bot's egress proxy, they are metered as
// summary usage on the running turn, and the summary model is admitted only
// while the API marks the turn.
func TestSummaryRunIsMeteredOnTheTurn(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	bot := createPiBot(t, h, base, owner.AccessToken, "Yoda", "yoda-seed")
	const summaryModel = "anthropic/claude-haiku-5-5"
	if r := h.request(http.MethodPatch, base+"/bots/"+bot.Id.String(), map[string]any{"summaryModel": summaryModel, "summaryEffort": "low"}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("set summary model=%d %s", r.status, r.body)
	}
	upstreamCalls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		if r.Header.Get("Authorization") != "Bearer fixture-outside-key" {
			t.Error("credential injection missing")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	defer upstream.Close()
	proxy, err := llmproxy.NewScopedHandler(ws.String(), bot.Id.String(), func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
		return &llmproxy.SecretConfig{UpstreamURL: upstream.URL, AuthKind: llmproxy.AuthKindBearer, SecretValue: "fixture-outside-key"}, nil
	}, &llmproxy.Options{Admit: budgets.ProxyAdmission(h.pool, ws, bot.Id, h.clock.Now), Client: upstream.Client()})
	if err != nil {
		t.Fatal(err)
	}
	// sandbox sends a model request the way Pi does from the bot's computer.
	sandbox := func(ctx context.Context, model string) int {
		req := httptest.NewRequest(http.MethodPost, "/llm/openrouter/v1/chat/completions", strings.NewReader(`{"model":"`+model+`","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer botbox-placeholder")
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		return rec.Code
	}
	var runs []engine.Session
	cliRun := func(ctx context.Context, s engine.Session, emit func(engine.Event) error) error {
		runs = append(runs, s)
		if code := sandbox(ctx, summaryModel); code != http.StatusOK {
			t.Errorf("summary model during the summary run=%d", code)
		}
		if code := sandbox(ctx, "anthropic/claude-opus-5-5"); code == http.StatusOK {
			t.Error("an unconfigured model passed during the summary run")
		}
		return emit(engine.Event{Kind: engine.EventKindMessage, Text: "Decided: ship on Friday."})
	}
	summarize := engine.CLISummarizer(h.pool, cliRun)
	request := func(turnID uuid.UUID, config db.Bot) contextsummary.Request {
		return contextsummary.Request{
			WorkspaceID: ws, BotID: bot.Id, TurnID: turnID, Bot: config, Model: summaryModel, Effort: "low",
			BotName: "Yoda", Lines: []contextsummary.Line{{Speaker: "Ana", Body: "Ship Friday?"}},
		}
	}

	r := h.request(http.MethodPost, base+"/bots/"+bot.Id.String()+"/dm", nil, owner.AccessToken, nil, true)
	var conv apigen.ChatConversation
	r.decode(t, &conv)
	if r = h.request(http.MethodPost, base+"/conversations/"+conv.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "status?"}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatal(string(r.body))
	}
	var turnID uuid.UUID
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Execute: func(ctx context.Context, s engine.Session, emit func(engine.Event) error) error {
		turnID = s.TurnID
		got, err := summarize(ctx, request(s.TurnID, s.Bot))
		if err != nil || got != "Decided: ship on Friday." {
			t.Errorf("summary=%q err=%v", got, err)
		}
		// After the summary run the summary model is pinned out again.
		if code := sandbox(ctx, summaryModel); code == http.StatusOK {
			t.Error("summary model stayed admitted after the summary run")
		}
		failing := engine.CLISummarizer(h.pool, func(context.Context, engine.Session, func(engine.Event) error) error {
			return engine.WithFailureCode(engine.FailureProvider, errors.New("provider said sk-live-123"))
		})
		_, err = failing(ctx, request(s.TurnID, s.Bot))
		var failure *contextsummary.Failure
		if !errors.As(err, &failure) || failure.Reason != engine.FailureProvider || strings.Contains(failure.Error(), "sk-live") {
			t.Errorf("failed summary run: %v", err)
		}
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "done"})
	}}
	if err = worker.Process(context.Background(), queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("summary runs=%d", len(runs))
	}
	run := runs[0]
	if run.Summary == nil || run.Summary.Model != summaryModel || run.Summary.Effort != "low" || run.TurnID != turnID || len(run.Messages) != 0 {
		t.Fatalf("summary session=%+v", run)
	}
	if !strings.Contains(run.Summary.SystemPrompt, "Do not use tools") || !strings.Contains(run.Summary.Prompt, "Ship Friday?") {
		t.Fatalf("summary prompt lost its rules or input: %+v", run.Summary)
	}
	var purpose, model string
	if err = h.pool.QueryRow(context.Background(), "SELECT purpose, model FROM usage_records WHERE workspace_id=$1 AND turn_id=$2", ws, turnID).Scan(&purpose, &model); err != nil {
		t.Fatal(err)
	}
	if purpose != "summary" || model != summaryModel {
		t.Fatalf("usage purpose=%s model=%s", purpose, model)
	}
	var profiles int
	if err = h.pool.QueryRow(context.Background(), "SELECT count(*) FROM model_request_contexts WHERE workspace_id=$1", ws).Scan(&profiles); err != nil {
		t.Fatal(err)
	}
	if profiles != 0 || upstreamCalls != 1 {
		t.Fatalf("profiles=%d upstream calls=%d", profiles, upstreamCalls)
	}
	// Without a running turn there is nothing to meter the summary on.
	if _, err := summarize(context.Background(), request(turnID, db.Bot{})); err == nil || len(runs) != 1 {
		t.Fatal("summary ran without a running turn")
	}
}
