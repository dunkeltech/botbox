// SPDX-License-Identifier: AGPL-3.0-only

package sandboxaccess

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ProxyConfig configures the per-bot egress worker handler for internal sandbox HTTP requests.
type ProxyConfig struct {
	Pool                 *pgxpool.Pool
	WorkspaceID          uuid.UUID
	BotID                uuid.UUID
	RelayURL             string
	RelayToken           string
	Streams              *StreamRegistry
	Client               *http.Client
	Logger               *slog.Logger
	RequestTimeout       time.Duration
	WriteTimeout         time.Duration
	MaxRequestBodyBytes  int64
	MaxResponseBodyBytes int64
}

// ProxyHandler intercepts requests to *.sandbox.botbox.internal in the per-bot
// egress worker, enforces explicit grants fail-closed, and forwards approved HTTP
// traffic to the API's control-plane relay without falling back to public egress.
type ProxyHandler struct {
	cfg            ProxyConfig
	relay          *url.URL
	client         *http.Client
	streams        *StreamRegistry
	logger         *slog.Logger
	beforeRegister func() // optional test hook run between initial grant lookup and stream registration
}

// NewProxyHandler validates cfg and builds the per-bot sandbox HTTP proxy handler.
func NewProxyHandler(cfg ProxyConfig) (*ProxyHandler, error) {
	if cfg.Pool == nil || cfg.WorkspaceID == uuid.Nil || cfg.BotID == uuid.Nil {
		return nil, errors.New("sandbox proxy requires pool, workspace_id, and bot_id")
	}
	var relayURL *url.URL
	if strings.TrimSpace(cfg.RelayURL) != "" {
		parsed, err := url.Parse(strings.TrimSpace(cfg.RelayURL))
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, errors.New("invalid sandbox relay URL")
		}
		relayURL = parsed
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	streams := cfg.Streams
	if streams == nil {
		streams = NewStreamRegistry()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaultRequestTimeout
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = defaultWriteTimeout
	}
	if cfg.MaxRequestBodyBytes <= 0 {
		cfg.MaxRequestBodyBytes = MaxRequestBodyBytes
	}
	if cfg.MaxResponseBodyBytes <= 0 {
		cfg.MaxResponseBodyBytes = MaxResponseBodyBytes
	}
	return &ProxyHandler{
		cfg:     cfg,
		relay:   relayURL,
		client:  client,
		streams: streams,
		logger:  logger,
	}, nil
}

// Handles reports whether r targets the internal sandbox namespace and must never
// fall through to public egress.
func (h *ProxyHandler) Handles(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.URL != nil && r.URL.Host != "" && IsInternalHost(r.URL.Host) {
		return true
	}
	return IsInternalHost(r.Host)
}

// RevokeGrant immediately aborts any in-flight streams on this worker for grantID.
func (h *ProxyHandler) RevokeGrant(grantID uuid.UUID) {
	if h == nil || h.streams == nil {
		return
	}
	h.streams.RevokeGrant(grantID)
}

// ServeHTTP authorizes and forwards internal sandbox HTTP requests via the control-plane relay.
func (h *ProxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		http.Error(w, "internal sandbox access supports HTTP only", http.StatusForbidden)
		return
	}
	if r.URL == nil || (r.URL.Scheme != "" && !strings.EqualFold(r.URL.Scheme, "http")) {
		http.Error(w, "internal sandbox access supports HTTP only", http.StatusForbidden)
		return
	}
	if strings.TrimSpace(r.Header.Get("Upgrade")) != "" {
		http.Error(w, "internal sandbox access supports HTTP only", http.StatusForbidden)
		return
	}

	targetHost := r.Host
	if r.URL.Host != "" {
		targetHost = r.URL.Host
	}
	destBotID, port, err := ParseInternalTarget(targetHost)
	if err != nil {
		http.Error(w, "invalid internal sandbox target", http.StatusForbidden)
		return
	}

	policyCtx, policyCancel := context.WithTimeout(r.Context(), policyQueryTimeout)
	defer policyCancel()
	q := db.New(h.cfg.Pool)
	grant, err := q.GetSandboxHTTPGrantByRoute(policyCtx, db.GetSandboxHTTPGrantByRouteParams{
		WorkspaceID:      pgtype.UUID{Bytes: h.cfg.WorkspaceID, Valid: true},
		SourceBotID:      pgtype.UUID{Bytes: h.cfg.BotID, Valid: true},
		DestinationBotID: pgtype.UUID{Bytes: destBotID, Valid: true},
		DestinationPort:  int32(port), // #nosec G115 -- ValidatePort bounds port to 1..65535
		Protocol:         ProtocolHTTP,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "sandbox HTTP access forbidden", http.StatusForbidden)
		return
	}
	if err != nil {
		h.logger.Warn("sandbox proxy grant check failed",
			"workspace_id", h.cfg.WorkspaceID.String(),
			"source_bot_id", h.cfg.BotID.String(),
			"destination_bot_id", destBotID.String(),
			"port", port,
			"err", err,
		)
		http.Error(w, "sandbox access policy unavailable", http.StatusServiceUnavailable)
		return
	}

	if h.relay == nil || strings.TrimSpace(h.cfg.RelayToken) == "" {
		http.Error(w, "sandbox relay unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.ContentLength > h.cfg.MaxRequestBodyBytes {
		http.Error(w, "sandbox request exceeds size limit", http.StatusRequestEntityTooLarge)
		return
	}

	reqCtx, reqCancel := context.WithTimeout(r.Context(), h.cfg.RequestTimeout)
	defer reqCancel()

	if h.beforeRegister != nil {
		h.beforeRegister()
	}

	closer := &multiCloser{}
	grantID := uuid.UUID(grant.ID.Bytes)
	handle := h.streams.Register(grantID, h.cfg.WorkspaceID, h.cfg.BotID, destBotID, reqCancel, closer)
	defer handle.Close()
	defer func() { _ = closer.Close() }()

	if status, msg := recheckRegisteredGrant(r.Context(), q, handle, grant.ID, h.cfg.WorkspaceID, h.cfg.BotID, destBotID, port, h.logger); status != 0 {
		http.Error(w, msg, status)
		return
	}

	forwardURL := buildForwardURL(h.relay, r.URL)

	var requestTooLarge atomic.Bool
	body := limitRequestBody(w, r, h.cfg.MaxRequestBodyBytes, &requestTooLarge)
	// #nosec G704 -- forwardURL keeps scheme/host from pinned h.relay and only forwards request path/query.
	outReq, err := http.NewRequestWithContext(reqCtx, r.Method, forwardURL.String(), body)
	if err != nil {
		http.Error(w, "invalid HTTP request", http.StatusBadRequest)
		return
	}
	if r.ContentLength >= 0 {
		outReq.ContentLength = r.ContentLength
	}
	copyRelayHeaders(outReq.Header, r.Header)
	outReq.Header.Set(headerRelayWorkspace, h.cfg.WorkspaceID.String())
	outReq.Header.Set(headerRelaySourceBot, h.cfg.BotID.String())
	outReq.Header.Set(headerRelayDestBot, destBotID.String())
	outReq.Header.Set(headerRelayDestPort, strconv.Itoa(port))
	outReq.Header.Set(headerRelayToken, h.cfg.RelayToken)

	resp, err := h.client.Do(outReq) // #nosec G704 -- destination is the pinned control-plane relay URL, never caller-controlled
	if requestTooLarge.Load() {
		if resp != nil {
			_ = resp.Body.Close()
		}
		http.Error(w, "sandbox request exceeds size limit", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		if handle.WasRevoked() {
			http.Error(w, "sandbox HTTP access revoked", http.StatusForbidden)
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			http.Error(w, "destination sandbox request timed out", http.StatusGatewayTimeout)
			return
		}
		http.Error(w, "sandbox relay unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close() //nolint:errcheck // best-effort close on relay response
	closer.Add(resp.Body)

	maxResp := h.cfg.MaxResponseBodyBytes
	if maxResp <= 0 {
		maxResp = MaxResponseBodyBytes
	}
	_, rejectedBeforeHeader, abortedMidStream, copyErr := writeBoundedResponse(reqCtx, w, r.Method, resp, maxResp, h.cfg.WriteTimeout, closer)
	if rejectedBeforeHeader {
		if !errors.Is(copyErr, errResponseTooLarge) {
			if handle.WasRevoked() {
				http.Error(w, "sandbox HTTP access revoked", http.StatusForbidden)
			} else {
				http.Error(w, "destination application unavailable", http.StatusBadGateway)
			}
		}
		return
	}
	if abortedMidStream && r.Context().Value(http.ServerContextKey) != nil {
		panic(http.ErrAbortHandler)
	}
}

func buildForwardURL(base, incoming *url.URL) *url.URL {
	out := *base
	if incoming == nil {
		if out.Path == "" {
			out.Path = "/"
		}
		return &out
	}
	basePath := strings.TrimRight(base.Path, "/")
	reqPath := incoming.Path
	if reqPath == "" {
		reqPath = "/"
	} else if !strings.HasPrefix(reqPath, "/") {
		reqPath = "/" + reqPath
	}
	out.Path = basePath + reqPath

	if incoming.RawPath != "" || base.RawPath != "" {
		baseEscaped := strings.TrimRight(base.EscapedPath(), "/")
		reqEscaped := incoming.EscapedPath()
		if reqEscaped == "" {
			reqEscaped = "/"
		} else if !strings.HasPrefix(reqEscaped, "/") {
			reqEscaped = "/" + reqEscaped
		}
		out.RawPath = baseEscaped + reqEscaped
	} else {
		out.RawPath = ""
	}
	out.RawQuery = incoming.RawQuery
	return &out
}
