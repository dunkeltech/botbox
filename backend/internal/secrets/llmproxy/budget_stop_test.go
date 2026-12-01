// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

// TestBudgetStopResponse pins the proxy's answer at a budget stop. It stays a
// retryable 429 without x-should-retry: Claude Code then retries silently
// until the worker ends the turn, while x-should-retry: false makes it print
// "not your usage limit" into the chat (ADR-0048).
func TestBudgetStopResponse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		admitErr error
		status   int
		body     string
	}{
		{"budget exceeded", llmproxy.ErrBudgetExceeded, 429, `{"error":{"code":"budget_exceeded","message":"budget exhausted"}}`},
		// A failed turn mark must not turn the denial into a retried 503 or
		// leak the database error.
		{"budget exceeded with failed mark", errors.Join(llmproxy.ErrBudgetExceeded, errors.New("mark turn: password=fixture-db-secret")), 429, `{"error":{"code":"budget_exceeded","message":"budget exhausted"}}`},
		{"wrapped budget exceeded", fmt.Errorf("group limit: %w", llmproxy.ErrBudgetExceeded), 429, `{"error":{"code":"budget_exceeded","message":"budget exhausted"}}`},
		{"budget service unavailable", errors.New("dial tcp: password=fixture-db-secret"), 503, `{"error":{"code":"budget_unavailable","message":"model request is blocked"}}`},
		{"canceled", context.Canceled, 503, `{"error":{"code":"budget_unavailable","message":"model request is blocked"}}`},
	} {
		for _, route := range []struct{ path, auth, authorization string }{
			{"/llm/anthropic/v1/messages", llmproxy.AuthKindClaudeOAuth, "Bearer botbox-placeholder"},
			{"/llm/openai/v1/responses", llmproxy.AuthKindBearer, ""},
		} {
			t.Run(tc.name+" "+route.path, func(t *testing.T) {
				called := false
				handler, err := llmproxy.NewScopedHandler("workspace", "bot", func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
					return &llmproxy.SecretConfig{UpstreamURL: "https://provider.invalid", AuthKind: route.auth, SecretValue: "fixture-outside-key"}, nil
				}, &llmproxy.Options{
					Admit: func(context.Context, string, string, string) (func(llmproxy.Usage) error, error) {
						return nil, tc.admitErr
					},
					Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
						called = true
						return nil, errors.New("provider must not be called")
					})},
				})
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(`{"model":"fixture"}`))
				if route.authorization != "" {
					req.Header.Set("Authorization", route.authorization)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != tc.status || strings.TrimSpace(rec.Body.String()) != tc.body {
					t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
				}
				if called {
					t.Fatal("denied request reached the provider")
				}
				for _, header := range []string{"x-should-retry", "Retry-After", "Set-Cookie"} {
					if rec.Header().Get(header) != "" {
						t.Fatalf("unexpected %s header: %v", header, rec.Header())
					}
				}
			})
		}
	}
}
