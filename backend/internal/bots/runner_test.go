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
