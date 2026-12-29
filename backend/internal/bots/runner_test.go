// SPDX-License-Identifier: AGPL-3.0-only

package bots

import (
	"strings"
	"testing"
)

func TestRunnerForProvider(t *testing.T) {
	for _, tt := range []struct{ stored, cli, upstream string }{
		{"openrouter", "pi", "openrouter"},
		{"openai", "codex", "openai"}, {"codex", "codex", "openai"},
		{"anthropic", "claude", "anthropic"}, {"claude", "claude", "anthropic"},
		{"google", "agy", "google"}, {"agy", "agy", "google"},
		{AgyACPProvider, "agy-acp", "google"},
		{OpenAICompatibleProvider, "pi", OpenAICompatibleProvider},
		{"openai-compatible ", "", ""}, {"local", "", ""},
		{"pi", "", ""}, {"", "", ""},
	} {
		if cli, upstream := RunnerForProvider(tt.stored); cli != tt.cli || upstream != tt.upstream {
			t.Errorf("provider %q resolved to %q/%q", tt.stored, cli, upstream)
		}
	}
}

func TestValidOpenRouterModel(t *testing.T) {
	for _, tt := range []struct {
		model string
		valid bool
	}{
		{"openrouter/auto", true},
		{"vendor/model-1.2:free", true},
		{"~vendor/model-latest", true},
		{"", false},
		{"model", false},
		{"-vendor/model", false},
		{"vendor/another/model", false},
		{"vendor/model with spaces", false},
		{"vendor/" + strings.Repeat("x", 100), false},
	} {
		if ValidOpenRouterModel(tt.model) != tt.valid {
			t.Errorf("model %q valid=%v, want %v", tt.model, !tt.valid, tt.valid)
		}
	}
}

func TestValidEndpointModel(t *testing.T) {
	for _, tt := range []struct {
		model string
		valid bool
	}{
		{"qwen2.5-coder:7b", true},
		{"thinkingmachines/inkling-2-mini", true},
		{"hf.co/org/repo:Q4_K_M", true},
		{strings.Repeat("m", 100), true},
		{"", false},
		{strings.Repeat("m", 101), false},
		{"model with space", false},
		{"tab\tmodel", false},
		{"line\nbreak", false},
		{"nul\x00", false},
		{"del\x7f", false},
		{"caf\u00e9", false},
	} {
		if ValidEndpointModel(tt.model) != tt.valid {
			t.Errorf("model %q valid=%v, want %v", tt.model, !tt.valid, tt.valid)
		}
	}
}

func TestValidEndpointContextWindow(t *testing.T) {
	for _, tt := range []struct {
		tokens int
		valid  bool
	}{
		{MinEndpointContextWindow, true}, {DefaultEndpointContextWindow, true}, {MaxEndpointContextWindow, true},
		{MinEndpointContextWindow - 1, false}, {MaxEndpointContextWindow + 1, false}, {0, false}, {-1, false},
	} {
		if ValidEndpointContextWindow(tt.tokens) != tt.valid {
			t.Errorf("context window %d valid=%v, want %v", tt.tokens, !tt.valid, tt.valid)
		}
	}
}

func TestSummaryProviderRules(t *testing.T) {
	tests := []struct {
		provider          string
		supported, effort bool
	}{
		{"anthropic", true, true}, {"claude", true, true}, {"openai", true, true}, {"codex", true, true},
		{"google", true, true}, {"agy", true, true}, {"openrouter", true, true}, {AgyCloudProvider, true, true},
		{OpenAICompatibleProvider, true, false}, {AgyACPProvider, true, false},
		{"", false, false}, {"unknown", false, false},
	}
	for _, tt := range tests {
		if got := SummarySupported(tt.provider); got != tt.supported {
			t.Errorf("SummarySupported(%q)=%t", tt.provider, got)
		}
		if got := SummaryEffortSupported(tt.provider); got != tt.effort {
			t.Errorf("SummaryEffortSupported(%q)=%t", tt.provider, got)
		}
		if got := EffortSupported(tt.provider); got != tt.effort {
			t.Errorf("EffortSupported(%q)=%t", tt.provider, got)
		}
	}
}

func TestValidTurnEffort(t *testing.T) {
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		if !ValidTurnEffort(effort) {
			t.Errorf("effort %q refused", effort)
		}
	}
	for _, effort := range []string{"", "default", "HIGH", " low", "minimal", "low\" -c x=\"y"} {
		if ValidTurnEffort(effort) {
			t.Errorf("effort %q accepted", effort)
		}
	}
}

func TestValidSummaryModel(t *testing.T) {
	tests := []struct {
		provider, model string
		want            bool
	}{
		{"anthropic", "claude-haiku-5-5", true},
		{"anthropic", "", false},
		{"anthropic", " claude-haiku-5-5", false},
		{"anthropic", "bad\nmodel", false},
		{"anthropic", strings.Repeat("m", 101), false},
		{"openrouter", "anthropic/claude-haiku-5-5", true},
		{"openrouter", "claude-haiku-5-5", false},
		{OpenAICompatibleProvider, "qwen2.5-coder:7b", true},
		{OpenAICompatibleProvider, "qwen coder", false},
		{"google", "gemini-flash-lite", true},
		{AgyACPProvider, "Gemini 3.8 Flash (Low)", true},
		{AgyCloudProvider, "gemini-3.8-flash", true},
	}
	for _, tt := range tests {
		if got := ValidSummaryModel(tt.provider, tt.model); got != tt.want {
			t.Errorf("ValidSummaryModel(%q, %q)=%t, want %t", tt.provider, tt.model, got, tt.want)
		}
	}
}

func TestGatewayProtocolFor(t *testing.T) {
	for provider, want := range map[string]string{
		OpenAICompatibleProvider: GatewayProtocolOpenAIChat,
		"anthropic":              GatewayProtocolAnthropic,
		"claude":                 GatewayProtocolAnthropic,
		"openai":                 GatewayProtocolOpenAIResponses,
		"codex":                  GatewayProtocolOpenAIResponses,
		"google":                 GatewayProtocolGemini,
		"agy":                    GatewayProtocolGemini,
		// These runners talk to their provider directly and never use an endpoint.
		AgyACPProvider:   "",
		AgyCloudProvider: "",
		"openrouter":     "",
		"":               "",
		"unknown":        "",
	} {
		if got := GatewayProtocolFor(provider); got != want {
			t.Errorf("GatewayProtocolFor(%q) = %q, want %q", provider, got, want)
		}
	}
}
