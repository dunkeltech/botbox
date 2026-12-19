// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
)

func (h *proxyHandler) forwardResponse(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	route proxyRoute,
	model string,
	cfg *SecretConfig,
	metered bool,
) Usage {
	plan := route.provider == ProviderOpenAIPlan || cfg.AuthKind == AuthKindOpenAIPlan
	stream := isEventStream(resp.Header.Get("Content-Type"))
	if plan {
		stream = planEventStream(resp)
	}
	if plan && (resp.StatusCode != http.StatusOK || !stream) {
		writePlanError(w, h.options.Logger, resp, cfg.SecretValue)
		return Usage{Known: resp.StatusCode >= 300 && resp.StatusCode < 500}
	}
	if cfg.Gateway && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		// Gateway tokens expire often. The proxy cannot tell from the body
		// whether the gateway token or a passed-through Claude login failed,
		// and the body may echo either, so one fixed message names both.
		h.audit(route, "token_rejected")
		writeError(w, h.options.Logger, resp.StatusCode, "llm_endpoint.token_rejected",
			"the AI gateway rejected the request credentials; a workspace admin must replace the gateway token or renew the Claude login")
		return Usage{Known: true}
	}
	if metered && resp.StatusCode >= 400 {
		// Provider error bodies may echo credentials or request headers.
		writeError(w, h.options.Logger, resp.StatusCode, "upstream_error", "model provider rejected request")
		return Usage{Known: resp.StatusCode < 500}
	}
	h.audit(route, "token_added")
	guarded := h.options.Guardrails != nil && resp.StatusCode >= 200 && resp.StatusCode < 300
	if guarded && !stream {
		return h.forwardGuardedJSON(ctx, w, resp, route, model, cfg, metered)
	}
	return h.forwardBody(ctx, w, resp, route, model, cfg, metered, stream, guarded, plan)
}

func (h *proxyHandler) forwardGuardedJSON(ctx context.Context, w http.ResponseWriter, resp *http.Response, route proxyRoute, model string, cfg *SecretConfig, metered bool) Usage {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelBodyBytes+1))
	if err != nil || len(body) > maxModelBodyBytes {
		writeError(w, h.options.Logger, http.StatusBadGateway, "upstream_error", "upstream response exceeds maximum size")
		return Usage{}
	}
	if cfg != nil && cfg.AuthKind == AuthKindGoogleCloudSA && cfg.SecretValue != "" && bytes.Contains(body, []byte(cfg.SecretValue)) {
		writeError(w, h.options.Logger, http.StatusBadGateway, "upstream_error", "upstream response rejected")
		return Usage{}
	}
	collector := newUsageCollector(resp.Header.Get("Content-Type"))
	if metered {
		_, _ = collector.Write(body)
	}
	decision, err := h.options.Guardrails.EvaluateOutputJSON(ctx, route.provider, model, route.path, body)
	if !h.allowGuardrailDecision(w, route, decision.Action, decision.Code, decision.Message, "LLM response blocked by workspace guardrail", err) {
		if metered {
			return collector.finish(true)
		}
		return Usage{}
	}
	if decision.Action == "redacted" && len(decision.Body) > 0 {
		body = decision.Body
	}
	if metered {
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	} else {
		copyHeaders(w.Header(), resp.Header)
		w.Header().Del("Content-Length")
	}
	w.WriteHeader(resp.StatusCode)
	_, copyErr := w.Write(body)
	if !metered {
		return Usage{}
	}
	if copyErr == nil && route.path == "/v1/messages/count_tokens" && resp.StatusCode == http.StatusOK {
		return Usage{Known: true}
	}
	// The body was read in full, so a client that left during the write still
	// leaves complete provider counts; result marks them for an estimate.
	return collector.result(copyErr == nil)
}

func (h *proxyHandler) forwardBody(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	route proxyRoute,
	model string,
	cfg *SecretConfig,
	metered, stream, guarded, plan bool,
) Usage {
	contentType := resp.Header.Get("Content-Type")
	if metered {
		if plan {
			contentType = "text/event-stream"
		}
		w.Header().Set("Content-Type", contentType)
	} else {
		copyHeaders(w.Header(), resp.Header)
	}
	w.WriteHeader(resp.StatusCode)
	var destination io.Writer = w
	if stream {
		// Flush small chunks so clients see live activity and cancellation.
		destination = flushingWriter{w}
	}
	var tokenGuard *tokenBlockingWriter
	if cfg != nil && cfg.AuthKind == AuthKindGoogleCloudSA && cfg.SecretValue != "" {
		tokenGuard = newTokenBlockingWriter(destination, []byte(cfg.SecretValue))
		destination = tokenGuard
	}
	var guardCloser io.WriteCloser
	if guarded && stream {
		guardCloser = h.options.Guardrails.WrapSSEOutput(ctx, route.provider, model, route.path, destination)
		if guardCloser != nil {
			destination = guardCloser
		}
	}
	var source io.Reader = resp.Body
	collector := newUsageCollector(contentType)
	if metered {
		source = io.TeeReader(resp.Body, collector)
	}
	var copyErr error
	if plan && cfg != nil {
		copyErr = copyPlanStream(destination, source, cfg.SecretValue)
	} else {
		_, copyErr = io.Copy(destination, source)
	}
	if guardCloser != nil {
		if closeErr := guardCloser.Close(); copyErr == nil {
			copyErr = closeErr
		}
	}
	if tokenGuard != nil {
		if flushErr := tokenGuard.Close(); copyErr == nil {
			copyErr = flushErr
		}
	}
	if copyErr != nil {
		h.options.Logger.Debug("stream upstream response interrupted", slog.String("provider", route.provider))
	}
	if route.provider == ProviderGoogle && errors.Is(copyErr, ErrStreamBlocked) {
		h.refuseNextGemini()
	}
	if !metered {
		return Usage{}
	}
	if copyErr == nil && route.path == "/v1/messages/count_tokens" && resp.StatusCode == http.StatusOK {
		return Usage{Known: true}
	}
	// CLIs such as Codex and Pi may close the connection right after decoding
	// the terminal event. A verified provider usage report remains authoritative
	// when only the trailing connection read fails.
	complete := copyErr == nil || (plan && collector.responsesUsageComplete) || collector.hasCompleteUsage()
	var usage Usage
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		usage = collector.result(complete)
	} else {
		usage = collector.finish(false)
	}
	if plan && !usage.Known {
		h.options.Logger.Warn("ChatGPT plan usage not confirmed",
			"stream_interrupted", copyErr != nil, "terminal_event_seen", collector.terminal,
			"usage_report_seen", collector.responsesUsageComplete, "invalid_usage", collector.invalid)
	}
	return usage
}

var errTokenEcho = errors.New("upstream echoed credential")

// tokenBlockingWriter holds back len(token)-1 trailing bytes across chunks so
// a server-side Bearer token can never be streamed out if echoed upstream.
type tokenBlockingWriter struct {
	dst   io.Writer
	token []byte
	tail  []byte
}

func newTokenBlockingWriter(dst io.Writer, token []byte) *tokenBlockingWriter {
	return &tokenBlockingWriter{dst: dst, token: token}
}

func (w *tokenBlockingWriter) Write(p []byte) (int, error) {
	combined := make([]byte, len(w.tail)+len(p))
	copy(combined, w.tail)
	copy(combined[len(w.tail):], p)
	if bytes.Contains(combined, w.token) {
		w.tail = nil
		return 0, errTokenEcho
	}
	keep := min(len(combined), len(w.token)-1)
	safeLen := len(combined) - keep
	if safeLen > 0 {
		if _, err := w.dst.Write(combined[:safeLen]); err != nil {
			return 0, err
		}
	}
	w.tail = append(w.tail[:0], combined[safeLen:]...)
	return len(p), nil
}

func (w *tokenBlockingWriter) Close() error {
	if len(w.tail) == 0 {
		return nil
	}
	if bytes.Contains(w.tail, w.token) {
		w.tail = nil
		return errTokenEcho
	}
	_, err := w.dst.Write(w.tail)
	w.tail = nil
	return err
}
