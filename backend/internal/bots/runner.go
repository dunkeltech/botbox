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
