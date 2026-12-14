// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/budgets"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/llmendpoints"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
)

const aiGatewayTestToken = "gw-test-token-c41e" //nolint:gosec // synthetic test fixture

func TestAIGatewayFieldsValidationRBACAndTokenStatus(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{turnQueue: &fakeTurnQueue{}})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Gateway", "gateway")
	ws := owner.ActiveWorkspace.Id
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	base := "/api/workspaces/" + ws.String() + "/llm-endpoints"

	var seenKey, seenAuth string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenKey, seenAuth = r.Header.Get("X-Gateway-Key"), r.Header.Get("Authorization")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"anthropic/claude-opus-5-5"},{"id":"openai/gpt-oss-120b"}]}`)
	}))
	t.Cleanup(gateway.Close)

	valid := func(extra map[string]any) map[string]any {
		body := map[string]any{
			"name": "Company gateway", "baseUrl": gateway.URL + "/v1", "apiKey": aiGatewayTestToken,
			"anthropicBaseUrl": gateway.URL + "/v1", "authHeader": "X-Gateway-Key", "openaiResponses": true,
		}
		for k, v := range extra {
			if v == nil {
				delete(body, k)
			} else {
				body[k] = v
			}
		}
		return body
	}
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"anthropic base with credentials", valid(map[string]any{"anthropicBaseUrl": "https://u:p@gw.example/v1"})}, //nolint:gosec // synthetic rejected input
		{"anthropic base with query", valid(map[string]any{"anthropicBaseUrl": "https://gw.example/v1?x=1"})},
		{"gemini base metadata address", valid(map[string]any{"geminiBaseUrl": "http://169.254.169.254/"})},
		{"gemini base ftp", valid(map[string]any{"geminiBaseUrl": "ftp://gw.example"})},
		{"reserved header host", valid(map[string]any{"authHeader": "host"})},
		{"reserved provider header", valid(map[string]any{"authHeader": "anthropic-beta"})},
		{"proxy header", valid(map[string]any{"authHeader": "proxy-authorization"})},
		{"header with newline", valid(map[string]any{"authHeader": "x-key\r\nx-evil"})},
		{"header too long", valid(map[string]any{"authHeader": strings.Repeat("h", 65)})},
		{"subscription without anthropic base", valid(map[string]any{"anthropicBaseUrl": nil, "anthropicSubscriptionHeader": "x-gateway-key"})},
		{"subscription in authorization", valid(map[string]any{"anthropicSubscriptionHeader": "Authorization"})},
		{"subscription in reserved header", valid(map[string]any{"anthropicSubscriptionHeader": "host"})},
		{"subscription header wrong type", valid(map[string]any{"anthropicSubscriptionHeader": true})},
		{"expiry wrong type", valid(map[string]any{"tokenExpiresAt": "tomorrow"})},
		{"responses wrong type", valid(map[string]any{"openaiResponses": "yes"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if res := h.request(http.MethodPost, base, tc.body, owner.AccessToken, nil, true); res.status != http.StatusBadRequest {
				t.Fatalf("status=%d %s, want 400", res.status, res.body)
			}
		})
	}
	for name, token := range map[string]string{"member": member.AccessToken, "viewer": viewer.AccessToken} {
		if res := h.request(http.MethodPost, base, valid(nil), token, nil, true); res.status != http.StatusForbidden {
			t.Fatalf("%s create=%d, want 403", name, res.status)
		}
	}
	if res := h.request(http.MethodPost, base, valid(nil), "", nil, true); res.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create=%d", res.status)
	}

	expires := time.Now().Add(12 * time.Hour).UTC().Truncate(time.Second)
	created := h.request(http.MethodPost, base, valid(map[string]any{"tokenExpiresAt": expires.Format(time.RFC3339), "anthropicSubscriptionHeader": "X-Sub-Key"}), owner.AccessToken, nil, true)
	if created.status != http.StatusCreated {
		t.Fatalf("create=%d %s", created.status, created.body)
	}
	var ep apigen.LLMEndpoint
	created.decode(t, &ep)
	if ep.AuthHeader != "x-gateway-key" || ep.AnthropicBaseUrl == nil || *ep.AnthropicBaseUrl != gateway.URL+"/v1" || !ep.OpenaiResponses ||
		ep.AnthropicSubscriptionHeader == nil || *ep.AnthropicSubscriptionHeader != "x-sub-key" || ep.GeminiBaseUrl != nil || ep.TokenExpiresAt == nil || !ep.TokenExpiresAt.Equal(expires) ||
		ep.TokenStatus != apigen.LLMEndpointTokenStatusValid || !ep.HasApiKey {
		t.Fatalf("created gateway = %+v", ep)
	}
	epPath := base + "/" + ep.Id.String()

	// Model discovery sends the token the way the proxy will.
	models := h.request(http.MethodGet, epPath+"/models", nil, member.AccessToken, nil, false)
	if models.status != http.StatusOK || seenKey != aiGatewayTestToken || seenAuth != "" {
		t.Fatalf("models=%d %s key=%q auth=%q", models.status, models.body, seenKey, seenAuth)
	}

	patch := func(body map[string]any, token string) apiResponse {
		t.Helper()
		return h.request(http.MethodPatch, epPath, body, token, nil, true)
	}
	for name, token := range map[string]string{"member": member.AccessToken, "viewer": viewer.AccessToken} {
		if res := patch(map[string]any{"apiKey": "x"}, token); res.status != http.StatusForbidden {
			t.Fatalf("%s update=%d", name, res.status)
		}
	}
	if res := patch(map[string]any{"tokenExpiresAt": expires.Format(time.RFC3339), "clearTokenExpiresAt": true}, owner.AccessToken); res.status != http.StatusBadRequest {
		t.Fatalf("expiry and clear=%d", res.status)
	}
	if res := patch(map[string]any{"anthropicSubscriptionHeader": "authorization"}, owner.AccessToken); res.status != http.StatusBadRequest {
		t.Fatalf("subscription in authorization=%d %s", res.status, res.body)
	}
	if res := patch(map[string]any{"anthropicBaseUrl": ""}, owner.AccessToken); res.status != http.StatusBadRequest {
		t.Fatalf("subscription without anthropic base=%d %s", res.status, res.body)
	}

	// An expired token shows as expired; a replaced token forgets the old expiry.
	// Each response decodes into a fresh value, so omitted fields read as unset.
	decodeEndpoint := func(res apiResponse) apigen.LLMEndpoint {
		t.Helper()
		var out apigen.LLMEndpoint
		res.decode(t, &out)
		return out
	}
	res := patch(map[string]any{"tokenExpiresAt": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}, owner.AccessToken)
	updated := decodeEndpoint(res)
	if res.status != http.StatusOK || updated.TokenStatus != apigen.LLMEndpointTokenStatusExpired {
		t.Fatalf("expired=%d %+v", res.status, updated)
	}
	res = patch(map[string]any{"apiKey": aiGatewayTestToken + "-new"}, owner.AccessToken)
	updated = decodeEndpoint(res)
	if res.status != http.StatusOK || updated.TokenStatus != apigen.LLMEndpointTokenStatusUnknown || updated.TokenExpiresAt != nil {
		t.Fatalf("replaced token=%d %+v", res.status, updated)
	}
	res = patch(map[string]any{"tokenExpiresAt": time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339)}, owner.AccessToken)
	updated = decodeEndpoint(res)
	if updated.TokenStatus != apigen.LLMEndpointTokenStatusExpiring {
		t.Fatalf("expiring status = %s", updated.TokenStatus)
	}
	// An empty base URL removes a protocol.
	res = patch(map[string]any{"anthropicSubscriptionHeader": "", "anthropicBaseUrl": ""}, owner.AccessToken)
	updated = decodeEndpoint(res)
	if res.status != http.StatusOK || updated.AnthropicBaseUrl != nil || updated.AnthropicSubscriptionHeader != nil {
		t.Fatalf("remove anthropic=%d %+v", res.status, updated)
	}
	res = patch(map[string]any{"clearApiKey": true}, owner.AccessToken)
	updated = decodeEndpoint(res)
	if updated.TokenStatus != apigen.LLMEndpointTokenStatusNone {
		t.Fatalf("cleared token status = %s", updated.TokenStatus)
	}

	// Another workspace cannot see or change the endpoint.
	otherRes := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	var other apigen.WorkspaceSummary
	otherRes.decode(t, &other)
	foreignPath := "/api/workspaces/" + other.Id.String() + "/llm-endpoints/" + ep.Id.String()
	if r := h.request(http.MethodPatch, foreignPath, map[string]any{"authHeader": "x-other"}, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace update=%d", r.status)
	}
	if r := h.request(http.MethodGet, foreignPath+"/models", nil, owner.AccessToken, nil, false); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace models=%d", r.status)
	}

	audit := h.request(http.MethodGet, "/api/workspaces/"+ws.String()+"/audit-logs", nil, owner.AccessToken, nil, false)
	list := h.request(http.MethodGet, base, nil, viewer.AccessToken, nil, false)
	for name, body := range map[string][]byte{"create": created.body, "list": list.body, "audit": audit.body, "models": models.body, "logs": h.logs.Bytes()} {
		if strings.Contains(string(body), aiGatewayTestToken) {
			t.Fatalf("%s leaks the gateway token", name)
		}
	}
}

func TestAIGatewayBotBindingChecksProtocols(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{turnQueue: &fakeTurnQueue{}})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Gateway", "gateway")
	ws := owner.ActiveWorkspace.Id
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	base := "/api/workspaces/" + ws.String()

	createEndpoint := func(wsPath string, body map[string]any) apigen.LLMEndpoint {
		t.Helper()
		res := h.request(http.MethodPost, wsPath+"/llm-endpoints", body, owner.AccessToken, nil, true)
		if res.status != http.StatusCreated {
			t.Fatalf("create endpoint=%d %s", res.status, res.body)
		}
		var ep apigen.LLMEndpoint
		res.decode(t, &ep)
		return ep
	}
	chatOnly := createEndpoint(base, map[string]any{"name": "Chat only", "baseUrl": "https://gw.example/v1"})
	gateway := createEndpoint(base, map[string]any{
		"name": "Gateway", "baseUrl": "https://gw.example/v1", "anthropicBaseUrl": "https://gw.example/v1",
		"geminiBaseUrl": "https://gw.example/gemini", "openaiResponses": true, "apiKey": aiGatewayTestToken, "authHeader": "x-gateway-key",
	})
	otherRes := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	var other apigen.WorkspaceSummary
	otherRes.decode(t, &other)
	foreign := createEndpoint("/api/workspaces/"+other.Id.String(), map[string]any{"name": "Foreign", "baseUrl": "https://gw.example/v1", "anthropicBaseUrl": "https://gw.example/v1"})

	bot := func(provider, model string, extra map[string]any) map[string]any {
		body := map[string]any{"name": "Bot", "avatarSeed": "bot", "llmMode": "cli", "llmProvider": provider, "llmModel": model}
		for k, v := range extra {
			body[k] = v
		}
		return body
	}
	for _, tc := range []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{"claude on chat-only endpoint", bot("anthropic", "anthropic/claude-opus-5-5", map[string]any{"llmEndpointId": chatOnly.Id.String()}), http.StatusBadRequest, "llm_endpoint.protocol_unsupported"},
		{"codex on chat-only endpoint", bot("openai", "openai/gpt-oss-120b", map[string]any{"llmEndpointId": chatOnly.Id.String()}), http.StatusBadRequest, "llm_endpoint.protocol_unsupported"},
		{"agy on chat-only endpoint", bot("google", "google/gemini-4-neon", map[string]any{"llmEndpointId": chatOnly.Id.String()}), http.StatusBadRequest, "llm_endpoint.protocol_unsupported"},
		{"agy over acp", bot("google-acp", "gemini-3.8-flash", map[string]any{"llmEndpointId": gateway.Id.String()}), http.StatusBadRequest, "validation_error"},
		{"openrouter", bot("openrouter", "openrouter/auto", map[string]any{"llmEndpointId": gateway.Id.String()}), http.StatusBadRequest, "validation_error"},
		{"cross-workspace gateway", bot("anthropic", "anthropic/claude-opus-5-5", map[string]any{"llmEndpointId": foreign.Id.String()}), http.StatusNotFound, "llm_endpoint.not_found"},
		{"unknown gateway", bot("anthropic", "anthropic/claude-opus-5-5", map[string]any{"llmEndpointId": uuid.NewString()}), http.StatusNotFound, "llm_endpoint.not_found"},
		{"context window on claude", bot("anthropic", "anthropic/claude-opus-5-5", map[string]any{"llmEndpointId": gateway.Id.String(), "llmContextWindow": 65536}), http.StatusBadRequest, "validation_error"},
		{"clear on create", bot("anthropic", "anthropic/claude-opus-5-5", map[string]any{"clearLlmEndpoint": true}), http.StatusBadRequest, "validation_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := h.request(http.MethodPost, base+"/bots", tc.body, member.AccessToken, nil, true)
			if res.status != tc.status || res.errorCode(t) != tc.code {
				t.Fatalf("status=%d %s, want %d %s", res.status, res.body, tc.status, tc.code)
			}
		})
	}

	created := map[string]apigen.Bot{}
	for _, b := range []struct{ provider, model string }{
		{"anthropic", "anthropic/claude-opus-5-5"}, {"openai", "openai/gpt-oss-120b"}, {"google", "google/gemini-4-neon"},
	} {
		res := h.request(http.MethodPost, base+"/bots", bot(b.provider, b.model, map[string]any{"llmEndpointId": gateway.Id.String()}), member.AccessToken, nil, true)
		if res.status != http.StatusCreated {
			t.Fatalf("%s bot=%d %s", b.provider, res.status, res.body)
		}
		var out apigen.Bot
		res.decode(t, &out)
		if out.LlmEndpointId == nil || *out.LlmEndpointId != gateway.Id || out.LlmContextWindow != nil {
			t.Fatalf("%s bot = %+v", b.provider, out)
		}
		created[b.provider] = out
	}

	// The gateway must keep serving the protocols of its bots.
	gwPath := base + "/llm-endpoints/" + gateway.Id.String()
	for name, body := range map[string]map[string]any{
		"drop anthropic": {"anthropicBaseUrl": ""},
		"drop gemini":    {"geminiBaseUrl": ""},
		"drop responses": {"openaiResponses": false},
	} {
		if res := h.request(http.MethodPatch, gwPath, body, owner.AccessToken, nil, true); res.status != http.StatusConflict || res.errorCode(t) != "llm_endpoint.in_use" {
			t.Fatalf("%s=%d %s", name, res.status, res.body)
		}
	}
	if res := h.request(http.MethodDelete, gwPath, nil, owner.AccessToken, nil, true); res.status != http.StatusConflict {
		t.Fatalf("delete used gateway=%d", res.status)
	}

	claudePath := base + "/bots/" + created["anthropic"].Id.String()
	if res := h.request(http.MethodPatch, claudePath, map[string]any{"clearLlmEndpoint": true, "llmEndpointId": gateway.Id.String()}, member.AccessToken, nil, true); res.status != http.StatusBadRequest {
		t.Fatalf("clear and bind=%d", res.status)
	}
	if res := h.request(http.MethodPatch, claudePath, map[string]any{"llmEndpointId": foreign.Id.String()}, member.AccessToken, nil, true); res.status != http.StatusNotFound {
		t.Fatalf("cross-workspace rebind=%d", res.status)
	}
	// A model change keeps the gateway.
	decodeBot := func(res apiResponse) apigen.Bot {
		t.Helper()
		var out apigen.Bot
		res.decode(t, &out)
		return out
	}
	res := h.request(http.MethodPatch, claudePath, map[string]any{"llmModel": "anthropic/claude-sonnet-5-5"}, member.AccessToken, nil, true)
	updated := decodeBot(res)
	if res.status != http.StatusOK || updated.LlmEndpointId == nil {
		t.Fatalf("model change=%d %+v", res.status, updated)
	}
	res = h.request(http.MethodPatch, claudePath, map[string]any{"clearLlmEndpoint": true}, member.AccessToken, nil, true)
	updated = decodeBot(res)
	if res.status != http.StatusOK || updated.LlmEndpointId != nil {
		t.Fatalf("clear=%d %+v", res.status, updated)
	}
	// Switching to a provider without gateway support drops the binding.
	codexPath := base + "/bots/" + created["openai"].Id.String()
	res = h.request(http.MethodPatch, codexPath, map[string]any{"llmProvider": "openrouter", "llmModel": "openrouter/auto"}, member.AccessToken, nil, true)
	updated = decodeBot(res)
	if res.status != http.StatusOK || updated.LlmEndpointId != nil {
		t.Fatalf("switch to openrouter=%d %+v", res.status, updated)
	}

	// Pi bots cannot drop their endpoint.
	piRes := h.request(http.MethodPost, base+"/bots", bot("openai-compatible", "zai-org/GLM-5.3", map[string]any{"llmEndpointId": chatOnly.Id.String()}), member.AccessToken, nil, true)
	var pi apigen.Bot
	piRes.decode(t, &pi)
	if r := h.request(http.MethodPatch, base+"/bots/"+pi.Id.String(), map[string]any{"clearLlmEndpoint": true}, member.AccessToken, nil, true); r.status != http.StatusBadRequest {
		t.Fatalf("pi clear=%d", r.status)
	}
	// Only agy remains on the gateway; it may now drop the Anthropic protocol.
	if r := h.request(http.MethodPatch, gwPath, map[string]any{"anthropicBaseUrl": ""}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("drop unused protocol=%d %s", r.status, r.body)
	}
}

func TestAIGatewayProxyRoutesClaudeCodeWithGatewayToken(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Gateway", "gateway")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()

	var mu sync.Mutex
	var seen []*http.Request
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Clone(r.Context()))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"type":"message","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":30,"output_tokens":7}}`)
	}))
	t.Cleanup(gateway.Close)

	epRes := h.request(http.MethodPost, base+"/llm-endpoints", map[string]any{
		"name": "Gateway", "baseUrl": gateway.URL + "/v1", "anthropicBaseUrl": gateway.URL + "/v1",
		"apiKey": aiGatewayTestToken, "authHeader": "x-gateway-key",
	}, owner.AccessToken, nil, true)
	var ep apigen.LLMEndpoint
	epRes.decode(t, &ep)
	botRes := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Claude", "avatarSeed": "claude", "llmMode": "cli", "llmProvider": "anthropic",
		"llmModel": "anthropic/claude-opus-5-5", "llmEndpointId": ep.Id.String(),
	}, owner.AccessToken, nil, true)
	if botRes.status != http.StatusCreated {
		t.Fatalf("bot=%d %s", botRes.status, botRes.body)
	}
	var bot apigen.Bot
	botRes.decode(t, &bot)

	proxy, err := llmproxy.NewScopedHandler(ws.String(), bot.Id.String(), secrets.CLIProviderResolver(h.queries, h.keyRing, ws, bot.Id), &llmproxy.Options{
		Admit:          budgets.ProxyAdmission(h.pool, ws, bot.Id, h.clock.Now),
		EndpointClient: llmendpoints.NewHTTPClient(nil, nil, 0, 5*time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func(model string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/llm/anthropic/v1/messages", strings.NewReader(`{"model":"`+model+`","max_tokens":16,"messages":[]}`))
		req.Header.Set("X-Api-Key", "botbox-placeholder")
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), aiGatewayTestToken) {
			t.Fatal("gateway token echoed to the sandbox")
		}
		return rec
	}

	// Under a monetary budget the gateway model needs a price, as on vendor routes.
	if r := h.request(http.MethodPut, base+"/budgets", map[string]any{"botId": bot.Id, "period": "day", "limitMicros": 1_000_000}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("budget=%d %s", r.status, r.body)
	}
	if rec := call("anthropic/claude-opus-5-5"); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "model_price_required") {
		t.Fatalf("unpriced=%d %s", rec.Code, rec.Body.String())
	}
	setEnvironmentModelPrice(t, h, base, owner.AccessToken, "anthropic", "anthropic/claude-opus-5-5")
	if rec := call("anthropic/claude-opus-5-5"); rec.Code != http.StatusOK {
		t.Fatalf("priced=%d %s", rec.Code, rec.Body.String())
	}
	// Another gateway model without a price stays blocked.
	if rec := call("anthropic/claude-mythos-5-2"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("other model=%d", rec.Code)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0].URL.Path != "/v1/v1/messages" || seen[0].Header.Get("X-Gateway-Key") != aiGatewayTestToken ||
		seen[0].Header.Get("X-Api-Key") != "" || seen[0].Header.Get("Authorization") != "" {
		t.Fatalf("gateway requests = %d %+v", len(seen), seen)
	}
	var provider string
	var input, output int64
	if err := h.pool.QueryRow(context.Background(), `SELECT provider, input_tokens, output_tokens FROM usage_records
		WHERE workspace_id=$1 AND bot_id=$2 AND usage_known`, ws, bot.Id).Scan(&provider, &input, &output); err != nil {
		t.Fatal(err)
	}
	if provider != "anthropic" || input != 30 || output != 7 {
		t.Fatalf("usage provider=%q input=%d output=%d", provider, input, output)
	}
}
