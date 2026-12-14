// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

const (
	gatewayToken      = "gw-token-fixture-7f3a"
	subscriptionToken = "sk-ant-oat-fixture-9c1d" //nolint:gosec // synthetic test fixture
	anthropicBody     = `{"model":"anthropic/claude-opus-5-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
)

// gatewayFixture records every request and answers like an AI gateway that
// serves Anthropic, OpenAI and Gemini protocols under one host.
type gatewayFixture struct {
	srv    *httptest.Server
	mu     sync.Mutex
	seen   []*http.Request
	status int
}

func newGatewayFixture(t *testing.T) *gatewayFixture {
	t.Helper()
	f := &gatewayFixture{status: http.StatusOK}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, r.Clone(r.Context()))
		status := f.status
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if status != http.StatusOK {
			// Gateways often echo the presented credential in their errors.
			w.WriteHeader(status)
			//nolint:gosec // test fixture echoes headers on purpose to prove the proxy hides them
			_, _ = fmt.Fprintf(w, `{"error":"invalid key %s %s"}`, r.Header.Get("x-gateway-key"), r.Header.Get("Authorization"))
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/messages"):
			_, _ = fmt.Fprint(w, `{"type":"message","content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":3,"output_tokens":2}}`)
		case strings.HasSuffix(r.URL.Path, "/responses"):
			_, _ = fmt.Fprint(w, `{"object":"response","output":[],"usage":{"input_tokens":3,"output_tokens":2}}`)
		default:
			_, _ = fmt.Fprint(w, `{"candidates":[],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *gatewayFixture) requests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*http.Request(nil), f.seen...)
}

type gatewayOptions struct {
	now            time.Time
	endpointClient *http.Client
}

func gatewayHandler(t *testing.T, cfg *llmproxy.SecretConfig, opt gatewayOptions) http.Handler {
	t.Helper()
	client := opt.endpointClient
	if client == nil {
		client = endpointClient()
	}
	now := opt.now
	if now.IsZero() {
		now = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	}
	handler, err := llmproxy.NewScopedHandler("workspace", "bot", func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
		copied := *cfg
		return &copied, nil
	}, &llmproxy.Options{
		Admit: func(context.Context, string, string, string) (func(llmproxy.Usage) error, error) {
			return func(llmproxy.Usage) error { return nil }, nil
		},
		EndpointClient: client,
		Now:            func() time.Time { return now },
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("public client used for a gateway request")
			return nil, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func assertNoSecret(t *testing.T, body string) {
	t.Helper()
	for _, secret := range []string{gatewayToken, subscriptionToken} {
		if strings.Contains(body, secret) {
			t.Fatalf("response leaks a credential: %s", body)
		}
	}
}

func TestGatewayRoutesEachProtocolWithItsToken(t *testing.T) {
	for _, tc := range []struct {
		name, provider, base, path, body, header, wantPath, wantHeader, wantValue string
		sandbox                                                                   map[string]string
	}{
		{
			name: "claude code with custom header", provider: "anthropic", base: "/v1", path: "/llm/anthropic/v1/messages",
			body: anthropicBody, header: "x-gateway-key", wantPath: "/v1/v1/messages", wantHeader: "X-Gateway-Key", wantValue: gatewayToken,
			sandbox: map[string]string{"X-Api-Key": "botbox-placeholder", "Anthropic-Version": "2023-06-01"},
		},
		{
			name: "claude code with bearer", provider: "anthropic", base: "", path: "/llm/anthropic/v1/messages",
			body: anthropicBody, header: "authorization", wantPath: "/v1/messages", wantHeader: "Authorization", wantValue: "Bearer " + gatewayToken,
			sandbox: map[string]string{"X-Api-Key": "botbox-placeholder"},
		},
		{
			name: "codex responses", provider: "openai", base: "/v1", path: "/llm/openai/v1/responses",
			body: `{"model":"openai/gpt-oss-120b","input":"hi"}`, header: "authorization", wantPath: "/v1/responses", wantHeader: "Authorization", wantValue: "Bearer " + gatewayToken,
			sandbox: map[string]string{"Authorization": "Bearer botbox-placeholder"},
		},
		{
			name: "agy gemini", provider: "google", base: "/gemini", path: "/llm/google/v1beta/models/gemini-4-neon:generateContent?key=botbox-placeholder",
			body: `{"contents":[]}`, header: "x-gateway-key", wantPath: "/gemini/v1beta/models/gemini-4-neon:generateContent", wantHeader: "X-Gateway-Key", wantValue: gatewayToken,
			sandbox: map[string]string{"X-Goog-Api-Key": "botbox-placeholder"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGatewayFixture(t)
			handler := gatewayHandler(t, &llmproxy.SecretConfig{
				UpstreamURL: f.srv.URL + tc.base, Gateway: true, AuthHeader: tc.header,
				AuthKind: llmproxy.AuthKindGatewayToken, SecretValue: gatewayToken,
			}, gatewayOptions{})
			rec := postEndpoint(handler, http.MethodPost, tc.path, tc.body, tc.sandbox)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			seen := f.requests()
			if len(seen) != 1 {
				t.Fatalf("upstream requests = %d", len(seen))
			}
			got := seen[0]
			if got.URL.Path != tc.wantPath || got.URL.Query().Has("key") {
				t.Fatalf("upstream path=%s query=%s", got.URL.Path, got.URL.RawQuery)
			}
			if got.Header.Get(tc.wantHeader) != tc.wantValue {
				t.Fatalf("%s = %q", tc.wantHeader, got.Header.Get(tc.wantHeader))
			}
			// The sandbox placeholders never reach the gateway, and a custom
			// header leaves Authorization empty.
			for _, h := range []string{"X-Api-Key", "X-Goog-Api-Key", "X-Botbox-Bot-Id"} {
				if got.Header.Get(h) != "" {
					t.Fatalf("sandbox header %s forwarded", h)
				}
			}
			if tc.header != "authorization" && got.Header.Get("Authorization") != "" {
				t.Fatalf("authorization forwarded: %q", got.Header.Get("Authorization"))
			}
			assertNoSecret(t, rec.Body.String())
		})
	}
}

func TestGatewayRefusesRequestsBeforeTheUpstream(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	base := func(f *gatewayFixture) llmproxy.SecretConfig {
		return llmproxy.SecretConfig{UpstreamURL: f.srv.URL, Gateway: true, AuthHeader: "x-gateway-key", AuthKind: llmproxy.AuthKindGatewayToken, SecretValue: gatewayToken}
	}
	for _, tc := range []struct {
		name         string
		method, path string
		body         string
		mutate       func(*llmproxy.SecretConfig)
		noClient     bool
		wantStatus   int
		wantCode     string
	}{
		{name: "model listing", method: http.MethodGet, path: "/llm/anthropic/v1/models", wantStatus: http.StatusForbidden, wantCode: "forbidden"},
		{name: "vendor admin api", method: http.MethodPost, path: "/llm/anthropic/v1/organizations/usage", body: anthropicBody, wantStatus: http.StatusForbidden, wantCode: "forbidden"},
		{name: "openai files", method: http.MethodPost, path: "/llm/openai/v1/files", body: `{"model":"m"}`, wantStatus: http.StatusForbidden, wantCode: "forbidden"},
		{name: "expired token", method: http.MethodPost, path: "/llm/anthropic/v1/messages", body: anthropicBody,
			mutate: func(c *llmproxy.SecretConfig) { c.TokenExpiresAt = now }, wantStatus: http.StatusUnauthorized, wantCode: "llm_endpoint.token_expired"},
		{name: "no endpoint client", method: http.MethodPost, path: "/llm/anthropic/v1/messages", body: anthropicBody, noClient: true, wantStatus: http.StatusForbidden, wantCode: "forbidden"},
		{name: "token kind without token", method: http.MethodPost, path: "/llm/anthropic/v1/messages", body: anthropicBody,
			mutate: func(c *llmproxy.SecretConfig) { c.SecretValue = "" }, wantStatus: http.StatusForbidden, wantCode: "forbidden"},
		{name: "vendor key kind on a gateway", method: http.MethodPost, path: "/llm/anthropic/v1/messages", body: anthropicBody,
			mutate: func(c *llmproxy.SecretConfig) { c.AuthKind = llmproxy.AuthKindAnthropicKey }, wantStatus: http.StatusForbidden, wantCode: "forbidden"},
		{name: "gateway token outside a gateway", method: http.MethodPost, path: "/llm/anthropic/v1/messages", body: anthropicBody,
			mutate: func(c *llmproxy.SecretConfig) { c.Gateway = false }, wantStatus: http.StatusBadGateway, wantCode: "upstream_error"},
		{name: "subscription with authorization header", method: http.MethodPost, path: "/llm/anthropic/v1/messages", body: anthropicBody,
			mutate: func(c *llmproxy.SecretConfig) {
				c.AuthKind, c.SecretValue, c.GatewayToken, c.AuthHeader = llmproxy.AuthKindClaudeOAuth, subscriptionToken, gatewayToken, "authorization"
			}, wantStatus: http.StatusForbidden, wantCode: "forbidden"},
		{name: "subscription without gateway token", method: http.MethodPost, path: "/llm/anthropic/v1/messages", body: anthropicBody,
			mutate: func(c *llmproxy.SecretConfig) {
				c.AuthKind, c.SecretValue, c.GatewayToken = llmproxy.AuthKindClaudeOAuth, subscriptionToken, ""
			}, wantStatus: http.StatusForbidden, wantCode: "forbidden"},
		{name: "subscription on the openai route", method: http.MethodPost, path: "/llm/openai/v1/responses", body: `{"model":"m"}`,
			mutate: func(c *llmproxy.SecretConfig) {
				c.AuthKind, c.SecretValue, c.GatewayToken = llmproxy.AuthKindClaudeOAuth, subscriptionToken, gatewayToken
			}, wantStatus: http.StatusForbidden, wantCode: "forbidden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGatewayFixture(t)
			cfg := base(f)
			if tc.mutate != nil {
				tc.mutate(&cfg)
			}
			opts := gatewayOptions{now: now}
			var handler http.Handler
			if tc.noClient {
				h, err := llmproxy.NewScopedHandler("workspace", "bot", func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
					copied := cfg
					return &copied, nil
				}, &llmproxy.Options{Now: func() time.Time { return now }})
				if err != nil {
					t.Fatal(err)
				}
				handler = h
			} else {
				handler = gatewayHandler(t, &cfg, opts)
			}
			rec := postEndpoint(handler, tc.method, tc.path, tc.body, map[string]string{"X-Api-Key": "botbox-placeholder"})
			if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), `"code":"`+tc.wantCode+`"`) {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			if n := len(f.requests()); n != 0 {
				t.Fatalf("refused request reached the gateway %d times", n)
			}
			assertNoSecret(t, rec.Body.String())
		})
	}
}

func TestGatewayAcceptsTokenBeforeItsExpiry(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	f := newGatewayFixture(t)
	handler := gatewayHandler(t, &llmproxy.SecretConfig{
		UpstreamURL: f.srv.URL, Gateway: true, AuthHeader: "x-gateway-key", AuthKind: llmproxy.AuthKindGatewayToken,
		SecretValue: gatewayToken, TokenExpiresAt: now.Add(time.Second),
	}, gatewayOptions{now: now})
	rec := postEndpoint(handler, http.MethodPost, "/llm/anthropic/v1/messages", anthropicBody, map[string]string{"X-Api-Key": "botbox-placeholder"})
	if rec.Code != http.StatusOK || len(f.requests()) != 1 {
		t.Fatalf("status=%d requests=%d", rec.Code, len(f.requests()))
	}
}

func TestGatewayRejectionHidesUpstreamBody(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f := newGatewayFixture(t)
			f.status = status
			handler := gatewayHandler(t, &llmproxy.SecretConfig{
				UpstreamURL: f.srv.URL, Gateway: true, AuthHeader: "x-gateway-key", AuthKind: llmproxy.AuthKindGatewayToken, SecretValue: gatewayToken,
			}, gatewayOptions{})
			rec := postEndpoint(handler, http.MethodPost, "/llm/anthropic/v1/messages", anthropicBody, map[string]string{"X-Api-Key": "botbox-placeholder"})
			if rec.Code != status || !strings.Contains(rec.Body.String(), `"code":"llm_endpoint.token_rejected"`) {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			assertNoSecret(t, rec.Body.String())
		})
	}
}

func TestGatewayPassesClaudeSubscriptionWithGatewayToken(t *testing.T) {
	f := newGatewayFixture(t)
	handler := gatewayHandler(t, &llmproxy.SecretConfig{
		UpstreamURL: f.srv.URL + "/v1", Gateway: true, AuthHeader: "x-gateway-key",
		AuthKind: llmproxy.AuthKindClaudeOAuth, SecretValue: subscriptionToken, GatewayToken: gatewayToken,
	}, gatewayOptions{})
	rec := postEndpoint(handler, http.MethodPost, "/llm/anthropic/v1/messages",
		`{"model":"claude-opus-5-5","max_tokens":16,"messages":[]}`,
		map[string]string{"Authorization": "Bearer botbox-placeholder", "X-Gateway-Key": "sandbox-chosen-key"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	seen := f.requests()
	if len(seen) != 1 {
		t.Fatalf("upstream requests = %d", len(seen))
	}
	got := seen[0]
	if got.Header.Get("Authorization") != "Bearer "+subscriptionToken || got.Header.Get("X-Gateway-Key") != gatewayToken {
		t.Fatalf("authorization=%q gateway=%q", got.Header.Get("Authorization"), got.Header.Get("X-Gateway-Key"))
	}
	if !strings.Contains(got.Header.Get("Anthropic-Beta"), "oauth-2025-04-20") {
		t.Fatalf("anthropic-beta = %q", got.Header.Get("Anthropic-Beta"))
	}
	assertNoSecret(t, rec.Body.String())
}

func TestGatewaySubscriptionNeedsTheMatchingPlaceholder(t *testing.T) {
	f := newGatewayFixture(t)
	handler := gatewayHandler(t, &llmproxy.SecretConfig{
		UpstreamURL: f.srv.URL, Gateway: true, AuthHeader: "x-gateway-key",
		AuthKind: llmproxy.AuthKindClaudeOAuth, SecretValue: subscriptionToken, GatewayToken: gatewayToken,
	}, gatewayOptions{})
	// A CLI started in API key mode must not switch to subscription billing.
	rec := postEndpoint(handler, http.MethodPost, "/llm/anthropic/v1/messages", anthropicBody, map[string]string{"X-Api-Key": "botbox-placeholder"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "auth_mode_changed") || len(f.requests()) != 0 {
		t.Fatalf("status=%d body=%s requests=%d", rec.Code, rec.Body.String(), len(f.requests()))
	}
}

func TestGatewayMarksSubscriptionBilling(t *testing.T) {
	f := newGatewayFixture(t)
	var subscription []bool
	handler, err := llmproxy.NewScopedHandler("workspace", "bot", func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
		return &llmproxy.SecretConfig{
			UpstreamURL: f.srv.URL, Gateway: true, AuthHeader: "x-gateway-key",
			AuthKind: llmproxy.AuthKindClaudeOAuth, SecretValue: subscriptionToken, GatewayToken: gatewayToken,
		}, nil
	}, &llmproxy.Options{
		EndpointClient: endpointClient(),
		Admit: func(ctx context.Context, _, _, _ string) (func(llmproxy.Usage) error, error) {
			subscription = append(subscription, llmproxy.SubscriptionRequest(ctx))
			return func(llmproxy.Usage) error { return nil }, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := postEndpoint(handler, http.MethodPost, "/llm/anthropic/v1/messages", anthropicBody, map[string]string{"Authorization": "Bearer botbox-placeholder"})
	if rec.Code != http.StatusOK || len(subscription) != 1 || !subscription[0] {
		t.Fatalf("status=%d subscription=%v", rec.Code, subscription)
	}
}

func TestGatewayAuthMode(t *testing.T) {
	resolve := func(kind string) llmproxy.SecretResolver {
		return func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
			return &llmproxy.SecretConfig{Gateway: true, AuthKind: kind, SecretValue: "v"}, nil
		}
	}
	for kind, want := range map[string]string{llmproxy.AuthKindGatewayToken: "api_key", llmproxy.AuthKindClaudeOAuth: "oauth"} {
		got, err := llmproxy.AuthMode(context.Background(), resolve(kind), "bot", llmproxy.ProviderAnthropic)
		if err != nil || got != want {
			t.Fatalf("%s: mode=%q err=%v", kind, got, err)
		}
	}
}
