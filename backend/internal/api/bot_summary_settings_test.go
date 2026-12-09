// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"testing"

	gen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestResolveBotSummarySettings(t *testing.T) {
	text := func(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }
	str := func(s string) *string { return &s }
	effort := func(s string) *gen.SummaryEffort { e := gen.SummaryEffort(s); return &e }
	current := botSummarySettings{model: text("claude-haiku-5-5"), effort: text("low")}
	tests := []struct {
		name      string
		provider  string
		model     *string
		effort    *gen.SummaryEffort
		current   botSummarySettings
		want      botSummarySettings
		wantError bool
	}{
		{name: "off by default", provider: "anthropic"},
		{name: "model and effort", provider: "anthropic", model: str(" claude-haiku-5-5 "), effort: effort("medium"), want: botSummarySettings{model: text("claude-haiku-5-5"), effort: text("medium")}},
		{name: "default effort stores none", provider: "anthropic", model: str("claude-haiku-5-5"), effort: effort("default"), want: botSummarySettings{model: text("claude-haiku-5-5")}},
		{name: "keeps current settings", provider: "anthropic", current: current, want: current},
		{name: "empty model turns summaries off", provider: "anthropic", model: str(""), current: current},
		{name: "effort change keeps model", provider: "anthropic", effort: effort("high"), current: current, want: botSummarySettings{model: current.model, effort: text("high")}},
		{name: "unknown effort", provider: "anthropic", model: str("claude-haiku-5-5"), effort: effort("max"), wantError: true},
		{name: "effort without model", provider: "anthropic", effort: effort("low"), wantError: true},
		{name: "native google sign-in", provider: "google-acp", model: str("Gemini 3.8 Flash (Low)"), want: botSummarySettings{model: text("Gemini 3.8 Flash (Low)")}},
		{name: "native google sign-in has no effort", provider: "google-acp", model: str("gemini-flash"), effort: effort("low"), wantError: true},
		{name: "google cloud project", provider: "google-cloud", model: str("gemini-3.8-flash"), effort: effort("low"), want: botSummarySettings{model: text("gemini-3.8-flash"), effort: text("low")}},
		{name: "unknown provider", provider: "unknown", model: str("model"), wantError: true},
		{name: "openrouter needs provider slug", provider: "openrouter", model: str("claude-haiku-5-5"), wantError: true},
		{name: "openrouter slug", provider: "openrouter", model: str("anthropic/claude-haiku-5-5"), want: botSummarySettings{model: text("anthropic/claude-haiku-5-5")}},
		{name: "endpoint model", provider: "openai-compatible", model: str("qwen2.5:7b"), want: botSummarySettings{model: text("qwen2.5:7b")}},
		{name: "endpoint effort", provider: "openai-compatible", model: str("qwen2.5:7b"), effort: effort("low"), wantError: true},
		{name: "endpoint model with spaces", provider: "openai-compatible", model: str("qwen coder"), wantError: true},
		{name: "control characters", provider: "anthropic", model: str("claude\u0000haiku"), wantError: true},
		{name: "too long", provider: "openai", model: str(string(make([]byte, 101))), wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, msg := resolveBotSummarySettings(tt.provider, tt.model, tt.effort, tt.current)
			if (msg != "") != tt.wantError {
				t.Fatalf("message=%q, want error=%t", msg, tt.wantError)
			}
			if !tt.wantError && got != tt.want {
				t.Fatalf("settings=%+v, want %+v", got, tt.want)
			}
		})
	}
}
