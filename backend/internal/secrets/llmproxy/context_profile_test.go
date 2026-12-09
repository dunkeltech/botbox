// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/contextprofile"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

type admittedProfile struct {
	profile  contextprofile.Profile
	extended bool
	ok       bool
}

func newProfilingProxy(t *testing.T, guardrails llmproxy.GuardrailEnforcer, admitted *[]admittedProfile, forwarded *[][]byte) http.Handler {
	t.Helper()
	handler, err := llmproxy.NewScopedHandler("workspace", "bot", func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
		return &llmproxy.SecretConfig{UpstreamURL: "https://provider.invalid", AuthKind: llmproxy.AuthKindAnthropicKey, SecretValue: "fixture-outside-key"}, nil
	}, &llmproxy.Options{
		Guardrails: guardrails,
		Admit: func(ctx context.Context, _, _, _ string) (func(llmproxy.Usage) error, error) {
			profile, extended, ok := llmproxy.RequestContextProfile(ctx)
			*admitted = append(*admitted, admittedProfile{profile, extended, ok})
			return func(llmproxy.Usage) error { return nil }, nil
		},
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(r.Body)
			*forwarded = append(*forwarded, body)
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"usage":{"input_tokens":10,"output_tokens":3}}`)),
			}, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func sendAnthropic(handler http.Handler, path, body, beta string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/llm/anthropic"+path, strings.NewReader(body))
	req.Header.Set("x-api-key", "botbox-placeholder")
	if beta != "" {
		req.Header.Set("anthropic-beta", beta)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestProxyProfilesAdmittedModelRequests(t *testing.T) {
	var admitted []admittedProfile
	var forwarded [][]byte
	handler := newProfilingProxy(t, nil, &admitted, &forwarded)
	body := `{"model":"claude-sonnet-4-5","system":"sys","tools":[{"name":"Bash","input_schema":{}}],"messages":[{"role":"user","content":"hello"}]}`

	if rec := sendAnthropic(handler, "/v1/messages", body, "oauth-2025-04-20,context-1m-2025-08-07"); rec.Code != 200 {
		t.Fatalf("status=%d", rec.Code)
	}
	if len(admitted) != 1 || !admitted[0].ok || !admitted[0].extended {
		t.Fatalf("admitted=%+v", admitted)
	}
	profile := admitted[0].profile
	if profile.Protocol != contextprofile.ProtocolAnthropicMessages || profile.ToolCount != 1 || profile.Categories[contextprofile.CategoryUserMessages] != 5 {
		t.Fatalf("profile=%+v", profile)
	}

	// Token counting is metered but is not a model turn.
	if rec := sendAnthropic(handler, "/v1/messages/count_tokens", body, ""); rec.Code != 200 {
		t.Fatalf("count_tokens status=%d", rec.Code)
	}
	if len(admitted) != 2 || admitted[1].ok {
		t.Fatalf("count_tokens carried a profile: %+v", admitted[1])
	}
}

func TestProxyProfileNeverBlocksForwarding(t *testing.T) {
	for _, body := range []string{
		`{"model":"claude-sonnet-4-5","messages":"not a list"}`,
		`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"%%%"}}]}]}`,
		`{"model":"claude-sonnet-4-5"}`,
	} {
		var admitted []admittedProfile
		var forwarded [][]byte
		handler := newProfilingProxy(t, nil, &admitted, &forwarded)
		if rec := sendAnthropic(handler, "/v1/messages", body, ""); rec.Code != 200 {
			t.Fatalf("status=%d for %s", rec.Code, body)
		}
		if len(forwarded) != 1 || !bytes.Equal(forwarded[0], []byte(body)) {
			t.Fatalf("body changed or not forwarded: %q", forwarded)
		}
		if len(admitted) != 1 || !admitted[0].ok || admitted[0].profile.BodyBytes != int64(len(body)) {
			t.Fatalf("admitted=%+v", admitted)
		}
	}
}

func TestProxyProfilesTheRedactedBody(t *testing.T) {
	const secret = "fixture-private-value"
	var admitted []admittedProfile
	var forwarded [][]byte
	redact := &fakeGuardrailEnforcer{inputFn: func(_ context.Context, _, _, _ string, body []byte) (llmproxy.GuardrailInputDecision, error) {
		return llmproxy.GuardrailInputDecision{Action: "redacted", Body: bytes.ReplaceAll(body, []byte(secret), []byte("[R]"))}, nil
	}}
	handler := newProfilingProxy(t, redact, &admitted, &forwarded)
	body := `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"` + secret + `"}]}`
	if rec := sendAnthropic(handler, "/v1/messages", body, ""); rec.Code != 200 {
		t.Fatalf("status=%d", rec.Code)
	}
	if got := admitted[0].profile.Categories[contextprofile.CategoryUserMessages]; got != int64(len("[R]")) {
		t.Fatalf("profile measured the original body: %d", got)
	}
	if bytes.Contains(forwarded[0], []byte(secret)) {
		t.Fatal("redacted value forwarded")
	}
}

func TestProxyBlockedRequestIsNotProfiledOrAdmitted(t *testing.T) {
	var admitted []admittedProfile
	var forwarded [][]byte
	block := &fakeGuardrailEnforcer{inputFn: func(context.Context, string, string, string, []byte) (llmproxy.GuardrailInputDecision, error) {
		return llmproxy.GuardrailInputDecision{Action: "blocked"}, nil
	}}
	handler := newProfilingProxy(t, block, &admitted, &forwarded)
	rec := sendAnthropic(handler, "/v1/messages", `{"model":"claude-sonnet-4-5","messages":[]}`, "")
	if rec.Code != http.StatusForbidden || len(admitted) != 0 || len(forwarded) != 0 {
		t.Fatalf("status=%d admitted=%d forwarded=%d", rec.Code, len(admitted), len(forwarded))
	}
}
