// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
)

const maxModelBodyBytes = 32 << 20

func (h *proxyHandler) resolveUpstream(w http.ResponseWriter, r *http.Request, route proxyRoute) (*SecretConfig, *url.URL) {
	botID, provider, upstreamPath := route.botID, route.provider, route.path
	logger := h.options.Logger
	planRoute := provider == ProviderOpenAIPlan
	cfg, err := h.resolve(r.Context(), botID, provider)
	if errors.Is(err, ErrPlanReconnect) && (planRoute || provider == ProviderOpenAI) {
		writeError(w, logger, http.StatusUnauthorized, "plan_reconnect", "reconnect the ChatGPT plan in bot.Box")
		return nil, nil
	}
	if planRoute && err != nil && !errors.Is(err, ErrSecretNotFound) {
		writeError(w, logger, http.StatusServiceUnavailable, "plan_unavailable", "ChatGPT plan is temporarily unavailable")
		return nil, nil
	}
	keyless := cfg != nil && cfg.Gateway && cfg.AuthKind == AuthKindNone
	if err != nil || cfg == nil || (cfg.SecretValue == "" && !keyless) || (cfg.AuthKind == AuthKindNone && !keyless) {
		h.audit(route, "blocked")
		writeError(w, logger, http.StatusForbidden, "forbidden", "provider credential not configured")
		return nil, nil
	}
	if (provider == ProviderOpenAICompatible || cfg.Gateway) && !h.gatewayConfigAllowed(provider, cfg) {
		h.audit(route, "blocked")
		writeError(w, logger, http.StatusForbidden, "forbidden", "LLM endpoint is unavailable")
		return nil, nil
	}
	if cfg.Gateway {
		if !cfg.TokenExpiresAt.IsZero() && !h.options.Now().Before(cfg.TokenExpiresAt) {
			h.audit(route, "blocked")
			writeError(w, logger, http.StatusUnauthorized, "llm_endpoint.token_expired", "the AI gateway token has expired; a workspace admin must replace it")
			return nil, nil
		}
		if r.Method != http.MethodPost || !meteredPath(provider, upstreamPath) {
			// Model listing and vendor admin APIs stay closed to the sandbox.
			h.audit(route, "blocked")
			writeError(w, logger, http.StatusForbidden, "forbidden", "unsupported AI gateway request")
			return nil, nil
		}
	}
	if planRoute && cfg.AuthKind != AuthKindOpenAIPlan {
		h.audit(route, "blocked")
		writeError(w, logger, http.StatusForbidden, "forbidden", "provider credential not configured")
		return nil, nil
	}
	if !planRoute && cfg.AuthKind == AuthKindOpenAIPlan {
		if provider != ProviderOpenAI {
			h.audit(route, "blocked")
			writeError(w, logger, http.StatusForbidden, "forbidden", "provider credential not configured")
			return nil, nil
		}
		if h.options.Admit != nil && (r.Method != http.MethodPost || upstreamPath != "/v1/responses" ||
			r.URL.RawQuery != "" || r.Header.Get("Upgrade") != "" || r.Header.Get("Authorization") != "Bearer botbox-placeholder") {
			writeError(w, logger, http.StatusForbidden, "forbidden", "unsupported ChatGPT plan request")
			return nil, nil
		}
	}

	targetBase, err := url.Parse(cfg.UpstreamURL)
	if err != nil || targetBase.Scheme == "" || targetBase.Host == "" {
		h.audit(route, "upstream_error")
		writeError(w, logger, http.StatusBadGateway, "upstream_error", "invalid upstream configuration")
		return nil, nil
	}
	// Workspace LLM endpoints may use plain HTTP on a private network; their
	// dialer, not the scheme, keeps them away from metadata and control-plane hosts.
	if h.usingSafeClient && !cfg.Gateway && !strings.EqualFold(targetBase.Scheme, "https") {
		h.audit(route, "blocked")
		writeError(w, logger, http.StatusForbidden, "forbidden", "upstream URL must use HTTPS")
		return nil, nil
	}

	targetURL := *targetBase
	targetURL.Path = strings.TrimRight(targetBase.Path, "/") + gatewayPath(cfg, provider, upstreamPath)
	targetURL.RawQuery = r.URL.RawQuery
	if provider == ProviderGoogle && r.URL.Query().Has("key") {
		// Google also accepts the API key as a query parameter. Only the
		// injected header may authenticate, also on unmetered routes.
		query := r.URL.Query()
		query.Del("key")
		targetURL.RawQuery = query.Encode()
	}
	if prefix := strings.TrimRight(cfg.PathPrefix, "/"); prefix != "" && targetURL.Path != prefix && !strings.HasPrefix(targetURL.Path, prefix+"/") {
		writeError(w, logger, http.StatusForbidden, "forbidden", "credential does not allow this path")
		return nil, nil
	}

	if h.options.Admit != nil && provider == ProviderAnthropic {
		oauthPlaceholder := r.Header.Get("Authorization") == "Bearer botbox-placeholder" && r.Header.Get("x-api-key") == ""
		if oauthPlaceholder != (cfg.AuthKind == AuthKindClaudeOAuth) {
			// Credential rotation must not switch a running subscription CLI
			// to paid API billing without starting it in the matching mode.
			writeError(w, logger, 403, "auth_mode_changed", "provider authentication changed; start a new turn")
			return nil, nil
		}
	}
	return cfg, &targetURL
}

func (h *proxyHandler) buildUpstreamRequest(ctx context.Context, w http.ResponseWriter, r *http.Request, route proxyRoute, cfg *SecretConfig, targetURL *url.URL) *http.Request {
	logger := h.options.Logger
	outReq, err := http.NewRequestWithContext(ctx, r.Method, targetURL.String(), r.Body)
	if err != nil {
		h.audit(route, "upstream_error")
		writeError(w, logger, http.StatusBadGateway, "upstream_error", "failed to build upstream request")
		return nil
	}
	if route.provider == ProviderOpenAIPlan || cfg.AuthKind == AuthKindOpenAIPlan {
		outReq.Header.Set("Content-Type", "application/json")
		outReq.Header.Set("Accept", "text/event-stream")
		outReq.Header.Set("User-Agent", "bot.Box")
	} else {
		copyHeaders(outReq.Header, r.Header)
	}
	// Strip sandbox authorization before injecting the server-side credential.
	stripSandboxAuthHeaders(outReq.Header)
	outReq.Header.Del(h.options.BotIDHeader)
	// Claude Code asks for br and zstd. net/http only decompresses gzip
	// when it selected the encoding. A copied Accept-Encoding leaves the
	// body compressed, and the metered response keeps only Content-Type,
	// so the CLI parses gzip bytes as JSON.
	outReq.Header.Del("Accept-Encoding")

	if err := injectCredential(ctx, outReq.Header, cfg, h.options.OAuthExchanger); err != nil {
		logger.Warn("credential preparation failed",
			slog.String("bot_id", route.botID),
			slog.String("provider", route.provider),
			slog.String("path", route.path),
		)
		h.audit(route, "upstream_error")
		writeError(w, logger, http.StatusBadGateway, "upstream_error", "credential exchange failed")
		return nil
	}
	return outReq
}

func (h *proxyHandler) prepareModelBody(ctx context.Context, w http.ResponseWriter, outReq *http.Request, route proxyRoute, planProtocol bool) (string, []byte, bool) {
	metered := h.options.Admit != nil
	guardrails := h.options.Guardrails
	if metered && (route.method != http.MethodPost || !meteredPath(route.provider, route.path)) {
		writeError(w, h.options.Logger, http.StatusForbidden, "forbidden", "unsupported metered endpoint")
		return "", nil, false
	}
	if !metered && (guardrails == nil || route.method != http.MethodPost || outReq.Body == nil) {
		return "", nil, true
	}
	if outReq.Body == nil {
		writeError(w, h.options.Logger, http.StatusBadRequest, "validation_error", "invalid model request")
		return "", nil, false
	}
	body, err := io.ReadAll(io.LimitReader(outReq.Body, maxModelBodyBytes+1))
	if err != nil || len(body) > maxModelBodyBytes {
		writeError(w, h.options.Logger, http.StatusBadRequest, "validation_error", "invalid model request")
		return "", nil, false
	}
	var model struct {
		Model string `json:"model"`
	}
	modelErr := json.Unmarshal(body, &model)
	if route.provider == ProviderGoogle {
		// Gemini names the model in the path. A body field must not choose
		// the price or budget identity.
		model.Model, modelErr = "", nil
		if name, ok := geminiRequestModel(route.path, outReq.URL.RawQuery, body); ok {
			model.Model = name
		} else if metered {
			writeError(w, h.options.Logger, http.StatusForbidden, "forbidden", "unsupported metered endpoint")
			return "", nil, false
		}
	}
	if metered && (modelErr != nil || model.Model == "" || len(model.Model) > 200) {
		writeError(w, h.options.Logger, http.StatusBadRequest, "validation_error", "model is required")
		return "", nil, false
	}
	if planProtocol {
		body, err = planRequest(body, model.Model)
		if err != nil {
			writeError(w, h.options.Logger, http.StatusBadRequest, "plan_request_unsupported", "Codex sent an unsupported ChatGPT plan request")
			return "", nil, false
		}
	}
	if guardrails != nil {
		decision, err := guardrails.EvaluateInput(ctx, route.provider, model.Model, route.path, body)
		if !h.allowGuardrailDecision(w, route, decision.Action, decision.Code, decision.Message, "LLM request blocked by workspace guardrail", err) {
			return "", nil, false
		}
		if decision.Action == "redacted" && len(decision.Body) > 0 {
			body = decision.Body
		}
	}
	outReq.Body = io.NopCloser(bytes.NewReader(body))
	outReq.ContentLength = int64(len(body))
	return model.Model, body, true
}

func (h *proxyHandler) admitRequest(ctx context.Context, w http.ResponseWriter, route proxyRoute, model string) (func(Usage) error, bool) {
	settle, err := h.options.Admit(ctx, route.provider, model, route.path)
	if err != nil {
		status, code, message := http.StatusServiceUnavailable, "budget_unavailable", "model request is blocked"
		if errors.Is(err, ErrBudgetExceeded) {
			// Keep a retryable 429: the worker ends the turn (ADR-0048), and a
			// CLI that gives up first prints this text into the chat.
			status, code, message = http.StatusTooManyRequests, "budget_exceeded", "budget exhausted"
		}
		if errors.Is(err, ErrModelPriceRequired) {
			code, message = "model_price_required", "configure a price for the selected model"
		}
		if errors.Is(err, ErrPlanAccess) {
			status, code, message = http.StatusForbidden, "plan_forbidden", "ChatGPT plan is unavailable for this desktop"
		}
		writeError(w, h.options.Logger, status, code, message)
		return nil, false
	}
	if settle == nil {
		writeError(w, h.options.Logger, http.StatusServiceUnavailable, "budget_unavailable", "accounting unavailable")
		return nil, false
	}
	return settle, true
}

// gatewayConfigAllowed checks that a workspace endpoint config can only use
// the credential kinds the endpoint resolver produces. A Claude subscription
// token may only reach a gateway on the Anthropic route, next to the
// gateway's own token.
func (h *proxyHandler) gatewayConfigAllowed(provider string, cfg *SecretConfig) bool {
	if !cfg.Gateway || h.options.EndpointClient == nil {
		return false
	}
	switch cfg.AuthKind {
	case AuthKindNone, AuthKindGatewayToken:
		return true
	case AuthKindClaudeOAuth:
		return provider == ProviderAnthropic && cfg.GatewayToken != "" && cfg.AuthHeader != "" && !strings.EqualFold(cfg.AuthHeader, "authorization")
	default:
		return false
	}
}

// gatewayPath maps a proxy path to the gateway. The OpenAI route keeps the
// /v1 of OPENAI_BASE_URL in its path, while a gateway's base URL already
// ends where OPENAI_BASE_URL would, so /v1/responses becomes /responses. The
// Anthropic and Gemini routes append like ANTHROPIC_BASE_URL and
// GOOGLE_GEMINI_BASE_URL do.
func gatewayPath(cfg *SecretConfig, provider, path string) string {
	if cfg.Gateway && provider == ProviderOpenAI {
		return strings.TrimPrefix(path, "/v1")
	}
	return path
}
