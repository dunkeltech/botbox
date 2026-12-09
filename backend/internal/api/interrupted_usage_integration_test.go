// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/budgets"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

type interruptedUsageFixture struct {
	h     *testHarness
	owner apigen.AuthSessionResponse
	ws    uuid.UUID
	base  string
	bot   apigen.Bot
	conv  apigen.ChatConversation
	queue *fakeTurnQueue
}

// newInterruptedUsageFixture prices fixture tokens at one micro each, so a
// charge equals the token count, and sets a workspace limit so every request
// is budgeted.
func newInterruptedUsageFixture(t *testing.T, priceMicros int64) *interruptedUsageFixture {
	t.Helper()
	f := &interruptedUsageFixture{queue: &fakeTurnQueue{}}
	f.h = newTestHarness(t, nil, harnessOpts{turnQueue: f.queue})
	f.owner, _ = f.h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	f.ws = f.owner.ActiveWorkspace.Id
	f.base = "/api/workspaces/" + f.ws.String()
	r := f.h.request(http.MethodPost, f.base+"/bots", map[string]any{"name": "Atlas", "avatarSeed": "atlas-seed", "llmMode": "cli", "llmProvider": "codex", "llmModel": "fixture"}, f.owner.AccessToken, nil, true)
	r.decode(t, &f.bot)
	for path, body := range map[string]any{
		"/budgets":      map[string]any{"period": "month", "limitMicros": 10_000_000},
		"/model-prices": map[string]any{"provider": "openai", "model": "fixture", "inputMicrosPerMillion": priceMicros, "outputMicrosPerMillion": priceMicros, "cacheMicrosPerMillion": priceMicros},
	} {
		if r = f.h.request(http.MethodPut, f.base+path, body, f.owner.AccessToken, nil, true); r.status != http.StatusOK {
			t.Fatal(string(r.body))
		}
	}
	r = f.h.request(http.MethodPost, f.base+"/bots/"+f.bot.Id.String()+"/dm", nil, f.owner.AccessToken, nil, true)
	r.decode(t, &f.conv)
	r = f.h.request(http.MethodPost, f.base+"/conversations/"+f.conv.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "Stop me"}, f.owner.AccessToken, nil, true)
	if r.status != http.StatusAccepted {
		t.Fatal(string(r.body))
	}
	return f
}

// runCutStream sends one proxied request whose upstream writes frame and then
// drops the connection, as when a stopped turn cuts the provider stream.
func (f *interruptedUsageFixture) runCutStream(t *testing.T, requestBody, frame string, during func()) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if during != nil {
			during()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, frame)
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	defer upstream.Close()
	proxy, err := llmproxy.NewScopedHandler(f.ws.String(), f.bot.Id.String(), func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
		return &llmproxy.SecretConfig{UpstreamURL: upstream.URL, AuthKind: llmproxy.AuthKindBearer, SecretValue: "fixture-outside-key"}, nil
	}, &llmproxy.Options{Admit: budgets.ProxyAdmission(f.h.pool, f.ws, f.bot.Id, f.h.clock.Now), Client: upstream.Client()})
	if err != nil {
		t.Fatal(err)
	}
	worker := &engine.Worker{Pool: f.h.pool, Now: f.h.clock.Now, Execute: func(ctx context.Context, _ engine.Session, _ func(engine.Event) error) error {
		req := httptest.NewRequest(http.MethodPost, "/llm/openai/v1/chat/completions", strings.NewReader(requestBody)).WithContext(ctx)
		proxy.ServeHTTP(httptest.NewRecorder(), req)
		return nil
	}}
	if err = worker.Process(context.Background(), f.queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
}

type usageRow struct {
	input, output, cache int64
	cost                 pgtype.Int8
	known                pgtype.Bool
	estimated            bool
	requestID            uuid.UUID
}

func (f *interruptedUsageFixture) usage(t *testing.T) usageRow {
	t.Helper()
	var row usageRow
	if err := f.h.pool.QueryRow(context.Background(), `SELECT input_tokens, output_tokens, cache_tokens, cost_micros, usage_known, usage_estimated, request_id
		FROM usage_records WHERE workspace_id=$1 AND bot_id=$2 AND source='proxy_meter'`, f.ws, f.bot.Id).
		Scan(&row.input, &row.output, &row.cache, &row.cost, &row.known, &row.estimated, &row.requestID); err != nil {
		t.Fatal(err)
	}
	return row
}

// A stream cut before the final usage report is charged from an estimate and
// no longer blocks the bot. Admins still see it and can correct it (ADR-0063).
func TestInterruptedStreamIsChargedFromEstimate(t *testing.T) {
	t.Parallel()
	f := newInterruptedUsageFixture(t, 1_000_000)
	const requestBody = `{"model":"fixture","stream":true,"messages":[{"role":"user","content":"a fairly long prompt that the estimate counts"}]}`
	const frame = "data: {\"choices\":[{\"delta\":{\"content\":\"partial answer\"}}]}\n\n"
	f.runCutStream(t, requestBody, frame, nil)

	row := f.usage(t)
	wantOutput := (int64(len(frame)) + 2) / 3
	if !row.estimated || row.known.Bool || !row.known.Valid || row.output != wantOutput ||
		row.input < (int64(len(requestBody))+2)/3 || row.cache != 0 ||
		!row.cost.Valid || row.cost.Int64 != row.input+row.output {
		t.Fatalf("estimated usage: %+v", row)
	}
	if err := budgets.CheckSerialized(context.Background(), f.h.pool, f.ws, f.bot.Id, f.h.clock.Now()); err != nil {
		t.Fatalf("estimated usage still blocks budgets: %v", err)
	}

	listPath := f.base + "/subscription-usage/unresolved"
	r := f.h.request(http.MethodGet, listPath, nil, f.owner.AccessToken, nil, false)
	var rows []apigen.UnresolvedSubscriptionUsage
	r.decode(t, &rows)
	if len(rows) != 1 || !rows[0].Estimated || rows[0].RequestId != row.requestID || rows[0].BillingKind != apigen.Metered ||
		rows[0].InputTokens != row.input || rows[0].OutputTokens != row.output || rows[0].CacheTokens != 0 {
		t.Fatalf("estimated rows: %+v", rows)
	}

	settlePath := f.base + "/subscription-usage/" + row.requestID.String() + "/reconcile"
	correction := apigen.ReconcileSubscriptionUsageRequest{Provider: apigen.Openai, Basis: apigen.ProviderReport, InputTokens: 30, OutputTokens: 4, CacheTokens: 10}
	member, _ := f.h.inviteAndAcceptNewUser(f.owner.AccessToken, f.ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	for _, tc := range []struct {
		name, token string
		status      int
	}{
		{"unauthenticated", "", http.StatusUnauthorized},
		{"member", member.AccessToken, http.StatusForbidden},
	} {
		if r = f.h.request(http.MethodPost, settlePath, correction, tc.token, nil, true); r.status != tc.status {
			t.Fatalf("%s correction: %d %s", tc.name, r.status, r.body)
		}
	}
	other := f.h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, f.owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)
	crossPath := "/api/workspaces/" + otherWS.Id.String() + "/subscription-usage/" + row.requestID.String() + "/reconcile"
	if r = f.h.request(http.MethodPost, crossPath, correction, f.owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace correction: %d %s", r.status, r.body)
	}
	if r = f.h.request(http.MethodPost, settlePath, correction, f.owner.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("correction: %d %s", r.status, r.body)
	}
	row = f.usage(t)
	if row.estimated || !row.known.Bool || row.input != 30 || row.output != 4 || row.cache != 10 || row.cost.Int64 != 34 {
		t.Fatalf("corrected usage: %+v", row)
	}
	r = f.h.request(http.MethodGet, listPath, nil, f.owner.AccessToken, nil, false)
	r.decode(t, &rows)
	if len(rows) != 0 {
		t.Fatalf("corrected row still listed: %+v", rows)
	}
	if r = f.h.request(http.MethodPost, settlePath, correction, f.owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("repeat correction: %d %s", r.status, r.body)
	}
}

// The reservation already bounds the whole request, so an estimate never
// charges more than it, even when the cut stream was large.
func TestInterruptedStreamEstimateIsCappedByReservation(t *testing.T) {
	t.Parallel()
	f := newInterruptedUsageFixture(t, 1_000_000)
	const requestBody = `{"model":"fixture","stream":true,"max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`
	frame := "data: {\"choices\":[{\"delta\":{\"content\":\"" + strings.Repeat("x", 60_000) + "\"}}]}\n\n"
	var reserved pgtype.Int8
	f.runCutStream(t, requestBody, frame, func() {
		if err := f.h.pool.QueryRow(context.Background(), `SELECT reserved_micros FROM usage_records WHERE workspace_id=$1 AND bot_id=$2`, f.ws, f.bot.Id).Scan(&reserved); err != nil {
			t.Error(err)
		}
	})
	row := f.usage(t)
	if !reserved.Valid || !row.estimated || !row.cost.Valid || row.cost.Int64 != reserved.Int64 || row.input+row.output <= reserved.Int64 {
		t.Fatalf("reserved=%+v usage=%+v", reserved, row)
	}
}

// Zero-priced models need no estimate: their charge is zero anyway and an
// estimated row would only ask admins to review nothing (ADR-0059).
func TestInterruptedStreamOfFreeModelIsNotEstimated(t *testing.T) {
	t.Parallel()
	f := newInterruptedUsageFixture(t, 0)
	f.runCutStream(t, `{"model":"fixture","stream":true}`, "data: {\"choices\":[]}\n\n", nil)
	row := f.usage(t)
	if row.estimated || !row.cost.Valid || row.cost.Int64 != 0 {
		t.Fatalf("free model usage: %+v", row)
	}
}

// Without any input report or request size nothing safe can be estimated, so
// the request keeps blocking budgets until an admin reconciles it.
func TestInterruptedUsageWithoutBasisStillBlocks(t *testing.T) {
	t.Parallel()
	f := newInterruptedUsageFixture(t, 1_000_000)
	admit := budgets.ProxyAdmission(f.h.pool, f.ws, f.bot.Id, f.h.clock.Now)
	worker := &engine.Worker{Pool: f.h.pool, Now: f.h.clock.Now, Execute: func(ctx context.Context, _ engine.Session, _ func(engine.Event) error) error {
		settle, err := admit(ctx, "openai", "fixture", "/v1/chat/completions")
		if err != nil {
			return err
		}
		return settle(llmproxy.Usage{Interrupted: true, UnreportedBytes: 30})
	}}
	if err := worker.Process(context.Background(), f.queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	row := f.usage(t)
	if row.estimated || row.cost.Valid || row.known.Bool {
		t.Fatalf("usage without basis: %+v", row)
	}
	if err := budgets.CheckSerialized(context.Background(), f.h.pool, f.ws, f.bot.Id, f.h.clock.Now()); err == nil {
		t.Fatal("unknown usage admitted")
	}
}
