// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/budgets"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
)

func TestAdminReconcilesSubscriptionUsage(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Alex", "Acme Bots", "acme")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	if other.status != http.StatusCreated {
		t.Fatalf("create other workspace: %d %s", other.status, other.body)
	}
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)

	bot := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-seed")
	googleBotResp := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Gemini", "avatarSeed": "gemini-seed", "llmMode": "cli", "llmProvider": "agy", "llmModel": "gemini-2.5-pro",
	}, owner.AccessToken, nil, true)
	if googleBotResp.status != http.StatusCreated {
		t.Fatalf("create google bot: %d %s", googleBotResp.status, googleBotResp.body)
	}
	var googleBot apigen.Bot
	googleBotResp.decode(t, &googleBot)
	requestID := uuid.New()
	googleRequestID := uuid.New()
	ctx := t.Context()
	// Store explicit provider 'openai' even though the bot is openrouter (e.g. desktop Codex plan).
	if _, err := h.pool.Exec(ctx, `INSERT INTO usage_records
		(workspace_id, bot_id, request_id, source, provider, model, billing_kind, subscription_budgeted,
		 usage_known, input_tokens, output_tokens, cache_tokens, created_at)
		VALUES ($1, $2, $3, 'proxy_meter', 'openai', 'gpt-fixture', 'subscription', true, false, 0, 0, 0, $4)`,
		ws, bot.Id, requestID, h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	// Legacy empty-provider row falls back to canonical provider mapped from bot.llm_provider ('agy' -> 'google').
	if _, err := h.pool.Exec(ctx, `INSERT INTO usage_records
		(workspace_id, bot_id, request_id, source, model, billing_kind, subscription_budgeted,
		 usage_known, input_tokens, output_tokens, cache_tokens, created_at)
		VALUES ($1, $2, $3, 'proxy_meter', 'gemini-2.5-pro', 'subscription', true, false, 0, 0, 0, $4)`,
		ws, googleBot.Id, googleRequestID, h.clock.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if r := h.request(http.MethodPut, base+"/budgets",
		map[string]any{"period": "month", "limitMicros": 1000000}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("set budget: %d %s", r.status, r.body)
	}
	if err := budgets.CheckSerialized(ctx, h.pool, ws, bot.Id, h.clock.Now()); err != nil {
		t.Fatalf("unresolved usage unexpectedly blocked budget: %v", err)
	}
	getBotResp := h.request(http.MethodGet, base+"/bots/"+bot.Id.String(), nil, owner.AccessToken, nil, false)
	if getBotResp.status != http.StatusOK {
		t.Fatalf("get bot: %d %s", getBotResp.status, getBotResp.body)
	}
	var gotBot apigen.Bot
	getBotResp.decode(t, &gotBot)
	if gotBot.UnresolvedUsageCount == nil || *gotBot.UnresolvedUsageCount != 1 {
		t.Fatalf("unresolvedUsageCount=%v want=1", gotBot.UnresolvedUsageCount)
	}
	listBotsResp := h.request(http.MethodGet, base+"/bots", nil, owner.AccessToken, nil, false)
	var botList apigen.BotListResponse
	listBotsResp.decode(t, &botList)
	var foundAtlas, foundGemini int
	for _, b := range botList.Bots {
		if b.UnresolvedUsageCount == nil {
			t.Fatalf("missing unresolvedUsageCount on %s", b.Name)
		}
		if b.Id == bot.Id {
			foundAtlas = *b.UnresolvedUsageCount
		}
		if b.Id == googleBot.Id {
			foundGemini = *b.UnresolvedUsageCount
		}
	}
	if foundAtlas != 1 || foundGemini != 1 {
		t.Fatalf("list unresolved counts atlas=%d gemini=%d", foundAtlas, foundGemini)
	}
	if r := h.request(http.MethodGet, "/api/workspaces/"+otherWS.Id.String()+"/bots/"+bot.Id.String(), nil, owner.AccessToken, nil, false); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace get bot: %d %s", r.status, r.body)
	}

	listPath := base + "/subscription-usage/unresolved"
	settlePath := base + "/subscription-usage/" + requestID.String() + "/reconcile"
	input := apigen.ReconcileSubscriptionUsageRequest{
		Provider: apigen.Openai, Basis: apigen.OperatorEstimate, InputTokens: 1,
	}
	for _, tc := range []struct {
		name, token string
		status      int
	}{
		{"unauthenticated", "", http.StatusUnauthorized},
		{"member", member.AccessToken, http.StatusForbidden},
		{"viewer", viewer.AccessToken, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if r := h.request(http.MethodGet, listPath, nil, tc.token, nil, false); r.status != tc.status {
				t.Fatalf("list: %d %s", r.status, r.body)
			}
			if r := h.request(http.MethodPost, settlePath, input, tc.token, nil, true); r.status != tc.status {
				t.Fatalf("reconcile: %d %s", r.status, r.body)
			}
		})
	}
	crossPath := "/api/workspaces/" + otherWS.Id.String() + "/subscription-usage/" + requestID.String() + "/reconcile"
	if r := h.request(http.MethodPost, crossPath, input, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace reconcile: %d %s", r.status, r.body)
	}
	list := func(token string) []apigen.UnresolvedSubscriptionUsage {
		t.Helper()
		r := h.request(http.MethodGet, listPath, nil, token, nil, false)
		if r.status != http.StatusOK {
			t.Fatalf("list unresolved: %d %s", r.status, r.body)
		}
		var rows []apigen.UnresolvedSubscriptionUsage
		r.decode(t, &rows)
		return rows
	}
	if rows := list(owner.AccessToken); len(rows) != 2 ||
		rows[0].BillingKind != apigen.Subscription ||
		rows[0].RequestId != requestID || rows[0].BotName != "Atlas" || rows[0].Provider != "openai" || rows[0].Model != "gpt-fixture" ||
		rows[1].RequestId != googleRequestID || rows[1].BotName != "Gemini" || rows[1].Provider != "google" || rows[1].Model != "gemini-2.5-pro" {
		t.Fatalf("unresolved rows: %+v", rows)
	}
	for _, invalid := range []map[string]any{
		{"provider": "openai", "basis": "provider_report", "inputTokens": 1, "cacheTokens": 0},
		{"provider": "openai", "basis": "provider_report", "inputTokens": "1", "cacheTokens": 0, "outputTokens": 0},
		{"provider": "openai", "basis": "provider_report", "inputTokens": -1, "cacheTokens": 0, "outputTokens": 0},
		{"provider": "openai", "basis": "provider_report", "inputTokens": 1, "cacheTokens": 2, "outputTokens": 0},
		{"provider": "openrouter", "basis": "provider_report", "inputTokens": 1, "cacheTokens": 0, "outputTokens": 0},
		{"provider": "openai", "basis": "unspecified", "inputTokens": 1, "cacheTokens": 0, "outputTokens": 0},
	} {
		if r := h.request(http.MethodPost, settlePath, invalid, admin.AccessToken, nil, true); r.status != http.StatusBadRequest {
			t.Fatalf("invalid adjustment: %d %s", r.status, r.body)
		}
	}
	if r := h.request(http.MethodPost, settlePath, input, admin.AccessToken, nil, true); r.status != http.StatusConflict {
		t.Fatalf("price missing: %d %s", r.status, r.body)
	}
	price := apigen.ModelPriceRequest{Provider: "openai", Model: "gpt-fixture", InputMicrosPerMillion: 2_000_000}
	if r := h.request(http.MethodPut, base+"/model-prices", price, admin.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("set price: %d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, settlePath, input, admin.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("reconcile: %d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, settlePath, input, admin.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("repeat reconciliation: %d %s", r.status, r.body)
	}
	googleSettlePath := base + "/subscription-usage/" + googleRequestID.String() + "/reconcile"
	googleInput := apigen.ReconcileSubscriptionUsageRequest{
		Provider: apigen.Google, Basis: apigen.ProviderReport, InputTokens: 2,
	}
	if r := h.request(http.MethodPost, googleSettlePath, googleInput, admin.AccessToken, nil, true); r.status != http.StatusConflict {
		t.Fatalf("google price missing: %d %s", r.status, r.body)
	}
	googlePrice := apigen.ModelPriceRequest{Provider: "google", Model: "gemini-2.5-pro", InputMicrosPerMillion: 1_000_000}
	if r := h.request(http.MethodPut, base+"/model-prices", googlePrice, admin.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("set google price: %d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, googleSettlePath, googleInput, admin.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("reconcile google: %d %s", r.status, r.body)
	}
	if rows := list(admin.AccessToken); len(rows) != 0 {
		t.Fatalf("settled request remains listed: %+v", rows)
	}
	if err := budgets.Check(ctx, db.New(h.pool), ws, bot.Id, h.clock.Now()); err != nil {
		t.Fatalf("budget still blocked after reconciliation: %v", err)
	}
	getBotAfter := h.request(http.MethodGet, base+"/bots/"+bot.Id.String(), nil, owner.AccessToken, nil, false)
	getBotAfter.decode(t, &gotBot)
	if gotBot.UnresolvedUsageCount == nil || *gotBot.UnresolvedUsageCount != 0 {
		t.Fatalf("unresolvedUsageCount after reconcile=%v want=0", gotBot.UnresolvedUsageCount)
	}
	var inputTokens, charge int64
	var known bool
	if err := h.pool.QueryRow(ctx, `SELECT input_tokens, internal_charge_micros, usage_known
		FROM usage_records WHERE workspace_id=$1 AND request_id=$2`, ws, requestID).Scan(&inputTokens, &charge, &known); err != nil {
		t.Fatal(err)
	}
	if inputTokens != 1 || charge != 2 || !known {
		t.Fatalf("settled usage input=%d charge=%d known=%t", inputTokens, charge, known)
	}
	var basis string
	if err := h.pool.QueryRow(ctx, `SELECT metadata->>'basis' FROM audit_log
		WHERE workspace_id=$1 AND target_id=$2 AND action='subscription_usage.reconciled'`, ws, requestID).Scan(&basis); err != nil || basis != "operator_estimate" {
		t.Fatalf("audit basis=%q err=%v", basis, err)
	}
}

// Metered requests that settled without a cost block budgets too (for example
// a local model server that crashed mid-stream). Before they were listed here,
// admins had no way to find or clear them.
func TestAdminReconcilesMeteredUsage(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Alex", "Acme Bots", "acme")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	if other.status != http.StatusCreated {
		t.Fatalf("create other workspace: %d %s", other.status, other.body)
	}
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)
	bot := createPiBot(t, h, base, owner.AccessToken, "Local", "local-seed")
	ctx := t.Context()
	insert := func(workspace uuid.UUID, known *bool, cost *int64) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := h.pool.Exec(ctx, `INSERT INTO usage_records
			(workspace_id, bot_id, request_id, source, provider, model, billing_kind, subscription_budgeted,
			 usage_known, cost_micros, input_tokens, output_tokens, cache_tokens, created_at)
			VALUES ($1, $2, $3, 'proxy_meter', 'openai-compatible', 'local-model', 'metered', false, $4, $5, 0, 0, 0, $6)`,
			workspace, bot.Id, id, known, cost, h.clock.Now()); err != nil {
			t.Fatal(err)
		}
		return id
	}
	unknown, zero := false, int64(0)
	stuck := insert(ws, &unknown, nil)
	// An in-flight request (usage_known NULL) and a priced one need no review.
	inFlight := insert(ws, nil, nil)
	insert(ws, &unknown, &zero)
	if r := h.request(http.MethodPut, base+"/budgets",
		map[string]any{"period": "month", "limitMicros": 1000000}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("set budget: %d %s", r.status, r.body)
	}
	if err := budgets.CheckSerialized(ctx, h.pool, ws, bot.Id, h.clock.Now()); err != nil {
		t.Fatalf("unresolved metered usage unexpectedly blocked budget: %v", err)
	}
	var meteredBot apigen.Bot
	h.request(http.MethodGet, base+"/bots/"+bot.Id.String(), nil, owner.AccessToken, nil, false).decode(t, &meteredBot)
	if meteredBot.UnresolvedUsageCount == nil || *meteredBot.UnresolvedUsageCount != 1 {
		t.Fatalf("metered unresolvedUsageCount=%v want=1", meteredBot.UnresolvedUsageCount)
	}

	listPath := base + "/subscription-usage/unresolved"
	settlePath := base + "/subscription-usage/" + stuck.String() + "/reconcile"
	input := apigen.ReconcileSubscriptionUsageRequest{Provider: apigen.OpenaiCompatible, Basis: apigen.OperatorEstimate, InputTokens: 1000}
	for _, tc := range []struct {
		name, token string
		status      int
	}{
		{"unauthenticated", "", http.StatusUnauthorized},
		{"member", member.AccessToken, http.StatusForbidden},
		{"viewer", viewer.AccessToken, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if r := h.request(http.MethodPost, settlePath, input, tc.token, nil, true); r.status != tc.status {
				t.Fatalf("reconcile: %d %s", r.status, r.body)
			}
		})
	}
	crossPath := "/api/workspaces/" + otherWS.Id.String() + "/subscription-usage/" + stuck.String() + "/reconcile"
	if r := h.request(http.MethodPost, crossPath, input, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace reconcile: %d %s", r.status, r.body)
	}
	crossList := h.request(http.MethodGet, "/api/workspaces/"+otherWS.Id.String()+"/subscription-usage/unresolved", nil, owner.AccessToken, nil, false)
	var crossRows []apigen.UnresolvedSubscriptionUsage
	crossList.decode(t, &crossRows)
	if crossList.status != http.StatusOK || len(crossRows) != 0 {
		t.Fatalf("cross-workspace list: %d %s", crossList.status, crossList.body)
	}

	r := h.request(http.MethodGet, listPath, nil, owner.AccessToken, nil, false)
	var rows []apigen.UnresolvedSubscriptionUsage
	r.decode(t, &rows)
	if len(rows) != 1 || rows[0].RequestId != stuck || rows[0].BillingKind != apigen.Metered ||
		rows[0].Provider != "openai-compatible" || rows[0].BotName != "Local" {
		t.Fatalf("unresolved rows: %+v", rows)
	}
	inFlightPath := base + "/subscription-usage/" + inFlight.String() + "/reconcile"
	if r := h.request(http.MethodPost, inFlightPath, input, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("in-flight reconcile: %d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, settlePath, input, owner.AccessToken, nil, true); r.status != http.StatusConflict {
		t.Fatalf("price missing: %d %s", r.status, r.body)
	}
	price := apigen.ModelPriceRequest{Provider: "openai-compatible", Model: "local-model", InputMicrosPerMillion: 3_000_000}
	if r := h.request(http.MethodPut, base+"/model-prices", price, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("set price: %d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, settlePath, input, owner.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("reconcile: %d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, settlePath, input, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("repeat reconciliation: %d %s", r.status, r.body)
	}
	var cost int64
	var known bool
	var internal *int64
	if err := h.pool.QueryRow(ctx, `SELECT cost_micros, usage_known, internal_charge_micros
		FROM usage_records WHERE workspace_id=$1 AND request_id=$2`, ws, stuck).Scan(&cost, &known, &internal); err != nil {
		t.Fatal(err)
	}
	if cost != 3000 || !known || internal != nil {
		t.Fatalf("settled cost=%d known=%t internal=%v", cost, known, internal)
	}
	var action string
	if err := h.pool.QueryRow(ctx, `SELECT action FROM audit_log WHERE workspace_id=$1 AND target_id=$2`, ws, stuck).Scan(&action); err != nil || action != "metered_usage.reconciled" {
		t.Fatalf("audit action=%q err=%v", action, err)
	}
	// The in-flight row is still open, so only settle it to check the budget.
	if _, err := h.pool.Exec(ctx, `UPDATE usage_records SET cost_micros=0, usage_known=true WHERE request_id=$1`, inFlight); err != nil {
		t.Fatal(err)
	}
	if err := budgets.CheckSerialized(ctx, h.pool, ws, bot.Id, h.clock.Now()); err != nil {
		t.Fatalf("budget blocked after reconciliation: %v", err)
	}
	h.request(http.MethodGet, base+"/bots/"+bot.Id.String(), nil, owner.AccessToken, nil, false).decode(t, &meteredBot)
	if meteredBot.UnresolvedUsageCount == nil || *meteredBot.UnresolvedUsageCount != 0 {
		t.Fatalf("metered unresolvedUsageCount after reconcile=%v want=0", meteredBot.UnresolvedUsageCount)
	}
}
