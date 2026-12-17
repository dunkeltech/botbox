// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/llmendpoints"
	"github.com/dunkeltech/botbox/backend/internal/netguard"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

const endpointChatBody = `{"model":"qwen2.5-coder:7b","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`

func lmStudioFixture(t *testing.T, seen *[]*http.Request) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, r.Clone(r.Context()))
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"hello"}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":4,"total_tokens":16}}`+"\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func endpointHandler(t *testing.T, cfg *llmproxy.SecretConfig, client *http.Client, settled *[]llmproxy.Usage) http.Handler {
	t.Helper()
	handler, err := llmproxy.NewScopedHandler("workspace", "bot", func(_ context.Context, bot, provider string) (*llmproxy.SecretConfig, error) {
		if bot != "bot" || provider != llmproxy.ProviderOpenAICompatible {
			t.Fatalf("identity %s/%s", bot, provider)
		}
		if cfg == nil {
			return nil, llmproxy.ErrSecretNotFound
		}
		// The endpoint resolver always marks endpoint configs as gateways.
		copied := *cfg
		copied.Gateway = true
		return &copied, nil
	}, &llmproxy.Options{
		Admit: func(_ context.Context, provider, model, path string) (func(llmproxy.Usage) error, error) {
			if provider != llmproxy.ProviderOpenAICompatible || path != "/chat/completions" {
				t.Fatalf("admit %s %s", provider, path)
			}
			if model != "qwen2.5-coder:7b" {
				return nil, errors.New("endpoint model is not configured for bot")
			}
			return func(u llmproxy.Usage) error {
				*settled = append(*settled, u)
				return nil
			}, nil
		},
		EndpointClient: client,
		// A public-only client must never be used for this route.
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("public client used for an endpoint request")
			return nil, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func endpointClient(deny ...netguard.HostPort) *http.Client {
	return llmendpoints.NewHTTPClient(nil, deny, 0, 5*time.Second)
}

func postEndpoint(handler http.Handler, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestOpenAICompatibleRouteForwardsToEndpointAndSettlesUsage(t *testing.T) {
	for _, tc := range []struct {
		name, key, wantAuth string
		auth                string
	}{
		{"keyless LM Studio", "", "", llmproxy.AuthKindNone},
		{"vLLM with key", "sk-endpoint-key", "Bearer sk-endpoint-key", llmproxy.AuthKindGatewayToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen []*http.Request
			srv := lmStudioFixture(t, &seen)
			var settled []llmproxy.Usage
			handler := endpointHandler(t, &llmproxy.SecretConfig{UpstreamURL: srv.URL + "/v1", AuthKind: tc.auth, SecretValue: tc.key}, endpointClient(), &settled)
			rec := postEndpoint(handler, http.MethodPost, "/llm/openai-compatible/chat/completions", endpointChatBody, map[string]string{
				"Authorization": "Bearer botbox-placeholder", "X-Api-Key": "botbox-placeholder",
			})
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hello") {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			if len(seen) != 1 || seen[0].URL.Path != "/v1/chat/completions" || seen[0].Header.Get("Authorization") != tc.wantAuth || seen[0].Header.Get("X-Api-Key") != "" {
				t.Fatalf("upstream request path=%v auth=%q", seen[0].URL.Path, seen[0].Header.Get("Authorization"))
			}
			if len(settled) != 1 || !settled[0].Known || settled[0].InputTokens != 12 || settled[0].OutputTokens != 4 {
				t.Fatalf("settled usage = %+v", settled)
			}
			if tc.key != "" && strings.Contains(rec.Body.String(), tc.key) {
				t.Fatal("endpoint key echoed to the sandbox")
			}
		})
	}
}

func TestOpenAICompatibleRouteRejectsOtherPathsMethodsAndModels(t *testing.T) {
	var seen []*http.Request
	srv := lmStudioFixture(t, &seen)
	var settled []llmproxy.Usage
	handler := endpointHandler(t, &llmproxy.SecretConfig{UpstreamURL: srv.URL + "/v1", AuthKind: llmproxy.AuthKindNone}, endpointClient(), &settled)
	for _, tc := range []struct {
		name, method, path, body string
		status                   int
	}{
		{"models listing", http.MethodGet, "/llm/openai-compatible/models", "", http.StatusForbidden},
		{"get chat", http.MethodGet, "/llm/openai-compatible/chat/completions", "", http.StatusForbidden},
		{"embeddings", http.MethodPost, "/llm/openai-compatible/embeddings", `{"model":"qwen2.5-coder:7b","input":"x"}`, http.StatusForbidden},
		{"absolute v1 path", http.MethodPost, "/llm/openai-compatible/v1/chat/completions", endpointChatBody, http.StatusForbidden},
		{"traversal", http.MethodPost, "/llm/openai-compatible/../openrouter/v1/chat/completions", endpointChatBody, http.StatusForbidden},
		{"lm studio admin api", http.MethodPost, "/llm/openai-compatible/api/v0/models/unload", `{"model":"qwen2.5-coder:7b"}`, http.StatusForbidden},
		{"missing model", http.MethodPost, "/llm/openai-compatible/chat/completions", `{"messages":[]}`, http.StatusBadRequest},
		{"other model", http.MethodPost, "/llm/openai-compatible/chat/completions", strings.Replace(endpointChatBody, "qwen2.5-coder:7b", "llama-70b", 1), http.StatusServiceUnavailable},
		{"invalid json", http.MethodPost, "/llm/openai-compatible/chat/completions", `{`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := postEndpoint(handler, tc.method, tc.path, tc.body, nil); rec.Code != tc.status {
				t.Fatalf("status=%d body=%s, want %d", rec.Code, rec.Body.String(), tc.status)
			}
		})
	}
	if len(seen) != 0 || len(settled) != 0 {
		t.Fatalf("rejected requests reached the endpoint: %d upstream, %d settled", len(seen), len(settled))
	}
}

func TestOpenAICompatibleRouteFailsClosed(t *testing.T) {
	var seen []*http.Request
	srv := lmStudioFixture(t, &seen)
	_, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	for _, tc := range []struct {
		name   string
		cfg    *llmproxy.SecretConfig
		client *http.Client
		status int
	}{
		{"no endpoint bound", nil, endpointClient(), http.StatusForbidden},
		{"no endpoint client", &llmproxy.SecretConfig{UpstreamURL: srv.URL + "/v1", AuthKind: llmproxy.AuthKindNone}, nil, http.StatusForbidden},
		{"token kind without key", &llmproxy.SecretConfig{UpstreamURL: srv.URL + "/v1", AuthKind: llmproxy.AuthKindGatewayToken}, endpointClient(), http.StatusForbidden},
		{"plain bearer kind", &llmproxy.SecretConfig{UpstreamURL: srv.URL + "/v1", AuthKind: llmproxy.AuthKindBearer, SecretValue: "k"}, endpointClient(), http.StatusForbidden},
		{"unexpected auth kind", &llmproxy.SecretConfig{UpstreamURL: srv.URL + "/v1", AuthKind: llmproxy.AuthKindAnthropicKey, SecretValue: "k"}, endpointClient(), http.StatusForbidden},
		{"control plane address", &llmproxy.SecretConfig{UpstreamURL: srv.URL + "/v1", AuthKind: llmproxy.AuthKindNone}, endpointClient(netguard.HostPort{Host: "127.0.0.1", Port: port}), http.StatusBadGateway},
		{"metadata address", &llmproxy.SecretConfig{UpstreamURL: "http://169.254.169.254/latest", AuthKind: llmproxy.AuthKindNone}, endpointClient(), http.StatusBadGateway},
		{"endpoint down", &llmproxy.SecretConfig{UpstreamURL: "http://127.0.0.1:1/v1", AuthKind: llmproxy.AuthKindNone}, endpointClient(), http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var settled []llmproxy.Usage
			handler := endpointHandler(t, tc.cfg, tc.client, &settled)
			rec := postEndpoint(handler, http.MethodPost, "/llm/openai-compatible/chat/completions", endpointChatBody, nil)
			if rec.Code != tc.status {
				t.Fatalf("status=%d body=%s, want %d", rec.Code, rec.Body.String(), tc.status)
			}
			if strings.Contains(rec.Body.String(), "127.0.0.1") || strings.Contains(rec.Body.String(), "169.254") {
				t.Fatalf("error leaks the endpoint address: %s", rec.Body.String())
			}
		})
	}
	if len(seen) != 0 {
		t.Fatalf("denied requests reached the endpoint: %d", len(seen))
	}
}

func TestOpenAICompatibleKeylessModeIsLimitedToEndpointRoute(t *testing.T) {
	handler, err := llmproxy.NewScopedHandler("workspace", "bot", func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
		return &llmproxy.SecretConfig{UpstreamURL: "https://openrouter.ai/api", AuthKind: llmproxy.AuthKindNone}, nil
	}, &llmproxy.Options{Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("keyless request forwarded to a hosted provider")
		return nil, nil
	})}})
	if err != nil {
		t.Fatal(err)
	}
	rec := postEndpoint(handler, http.MethodPost, "/llm/openrouter/v1/chat/completions", `{"model":"openrouter/auto"}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d", rec.Code)
	}
}

func TestOpenAICompatibleStreamStopsOnCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	var settled []llmproxy.Usage
	handler := endpointHandler(t, &llmproxy.SecretConfig{UpstreamURL: srv.URL + "/v1", AuthKind: llmproxy.AuthKindNone}, endpointClient(), &settled)
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/llm/openai-compatible/chat/completions", strings.NewReader(endpointChatBody)).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(httptest.NewRecorder(), req)
	}()
	<-started
	cancel()
	<-done
	if len(settled) != 1 || settled[0].Known {
		t.Fatalf("canceled stream must settle as unknown usage: %+v", settled)
	}
}

type doneSpyRecorder struct {
	*httptest.ResponseRecorder
	onDone func()
}

func (r *doneSpyRecorder) Write(p []byte) (int, error) {
	n, err := r.ResponseRecorder.Write(p)
	if r.onDone != nil && bytes.Contains(r.Body.Bytes(), []byte("data: [DONE]")) {
		r.onDone()
		r.onDone = nil
	}
	return n, err
}

func TestOpenAICompatibleStreamDisconnectAfterDoneKeepsKnownUsage(t *testing.T) {
	doneWritten := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w,
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"+
				"data: {\"usage\":{\"prompt_tokens\":120,\"completion_tokens\":8}}\n\n"+
				"data: [DONE]\n\n",
		)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	var settled []llmproxy.Usage
	handler := endpointHandler(t, &llmproxy.SecretConfig{UpstreamURL: srv.URL + "/v1", AuthKind: llmproxy.AuthKindNone}, endpointClient(), &settled)
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/llm/openai-compatible/chat/completions", strings.NewReader(endpointChatBody)).WithContext(ctx)
	rec := &doneSpyRecorder{
		ResponseRecorder: httptest.NewRecorder(),
		onDone:           func() { close(doneWritten) },
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(rec, req)
	}()
	<-doneWritten
	// Cancel after the proxy forwarded data: [DONE], before upstream closes EOF.
	cancel()
	<-done
	if len(settled) != 1 || !settled[0].Known || settled[0].Interrupted || settled[0].InputTokens != 120 || settled[0].OutputTokens != 8 {
		t.Fatalf("post-DONE disconnect should keep known usage: %+v", settled)
	}
}
