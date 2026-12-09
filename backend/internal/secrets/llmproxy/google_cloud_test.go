// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/contextprofile"
	"github.com/dunkeltech/botbox/backend/internal/guardrails"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

func TestGoogleCloudProxyEnforcesProjectBillingGuardrailsAndNoTokenEcho(t *testing.T) {
	t.Parallel()

	sa, _ := testServiceAccount(t, "kid-gc-proxy")
	const realAccessToken = "ya29.real-service-account-bearer-secret" //nolint:gosec // synthetic test token
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": realAccessToken,
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer tokenSrv.Close()

	const validPath = "/v1/projects/fixture-gcp-project/locations/global/publishers/google/models/gemini-4-carbon:streamGenerateContent?alt=sse"
	const nonStreamPath = "/v1/projects/fixture-gcp-project/locations/global/publishers/google/models/gemini-4-carbon:generateContent"
	const reqBody = `{"contents":[{"role":"user","parts":[{"text":"prompt"}]}],"generationConfig":{"candidateCount":1}}`
	const sseFirst = `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"private "}]}}]}` + "\r\n\r\n"
	const sseSecond = `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"message"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":9,"thoughtsTokenCount":11,"cachedContentTokenCount":80}}` + "\r\n\r\n"

	for _, tc := range []struct {
		name         string
		host         string
		method       string
		target       string
		auth         string
		body         string
		action       string
		budgetErr    error
		upstreamCode int
		upstreamType string
		upstreamBody string
		wantStatus   int
		wantCalls    int
	}{
		{name: "stream pass", target: validPath, wantStatus: 200, wantCalls: 1},
		{name: "nonstream pass", target: nonStreamPath, wantStatus: 200, wantCalls: 1, upstreamType: "application/json", upstreamBody: `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2}}`},
		{name: "redact across sse frames", target: validPath, action: guardrails.ActionRedact, wantStatus: 200, wantCalls: 1},
		{name: "block across sse frames", target: validPath, action: guardrails.ActionBlock, wantStatus: 200, wantCalls: 1},
		{name: "blocked input", target: validPath, action: guardrails.ActionBlock, body: strings.Replace(reqBody, "prompt", "private message", 1), wantStatus: 403},
		{name: "project mismatch rejected", target: "/v1/projects/other-gcp-project/locations/global/publishers/google/models/gemini-4-carbon:streamGenerateContent?alt=sse", wantStatus: 403},
		{name: "anthropic rawPredict probe rejected", target: "/v1/projects/fixture-gcp-project/locations/global/publishers/anthropic/models/claude-opus-5-5@default:rawPredict", wantStatus: 403},
		{name: "wrong host rejected", host: "generativelanguage.googleapis.com", target: validPath, wantStatus: 403},
		{name: "missing placeholder rejected", target: validPath, auth: "Bearer wrong-token", wantStatus: 403},
		{name: "bad candidate count", target: validPath, body: strings.Replace(reqBody, `"candidateCount":1`, `"candidateCount":2`, 1), wantStatus: 400},
		{name: "token in request body rejected", target: validPath, body: strings.Replace(reqBody, "prompt", realAccessToken, 1), wantStatus: 400},
		{name: "budget exceeded", target: validPath, budgetErr: llmproxy.ErrBudgetExceeded, wantStatus: 429},
		{name: "model price required", target: validPath, budgetErr: llmproxy.ErrModelPriceRequired, wantStatus: 503},
		{name: "json upstream token echo rejected", target: nonStreamPath, wantStatus: 502, upstreamType: "application/json", upstreamBody: `{"candidates":[{"content":{"role":"model","parts":[{"text":"` + realAccessToken + `"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2}}`, wantCalls: 1},
		{name: "upstream 403 sanitized", target: validPath, upstreamCode: http.StatusForbidden, upstreamType: "application/json", upstreamBody: `{"error":"` + realAccessToken + `"}`, wantStatus: 403, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var policyRules []guardrails.CustomRule
			if tc.action != "" {
				policyRules = []guardrails.CustomRule{{
					Slug: "fixture", Enabled: true, Direction: guardrails.DirectionBoth,
					MatchMode: guardrails.MatchModeKeywords, Pattern: "private message",
					Action: tc.action, ReplacementToken: "[REDACTED]",
				}}
			}
			policy := guardrails.CompilePolicy(guardrails.Policy{Enabled: true}, policyRules, nil)
			enforce := &fakeGuardrailEnforcer{
				inputFn: func(_ context.Context, _, _, _ string, data []byte) (llmproxy.GuardrailInputDecision, error) {
					result, next, err := policy.EvaluateJSON(guardrails.DirectionInput, data)
					return llmproxy.GuardrailInputDecision{Action: result.Action, Body: next}, err
				},
				outputFn: func(_ context.Context, _, _, _ string, data []byte) (llmproxy.GuardrailOutputDecision, error) {
					result, next, err := policy.EvaluateJSON(guardrails.DirectionOutput, data)
					return llmproxy.GuardrailOutputDecision{Action: result.Action, Body: next}, err
				},
				sseFn: func(_ context.Context, provider, _, _ string, dst io.Writer) io.WriteCloser {
					return guardrails.NewSSEFilter(policy, provider, dst, nil)
				},
			}
			var settled []llmproxy.Usage
			exchanger := llmproxy.NewGoogleCloudTokenExchangerForTest(tokenSrv.URL, tokenSrv.Client(), time.Now)
			proxy := llmproxy.NewGoogleCloudProxy(
				"bot-gc",
				func(_ context.Context, botID, provider string) (*llmproxy.SecretConfig, error) {
					if botID != "bot-gc" || provider != llmproxy.ProviderGoogleCloud {
						return nil, llmproxy.ErrSecretNotFound
					}
					return &llmproxy.SecretConfig{
						UpstreamURL: "https://aiplatform.googleapis.com",
						AuthKind:    llmproxy.AuthKindGoogleCloudSA,
						SecretValue: sa,
					}, nil
				},
				exchanger,
				func(context.Context) (string, bool, error) {
					return "fixture-gcp-project", true, nil
				},
				llmproxy.Options{
					Guardrails: enforce,
					Admit: func(ctx context.Context, provider, model, _ string) (func(llmproxy.Usage) error, error) {
						if llmproxy.SubscriptionRequest(ctx) {
							t.Fatal("google-cloud must be billed as metered pay-per-use, not subscription")
						}
						if provider != llmproxy.ProviderGoogle || model != "gemini-4-carbon" {
							t.Fatalf("unexpected admit identity: %s / %s", provider, model)
						}
						if profile, _, ok := llmproxy.RequestContextProfile(ctx); !ok || profile.Protocol != contextprofile.ProtocolGemini {
							t.Fatalf("Vertex request admitted without a Gemini profile: %+v", profile)
						}
						if tc.budgetErr != nil {
							return nil, tc.budgetErr
						}
						return func(u llmproxy.Usage) error {
							settled = append(settled, u)
							return nil
						}, nil
					},
				},
			)
			calls := 0
			upstream := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("Authorization") != "Bearer "+realAccessToken ||
					r.Header.Get("X-Goog-User-Project") != "fixture-gcp-project" {
					t.Fatalf("upstream headers missing injected auth/project: %v", r.Header)
				}
				code := tc.upstreamCode
				if code == 0 {
					code = http.StatusOK
				}
				ct := tc.upstreamType
				if ct == "" {
					ct = "text/event-stream"
				}
				body := tc.upstreamBody
				if body == "" {
					body = sseFirst + sseSecond
				}
				return &http.Response{
					StatusCode: code,
					Header:     http.Header{"Content-Type": {ct}, "Set-Cookie": {realAccessToken}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			})
			host := tc.host
			if host == "" {
				host = "aiplatform.googleapis.com"
			}
			method := tc.method
			if method == "" {
				method = http.MethodPost
			}
			auth := tc.auth
			if auth == "" {
				auth = "Bearer " + llmproxy.GoogleCloudPlaceholderToken
			}
			body := tc.body
			if body == "" {
				body = reqBody
			}
			req := httptest.NewRequest(method, tc.target, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", auth)
			req.Header.Set("X-Goog-User-Project", "spoofed-project")
			rec := httptest.NewRecorder()
			proxy.ServeInspected(rec, req, host, upstream)

			if rec.Code != tc.wantStatus || calls != tc.wantCalls {
				t.Fatalf("status=%d calls=%d, want %d and %d (body=%s)", rec.Code, calls, tc.wantStatus, tc.wantCalls, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), realAccessToken) || rec.Header().Get("Set-Cookie") != "" {
				t.Fatal("real access token leaked in response")
			}
			if tc.name == "redact across sse frames" && (!strings.Contains(rec.Body.String(), "[REDACTED]") || strings.Contains(rec.Body.String(), "private ")) {
				t.Fatalf("expected redacted SSE output, got %q", rec.Body.String())
			}
			if tc.name == "block across sse frames" {
				if !strings.Contains(rec.Body.String(), `"finishReason":"SAFETY"`) {
					t.Fatalf("expected SAFETY stop frame on blocked SSE, got %q", rec.Body.String())
				}
				// Next request within refusal window must be rejected with 403 before calling upstream.
				retryReq := httptest.NewRequest(http.MethodPost, validPath, strings.NewReader(reqBody))
				retryReq.Header.Set("Content-Type", "application/json")
				retryReq.Header.Set("Authorization", "Bearer "+llmproxy.GoogleCloudPlaceholderToken)
				retryRec := httptest.NewRecorder()
				proxy.ServeInspected(retryRec, retryReq, host, upstream)
				if retryRec.Code != http.StatusForbidden || calls != 1 {
					t.Fatalf("retry after SSE block: status=%d calls=%d, want 403 and 1", retryRec.Code, calls)
				}
			}
			if tc.name == "stream pass" {
				if len(settled) != 1 || !settled[0].Known || settled[0].InputTokens != 120 || settled[0].OutputTokens != 20 || settled[0].CacheTokens != 80 {
					t.Fatalf("unexpected settled usage: %+v", settled)
				}
			}
			if tc.budgetErr != nil && !errors.Is(tc.budgetErr, llmproxy.ErrBudgetExceeded) && len(settled) != 0 {
				t.Fatal("admit failure must not settle")
			}
		})
	}
}
