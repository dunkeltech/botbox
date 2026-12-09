// SPDX-License-Identifier: AGPL-3.0-only

package bots

import "regexp"

var (
	openRouterModelID = regexp.MustCompile(`^~?[a-zA-Z0-9_][a-zA-Z0-9_.-]*/[a-zA-Z0-9_][a-zA-Z0-9_.:-]*$`)
	googleCloudProjID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
)

const (
	// AgyACPProvider selects the native Antigravity ACP runner.
	AgyACPProvider = "google-acp"
	// AgyCloudProvider selects agy authenticated with a Google Cloud project and pay-per-use billing.
	AgyCloudProvider = "google-cloud"
	// OpenAICompatibleProvider selects Pi against a workspace-registered
	// OpenAI-compatible endpoint such as LM Studio or Ollama (ADR-0059).
	OpenAICompatibleProvider = "openai-compatible"
	// DefaultEndpointContextWindow applies when a bot does not set
	// llm_context_window. Local servers often load models with far less than
	// Pi's 128k default, and a too large value makes Pi overflow the server.
	DefaultEndpointContextWindow = 32768
	// MinEndpointContextWindow is the smallest accepted bot context window; it matches the bots table check.
	MinEndpointContextWindow = 2048
	// MaxEndpointContextWindow is the largest accepted bot context window; it matches the bots table check.
	MaxEndpointContextWindow = 2000000
)

// RunnerForProvider maps saved provider names and existing CLI aliases to a
// sandbox executable and the canonical provider identifier used for pricing and metering.
func RunnerForProvider(provider string) (cli, upstream string) {
	switch provider {
	case "anthropic", "claude":
		return "claude", "anthropic"
	case "openai", "codex":
		return "codex", "openai"
	case "google", "agy":
		return "agy", "google"
	case AgyACPProvider:
		return "agy-acp", "google"
	case AgyCloudProvider:
		return "agy", "google"
	case "openrouter":
		return "pi", "openrouter"
	case OpenAICompatibleProvider:
		return "pi", OpenAICompatibleProvider
	default:
		return "", ""
	}
}

// SecretProviderFor returns the provider identifier used to resolve encrypted credentials.
func SecretProviderFor(provider string) string {
	if provider == AgyCloudProvider {
		return AgyCloudProvider
	}
	_, upstream := RunnerForProvider(provider)
	return upstream
}

// ValidGoogleCloudProject reports whether project matches Google Cloud's project ID format.
func ValidGoogleCloudProject(project string) bool {
	return googleCloudProjID.MatchString(project)
}

// ValidOpenRouterModel checks for a provider/model slug, including variant suffixes.
func ValidOpenRouterModel(model string) bool {
	return len(model) <= 100 && openRouterModelID.MatchString(model)
}

// ValidEndpointModel accepts the model IDs that OpenAI-compatible servers
// publish, such as qwen2.5-coder:7b or thinkingmachines/inkling-2-mini.
// The ID reaches Pi's command line and the proxy's exact-model check, so
// whitespace and control characters are refused.
func ValidEndpointModel(model string) bool {
	if model == "" || len(model) > 100 {
		return false
	}
	for _, r := range model {
		if r <= ' ' || r > '~' {
			return false
		}
	}
	return true
}

// ValidEndpointContextWindow reports whether tokens is an accepted bot context window.
func ValidEndpointContextWindow(tokens int) bool {
	return tokens >= MinEndpointContextWindow && tokens <= MaxEndpointContextWindow
}
