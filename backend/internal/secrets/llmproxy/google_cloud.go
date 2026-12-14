// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// GoogleCloudPlaceholderToken is the synthetic GCE metadata access token presented
// by agy inside the sandbox when AGY_ADC_AUTH=true. The proxy replaces it with a
// short-lived Service Account Bearer token outside the sandbox.
const GoogleCloudPlaceholderToken = "botbox-placeholder-adc" //nolint:gosec // synthetic placeholder, not a credential

var vertexGeminiPath = regexp.MustCompile(`^/v1/projects/([a-z][a-z0-9-]{4,28}[a-z0-9])/locations/([a-z0-9-]{2,32})/publishers/google/models/([a-z0-9][a-z0-9.-]{0,99}):(streamGenerateContent|generateContent)$`)

// GoogleCloudProxy inspects Vertex AI Gemini requests from agy in AGY_ADC_AUTH mode,
// enforces the DB-configured Google Cloud project, swaps the placeholder token for a
// Service Account OAuth2 Bearer token, runs guardrails, and meters pay-per-use usage.
type GoogleCloudProxy struct {
	*proxyHandler
	exchanger     *GoogleCloudTokenExchanger
	projectForBot func(context.Context) (string, bool, error)
}

// NewGoogleCloudProxy builds a bot-scoped inspected Vertex AI handler.
func NewGoogleCloudProxy(
	botID string,
	resolve SecretResolver,
	exchanger *GoogleCloudTokenExchanger,
	projectForBot func(context.Context) (string, bool, error),
	opts Options,
) *GoogleCloudProxy {
	opts.botID = botID
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &GoogleCloudProxy{
		proxyHandler:  &proxyHandler{resolve: resolve, options: opts},
		exchanger:     exchanger,
		projectForBot: projectForBot,
	}
}

// ServeInspected handles TLS-terminated aiplatform.googleapis.com requests for google-cloud bots.
func (p *GoogleCloudProxy) ServeInspected(w http.ResponseWriter, r *http.Request, host string, transport http.RoundTripper) {
	if host != "aiplatform.googleapis.com" || r.Method != http.MethodPost || r.URL.RawPath != "" ||
		transport == nil || p.exchanger == nil || p.projectForBot == nil || p.resolve == nil ||
		p.options.Guardrails == nil || p.options.Admit == nil {
		writeError(w, p.options.Logger, http.StatusForbidden, "forbidden", "unsupported Google Cloud request")
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+GoogleCloudPlaceholderToken ||
		r.Header.Get("Content-Encoding") != "" || r.Header.Get("Upgrade") != "" {
		writeError(w, p.options.Logger, http.StatusForbidden, "forbidden", "invalid Google Cloud authorization")
		return
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" {
		writeError(w, p.options.Logger, http.StatusBadRequest, "validation_error", "invalid Google Cloud content type")
		return
	}
	pathProject, model, ok := parseVertexGeminiRoute(r.URL.Path, r.URL.RawQuery)
	if !ok {
		writeError(w, p.options.Logger, http.StatusForbidden, "forbidden", "unsupported Google Cloud endpoint")
		return
	}
	configuredProject, enabled, projErr := p.projectForBot(r.Context())
	if projErr != nil || !enabled || configuredProject == "" || pathProject != configuredProject {
		writeError(w, p.options.Logger, http.StatusForbidden, "forbidden", "Google Cloud project not permitted")
		return
	}

	route := proxyRoute{botID: p.options.botID, provider: ProviderGoogle, method: r.Method, path: r.URL.Path}
	if p.takeGeminiRefusal() {
		p.audit(route, "guardrail_blocked")
		writeError(w, p.options.Logger, http.StatusForbidden, "guardrail_blocked", "LLM response blocked by workspace guardrail")
		return
	}
	if p.options.CheckBudget != nil {
		if err := p.options.CheckBudget(r.Context(), p.options.workspaceID, p.options.botID); err != nil {
			statusCode, code, message := http.StatusServiceUnavailable, "budget_unavailable", "budget service unavailable"
			if errors.Is(err, ErrBudgetExceeded) {
				statusCode, code, message = http.StatusTooManyRequests, "budget_exceeded", "budget exhausted"
			}
			p.audit(route, code)
			writeError(w, p.options.Logger, statusCode, code, message)
			return
		}
	}

	body, ok := readVertexJSON(r.Body)
	if !ok || !validGeminiCandidateCount(body) {
		writeError(w, p.options.Logger, http.StatusBadRequest, "validation_error", "invalid Google Cloud model request")
		return
	}
	decision, err := p.options.Guardrails.EvaluateInput(r.Context(), ProviderGoogle, model, route.path, body)
	if !p.allowGuardrailDecision(w, route, decision.Action, decision.Code, decision.Message, "LLM request blocked by workspace guardrail", err) {
		return
	}
	if decision.Action == "redacted" && len(decision.Body) > 0 {
		body = decision.Body
		if !validGeminiCandidateCount(body) {
			writeError(w, p.options.Logger, http.StatusForbidden, "forbidden", "invalid Google Cloud model request")
			return
		}
	}

	cfg, err := p.resolve(r.Context(), p.options.botID, ProviderGoogleCloud)
	if err != nil || cfg == nil || cfg.AuthKind != AuthKindGoogleCloudSA || cfg.SecretValue == "" {
		p.audit(route, "blocked")
		writeError(w, p.options.Logger, http.StatusForbidden, "forbidden", "provider credential not configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()

	accessToken, err := p.exchanger.Exchange(ctx, cfg.SecretValue)
	if err != nil || accessToken == "" {
		p.audit(route, "upstream_error")
		writeError(w, p.options.Logger, http.StatusBadGateway, "upstream_error", "Google Cloud credential exchange failed")
		return
	}
	if containsToken(body, accessToken) {
		writeError(w, p.options.Logger, http.StatusBadRequest, "validation_error", "invalid Google Cloud request body")
		return
	}

	// Pay-per-use metering: subscriptionContextKey is explicitly false.
	ctx = context.WithValue(ctx, subscriptionContextKey{}, false)
	ctx = withContextProfile(ctx, route.path, body, r.Header)
	settle, permitted := p.admitRequest(ctx, w, route, model)
	if !permitted {
		return
	}
	var usage Usage
	defer func() {
		if settleErr := settle(usage); settleErr != nil {
			p.options.Logger.Warn("Google Cloud request accounting incomplete", "bot_id", route.botID)
		}
	}()

	target := url.URL{Scheme: "https", Host: host, Path: route.path, RawQuery: r.URL.RawQuery}
	send := func(token string) (*http.Response, bool) {
		out, err := http.NewRequestWithContext(ctx, r.Method, target.String(), bytes.NewReader(body))
		if err != nil {
			writeError(w, p.options.Logger, http.StatusBadGateway, "upstream_error", "failed to build Google Cloud request")
			return nil, false
		}
		out.Header.Set("Content-Type", "application/json")
		out.Header.Set("Authorization", "Bearer "+token)
		out.Header.Set("X-Goog-User-Project", configuredProject)
		for _, name := range []string{"Accept", "User-Agent", "X-Goog-Api-Client", "X-Goog-Ext-525006001-Bin", "X-Vertex-Ai-Labels"} {
			if value := r.Header.Get(name); value != "" {
				out.Header.Set(name, value)
			}
		}
		response, err := transport.RoundTrip(out)
		if err != nil {
			p.audit(route, "upstream_error")
			writeError(w, p.options.Logger, http.StatusBadGateway, "upstream_error", "Google Cloud upstream unavailable")
			return nil, false
		}
		return response, true
	}
	response, ok := send(accessToken)
	if !ok {
		return
	}
	// A 401 means Google no longer accepts the cached token, although the
	// cache still thinks it is valid (for example after the host slept, see
	// GoogleCloudTokenExchanger.Exchange). Retry once with a fresh token so
	// the turn does not fail; a second 401 goes back to the bot.
	if response.StatusCode == http.StatusUnauthorized {
		_ = response.Body.Close()
		p.exchanger.Invalidate(cfg.SecretValue, accessToken)
		accessToken, err = p.exchanger.Exchange(ctx, cfg.SecretValue)
		if err != nil || accessToken == "" {
			p.audit(route, "upstream_error")
			writeError(w, p.options.Logger, http.StatusBadGateway, "upstream_error", "Google Cloud credential exchange failed")
			return
		}
		if containsToken(body, accessToken) {
			writeError(w, p.options.Logger, http.StatusBadRequest, "validation_error", "invalid Google Cloud request body")
			return
		}
		if response, ok = send(accessToken); !ok {
			return
		}
	}
	defer func() { _ = response.Body.Close() }()

	usage = p.forwardResponse(ctx, w, response, route, model, &SecretConfig{AuthKind: AuthKindGoogleCloudSA, SecretValue: accessToken}, true)
}

func parseVertexGeminiRoute(path, rawQuery string) (project, model string, ok bool) {
	match := vertexGeminiPath.FindStringSubmatch(path)
	if match == nil {
		return "", "", false
	}
	switch match[4] {
	case "streamGenerateContent":
		if rawQuery != "alt=sse" {
			return "", "", false
		}
	case "generateContent":
		if rawQuery != "" {
			return "", "", false
		}
	default:
		return "", "", false
	}
	return match[1], match[3], true
}

func readVertexJSON(body io.Reader) ([]byte, bool) {
	if body == nil {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(body, maxModelBodyBytes+1))
	if err != nil || len(data) > maxModelBodyBytes {
		return nil, false
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || !json.Valid(data) {
		return nil, false
	}
	return data, true
}

func containsToken(body []byte, token string) bool {
	if bytes.Contains(body, []byte(token)) {
		return true
	}
	var decoded any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&decoded) != nil {
		return true
	}
	canonical, err := json.Marshal(decoded)
	return err != nil || bytes.Contains(canonical, []byte(token))
}
