// SPDX-License-Identifier: AGPL-3.0-only

package llmendpoints

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/bots"
)

func TestNormalizeAuthHeader(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"", DefaultAuthHeader, true},
		{"  ", DefaultAuthHeader, true},
		{"Authorization", "authorization", true},
		{"X-Gateway-Key", "x-gateway-key", true},
		{"api-key", "api-key", true},
		{"x-api-key", "x-api-key", true},
		{"host", "", false},
		{"Cookie", "", false},
		{"content-length", "", false},
		{"transfer-encoding", "", false},
		{"connection", "", false},
		{"proxy-authorization", "", false},
		{"x-forwarded-for", "", false},
		{"anthropic-beta", "", false},
		{"openai-organization", "", false},
		{"x-botbox-bot-id", "", false},
		{"sec-fetch-site", "", false},
		{"x gateway", "", false},
		{"x-gateway-key\r\nx-evil: 1", "", false},
		{"-leading", "", false},
		{"x_underscore", "", false},
		{"ä-header", "", false},
		{string(make([]byte, 65)), "", false},
	} {
		got, ok := NormalizeAuthHeader(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("NormalizeAuthHeader(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestProtocolsBaseURL(t *testing.T) {
	full := Protocols{ChatBaseURL: "https://gw/v1", AnthropicBaseURL: "https://gw/anthropic", GeminiBaseURL: "https://gw/gemini", Responses: true}
	chatOnly := Protocols{ChatBaseURL: "http://localhost:1234/v1"}
	for _, tc := range []struct {
		name     string
		p        Protocols
		protocol string
		want     string
		ok       bool
	}{
		{"chat", full, bots.GatewayProtocolOpenAIChat, "https://gw/v1", true},
		{"responses share the openai base", full, bots.GatewayProtocolOpenAIResponses, "https://gw/v1", true},
		{"anthropic", full, bots.GatewayProtocolAnthropic, "https://gw/anthropic", true},
		{"gemini", full, bots.GatewayProtocolGemini, "https://gw/gemini", true},
		{"model server has no responses", chatOnly, bots.GatewayProtocolOpenAIResponses, "", false},
		{"model server has no anthropic", chatOnly, bots.GatewayProtocolAnthropic, "", false},
		{"model server has no gemini", chatOnly, bots.GatewayProtocolGemini, "", false},
		{"unknown protocol", full, "openrouter", "", false},
		{"empty protocol", full, "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.p.BaseURL(tc.protocol)
			if ok != tc.ok || (ok && got != tc.want) {
				t.Fatalf("BaseURL(%q) = %q, %v", tc.protocol, got, ok)
			}
		})
	}
}

func TestTokenStatus(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		has     bool
		expires time.Time
		want    string
	}{
		{"no token", false, now.Add(24 * time.Hour), TokenStatusNone},
		{"no expiry", true, time.Time{}, TokenStatusUnknown},
		{"far away", true, now.Add(12 * time.Hour), TokenStatusValid},
		{"within an hour", true, now.Add(time.Hour), TokenStatusExpiring},
		{"exactly now", true, now, TokenStatusExpired},
		{"in the past", true, now.Add(-time.Minute), TokenStatusExpired},
	} {
		if got := TokenStatus(tc.has, tc.expires, now); got != tc.want {
			t.Errorf("%s: TokenStatus = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSetToken(t *testing.T) {
	h := http.Header{}
	SetToken(h, "", "t1")
	if h.Get("Authorization") != "Bearer t1" {
		t.Fatalf("default header = %q", h.Get("Authorization"))
	}
	h = http.Header{}
	SetToken(h, "x-gateway-key", "t2")
	if h.Get("X-Gateway-Key") != "t2" || h.Get("Authorization") != "" {
		t.Fatalf("custom header = %q authorization = %q", h.Get("X-Gateway-Key"), h.Get("Authorization"))
	}
}

func TestListModelsSendsTokenInConfiguredHeader(t *testing.T) {
	var gotKey, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotAuth = r.Header.Get("X-Gateway-Key"), r.Header.Get("Authorization")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"anthropic/claude-opus-5-5"}]}`)
	}))
	t.Cleanup(srv.Close)
	models, err := ListModels(context.Background(), testClient(), srv.URL+"/v1", "gw-secret", "x-gateway-key")
	if err != nil || len(models) != 1 || models[0] != "anthropic/claude-opus-5-5" {
		t.Fatalf("models=%v err=%v", models, err)
	}
	if gotKey != "gw-secret" || gotAuth != "" {
		t.Fatalf("x-gateway-key=%q authorization=%q", gotKey, gotAuth)
	}
}
