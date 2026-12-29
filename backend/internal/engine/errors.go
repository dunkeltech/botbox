// SPDX-License-Identifier: AGPL-3.0-only

package engine

import "errors"

// Public failure codes describe recovery steps without exposing dependency errors.
const (
	FailureTurn                   = "engine.turn_failed"
	FailureCLIUnavailable         = "engine.cli_unavailable"
	FailureComputerNotRunning     = "engine.computer_not_running"
	FailureComputerRestart        = "engine.computer_restart_required"
	FailureControlHeld            = "engine.control_held"
	FailureProxyUnavailable       = "engine.proxy_unavailable"
	FailureCredentialsMissing     = "engine.credentials_missing"     //nolint:gosec // public error code, not credential material
	FailureCredentialsUnavailable = "engine.credentials_unavailable" //nolint:gosec // public error code, not credential material
	FailureAgyLoginRequired       = "engine.agy_login_required"
	FailureProvider               = "engine.provider_failed"
	FailureStreamFormat           = "engine.stream_format_invalid"
	FailureGuardrailBlocked       = "engine.guardrail_blocked"
	// FailureUsageReconciliation means a budgeted request has no known
	// charge. An owner or admin must reconcile it in the budget settings.
	FailureUsageReconciliation = "engine.usage_reconciliation_required"
	// FailureOutputLimit means the CLI wrote more than one turn may carry
	// (ADR-0004). The bot can retry with smaller steps.
	FailureOutputLimit = "engine.output_limit_exceeded"
	// FailureGatewayTokenExpired means the AI gateway token of the bot's
	// LLM endpoint has passed its expiry (ADR-0064). A workspace owner or
	// admin must replace it.
	FailureGatewayTokenExpired = "engine.gateway_token_expired" //nolint:gosec // public error code, not credential material
	// FailureSandboxOutdated means the bot computer runs an image without a
	// feature the bot's settings need, such as an effort for turns (ADR-0072).
	FailureSandboxOutdated = "engine.sandbox_outdated"
)

type turnFailure struct {
	code  string
	cause error
}

func (e *turnFailure) Error() string { return e.code }
func (e *turnFailure) Unwrap() error { return e.cause }

// WithFailureCode attaches an allowlisted recovery category to a private cause.
// Error returns only that category, so dependency credentials cannot leak.
func WithFailureCode(code string, cause error) error {
	switch code {
	case "secret_request.gitlab_not_registered", "secret_request.gitlab_not_assigned", "secret_request.gitea_not_registered", "secret_request.gitea_not_assigned", "secret_request.host_not_allowed", "secret_request.invalid_input", "secret_request.rate_limited", "secret_request.unsupported_capability", "secret_request.policy_unavailable", FailureCLIUnavailable, FailureComputerNotRunning, FailureComputerRestart, FailureControlHeld, FailureProxyUnavailable, FailureCredentialsMissing, FailureCredentialsUnavailable, FailureAgyLoginRequired, FailureProvider, FailureStreamFormat, FailureGuardrailBlocked, FailureOutputLimit, FailureUsageReconciliation, FailureGatewayTokenExpired, FailureSandboxOutdated:
	default:
		code = FailureTurn
	}
	return &turnFailure{code: code, cause: cause}
}

// TurnFailureCode returns a safe persisted code, including for unknown errors.
func TurnFailureCode(err error) string {
	var failure *turnFailure
	if errors.As(err, &failure) {
		return failure.code
	}
	return FailureTurn
}
