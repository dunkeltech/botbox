// SPDX-License-Identifier: AGPL-3.0-only

package bots

import (
	"regexp"
	"strings"
)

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

// Protocols that a workspace LLM endpoint can serve. Pi always speaks
// OpenAI Chat Completions; the other runners keep their native protocol when
// they route through an AI gateway, so the CLI does not notice (ADR-0064).
const (
	GatewayProtocolOpenAIChat      = "openai-chat"
	GatewayProtocolAnthropic       = "anthropic"
	GatewayProtocolOpenAIResponses = "openai-responses"
	GatewayProtocolGemini          = "gemini"
)

// GatewayProtocolFor returns the protocol that provider's runner needs from a
// bound LLM endpoint, or "" when the provider cannot use one. agy over ACP and
// with Google Cloud authentication talk to Google directly and stay excluded.
func GatewayProtocolFor(provider string) string {
	switch provider {
	case OpenAICompatibleProvider:
		return GatewayProtocolOpenAIChat
	case "anthropic", "claude":
		return GatewayProtocolAnthropic
	case "openai", "codex":
		return GatewayProtocolOpenAIResponses
	case "google", "agy":
		return GatewayProtocolGemini
	default:
		return ""
	}
}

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

// Summary effort levels a bot can store. An unset effort sends none, so the
// provider's default applies (ADR-0062).
const (
	SummaryEffortLow    = "low"
	SummaryEffortMedium = "medium"
	SummaryEffortHigh   = "high"
)

// Effort levels that only a bot's own turns accept, in addition to the summary
// levels (ADR-0072).
const (
	EffortXHigh = "xhigh"
	EffortMax   = "max"
)

// ValidTurnEffort reports whether effort is a level a bot turn may request.
func ValidTurnEffort(effort string) bool {
	switch effort {
	case SummaryEffortLow, SummaryEffortMedium, SummaryEffortHigh, EffortXHigh, EffortMax:
		return true
	default:
		return false
	}
}

// EffortSupported reports whether the CLI of provider takes an effort.
// agy over ACP has no effort setting, and workspace endpoints do not
// advertise reasoning support (ADR-0059).
func EffortSupported(provider string) bool {
	cli, _ := RunnerForProvider(provider)
	return cli != "" && provider != AgyACPProvider && provider != OpenAICompatibleProvider
}

// SummarySupported reports whether a bot of provider can summarize older
// group messages. The bot's own CLI runs the summary in its computer, so
// every provider with a runner can (ADR-0062).
func SummarySupported(provider string) bool {
	cli, _ := RunnerForProvider(provider)
	return cli != ""
}

// SummaryEffortSupported reports whether a summary run may set an effort.
func SummaryEffortSupported(provider string) bool {
	return SummarySupported(provider) && EffortSupported(provider)
}

// ValidSummaryModel checks a summary model ID with the same rules as the
// bot's own model for that provider.
func ValidSummaryModel(provider, model string) bool {
	if model == "" || len(model) > 100 || model != strings.TrimSpace(model) {
		return false
	}
	switch provider {
	case "openrouter":
		return ValidOpenRouterModel(model)
	case OpenAICompatibleProvider:
		return ValidEndpointModel(model)
	default:
		for _, r := range model {
			if r < ' ' || r == 0x7f {
				return false
			}
		}
		return true
	}
}
