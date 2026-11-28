// SPDX-License-Identifier: AGPL-3.0-only

package sandboxaccess

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	headerRelayWorkspace = "X-BotBox-Relay-Workspace"
	headerRelaySourceBot = "X-BotBox-Relay-Source-Bot"
	headerRelayDestBot   = "X-BotBox-Relay-Destination-Bot"
	headerRelayDestPort  = "X-BotBox-Relay-Destination-Port"
	// #nosec G101 -- HTTP header name constant, not a credential.
	headerRelayToken      = "X-BotBox-Relay-Token"
	defaultDialTimeout    = 5 * time.Second
	defaultRespHeaderWait = 30 * time.Second
	defaultRequestTimeout = 2 * time.Minute
	policyQueryTimeout    = 2 * time.Second
)

// RelayConfig configures the API-side narrow control-plane loopback HTTP relay.
type RelayConfig struct {
	Pool                  *pgxpool.Pool
	Dialer                compute.LoopbackDialer
	Secret                []byte
	Streams               *StreamRegistry
	Logger                *slog.Logger
	DialTimeout           time.Duration
	ResponseHeaderTimeout time.Duration
	RequestTimeout        time.Duration
	MaxRequestBodyBytes   int64
	MaxResponseBodyBytes  int64
}

// RelayServer terminates authenticated per-bot worker relay requests and forwards
// HTTP/1.1 traffic to an authorized destination sandbox's loopback port.
type RelayServer struct {
	cfg RelayConfig
}

// NewRelayServer validates cfg and constructs the internal sandbox relay handler.
func NewRelayServer(cfg RelayConfig) (*RelayServer, error) {
	if cfg.Pool == nil || cfg.Dialer == nil || len(cfg.Secret) == 0 {
		return nil, errors.New("sandbox relay requires pool, loopback dialer, and secret")
	}
	if cfg.Streams == nil {
		cfg.Streams = NewStreamRegistry()
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultDialTimeout
	}
	if cfg.ResponseHeaderTimeout <= 0 {
		cfg.ResponseHeaderTimeout = defaultRespHeaderWait
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaultRequestTimeout
	}
	if cfg.MaxRequestBodyBytes <= 0 {
		cfg.MaxRequestBodyBytes = MaxRequestBodyBytes
	}
	if cfg.MaxResponseBodyBytes <= 0 {
		cfg.MaxResponseBodyBytes = MaxResponseBodyBytes
	}
	return &RelayServer{cfg: cfg}, nil
}

// ServeHTTP authorizes and relays one HTTP request to an approved destination loopback port.
func (s *RelayServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	if r.Method == http.MethodConnect || strings.TrimSpace(r.Header.Get("Upgrade")) != "" {
		http.Error(w, "sandbox relay supports HTTP requests only", http.StatusForbidden)
		return
	}

	wsID, err := uuid.Parse(strings.TrimSpace(r.Header.Get(headerRelayWorkspace)))
	sourceID, srcErr := uuid.Parse(strings.TrimSpace(r.Header.Get(headerRelaySourceBot)))
	destID, dstErr := uuid.Parse(strings.TrimSpace(r.Header.Get(headerRelayDestBot)))
	port, portErr := strconv.Atoi(strings.TrimSpace(r.Header.Get(headerRelayDestPort)))
	token := r.Header.Get(headerRelayToken)
	if err != nil || srcErr != nil || dstErr != nil || portErr != nil || ValidatePort(port) != nil {
		http.Error(w, "invalid sandbox relay target", http.StatusBadRequest)
		return
	}
	if !VerifyBotRelayToken(s.cfg.Secret, wsID, sourceID, token) {
		http.Error(w, "sandbox relay authentication failed", http.StatusForbidden)
		return
	}

	policyCtx, policyCancel := context.WithTimeout(r.Context(), policyQueryTimeout)
	defer policyCancel()
	q := db.New(s.cfg.Pool)
	grant, err := q.GetSandboxHTTPGrantByRoute(policyCtx, db.GetSandboxHTTPGrantByRouteParams{
		WorkspaceID:      pgtype.UUID{Bytes: wsID, Valid: true},
		SourceBotID:      pgtype.UUID{Bytes: sourceID, Valid: true},
		DestinationBotID: pgtype.UUID{Bytes: destID, Valid: true},
		DestinationPort:  int32(port), // #nosec G109 G115 -- ValidatePort bounds port to 1..65535
		Protocol:         ProtocolHTTP,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "sandbox HTTP access forbidden", http.StatusForbidden)
		return
	}
	if err != nil {
		s.cfg.Logger.Warn("sandbox relay grant lookup failed",
			"workspace_id", wsID.String(),
			"source_bot_id", sourceID.String(),
			"destination_bot_id", destID.String(),
			"port", port,
			"err", err,
		)
		http.Error(w, "sandbox access policy unavailable", http.StatusServiceUnavailable)
		return
	}

	env, err := q.GetEnvironmentByWorkspaceAndBot(policyCtx, db.GetEnvironmentByWorkspaceAndBotParams{
		WorkspaceID: pgtype.UUID{Bytes: wsID, Valid: true},
		ID:          pgtype.UUID{Bytes: destID, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (env.Status != string(compute.StatusRunning) || strings.TrimSpace(env.EnvID) == "")) {
		http.Error(w, "destination sandbox is stopped", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		s.cfg.Logger.Warn("sandbox relay environment lookup failed",
			"workspace_id", wsID.String(),
			"destination_bot_id", destID.String(),
			"err", err,
		)
		http.Error(w, "destination sandbox unavailable", http.StatusServiceUnavailable)
		return
	}

	reqCtx, reqCancel := context.WithTimeout(r.Context(), s.cfg.RequestTimeout)
	defer reqCancel()

	closer := &multiCloser{}
	grantID := uuid.UUID(grant.ID.Bytes)
	handle := s.cfg.Streams.Register(grantID, wsID, sourceID, destID, reqCancel, closer)
	defer handle.Close()
	defer func() { _ = closer.Close() }()

	// Re-check immediately before dialing in case revocation happened concurrently.
	if handle.WasRevoked() {
		http.Error(w, "sandbox HTTP access revoked", http.StatusForbidden)
		return
	}

	outURL := *r.URL
	outURL.Scheme = "http"
	outURL.Host = FormatInternalHostPort(destID, port)

	var body io.ReadCloser
	if r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0 {
		body = http.MaxBytesReader(w, r.Body, s.cfg.MaxRequestBodyBytes)
	}
	// #nosec G704 -- destination host is bound to FormatInternalHostPort and dialed via LoopbackDialer after DB grant check.
	outReq, err := http.NewRequestWithContext(reqCtx, r.Method, outURL.String(), body)
	if err != nil {
		http.Error(w, "invalid HTTP request", http.StatusBadRequest)
		return
	}
	if r.ContentLength >= 0 {
		outReq.ContentLength = r.ContentLength
	}
	outReq.Host = FormatInternalHostPort(destID, port)
	copyRelayHeaders(outReq.Header, r.Header)

	var dialOnce sync.Once
	var dialErr error
	var dialedConn net.Conn
	transport := &http.Transport{
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: s.cfg.ResponseHeaderTimeout,
		DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			dialOnce.Do(func() {
				dCtx, dCancel := context.WithTimeout(dialCtx, s.cfg.DialTimeout)
				defer dCancel()
				c, dErr := s.cfg.Dialer.DialApprovedLoopback(dCtx, compute.EnvID(env.EnvID), port)
				if dErr != nil {
					dialErr = dErr
					return
				}
				closer.Add(c)
				if handle.WasRevoked() {
					_ = c.Close()
					dialErr = errors.New("sandbox grant revoked")
					return
				}
				dialedConn = c
			})
			if dialErr != nil {
				return nil, dialErr
			}
			if dialedConn == nil {
				return nil, errors.New("destination loopback connection unavailable")
			}
			return dialedConn, nil
		},
	}
	defer transport.CloseIdleConnections()

	resp, err := transport.RoundTrip(outReq)
	if err != nil {
		status := mapRelayErrorStatus(err, handle.WasRevoked())
		s.cfg.Logger.Info("sandbox relay request failed",
			"workspace_id", wsID.String(),
			"source_bot_id", sourceID.String(),
			"destination_bot_id", destID.String(),
			"port", port,
			"method", r.Method,
			"status", status,
			"latency_ms", time.Since(start).Milliseconds(),
		)
		switch status {
		case http.StatusForbidden:
			http.Error(w, "sandbox HTTP access revoked", status)
		case http.StatusServiceUnavailable:
			http.Error(w, "destination sandbox is stopped", status)
		case http.StatusGatewayTimeout:
			http.Error(w, "destination sandbox request timed out", status)
		default:
			http.Error(w, "destination application unavailable", http.StatusBadGateway)
		}
		return
	}
	defer resp.Body.Close() //nolint:errcheck // best-effort close on upstream response
	closer.Add(resp.Body)

	copyResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)

	limited := io.LimitReader(resp.Body, s.cfg.MaxResponseBodyBytes+1)
	written, copyErr := copyFlushing(w, limited)
	if copyErr == nil && written > s.cfg.MaxResponseBodyBytes {
		// Response exceeded bounded stream size; close upstream to avoid unbounded transfer.
		_ = closer.Close()
	}

	s.cfg.Logger.Info("sandbox relay request",
		"workspace_id", wsID.String(),
		"source_bot_id", sourceID.String(),
		"destination_bot_id", destID.String(),
		"port", port,
		"method", r.Method,
		"status", resp.StatusCode,
		"bytes", written,
		"latency_ms", time.Since(start).Milliseconds(),
	)
}

// FormatInternalHostPort formats the Host[:port] label for an internal destination bot and port.
func FormatInternalHostPort(destBotID uuid.UUID, port int) string {
	return net.JoinHostPort(destBotID.String()+InternalHostSuffix, strconv.Itoa(port))
}

func mapRelayErrorStatus(err error, revoked bool) int {
	if revoked {
		return http.StatusForbidden
	}
	if errors.Is(err, compute.ErrEnvironmentNotFound) || errors.Is(err, compute.ErrEnvironmentNotRunning) {
		return http.StatusServiceUnavailable
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

func copyRelayHeaders(dst, src http.Header) {
	hopByHop := hopByHopSet(src)
	for key, values := range src {
		canon := textproto.CanonicalMIMEHeaderKey(key)
		if hopByHop[canon] || isStrippedRelayHeader(canon) {
			continue
		}
		for _, v := range values {
			dst.Add(canon, v)
		}
	}
}

func copyResponseHeaders(dst, src http.Header) {
	hopByHop := hopByHopSet(src)
	for key, values := range src {
		canon := textproto.CanonicalMIMEHeaderKey(key)
		if hopByHop[canon] || canon == "Content-Length" {
			continue
		}
		for _, v := range values {
			dst.Add(canon, v)
		}
	}
}

func hopByHopSet(h http.Header) map[string]bool {
	out := map[string]bool{
		"Connection":          true,
		"Proxy-Connection":    true,
		"Keep-Alive":          true,
		"Proxy-Authenticate":  true,
		"Proxy-Authorization": true,
		"Te":                  true,
		"Trailer":             true,
		"Transfer-Encoding":   true,
		"Upgrade":             true,
	}
	for _, connVal := range h.Values("Connection") {
		for _, field := range strings.Split(connVal, ",") {
			if clean := textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(field)); clean != "" {
				out[clean] = true
			}
		}
	}
	return out
}

func isStrippedRelayHeader(canon string) bool {
	return strings.HasPrefix(canon, "X-Botbox-")
}

func copyFlushing(w http.ResponseWriter, src io.Reader) (int64, error) {
	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	var total int64
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			written, writeErr := w.Write(buf[:n])
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return total, nil
			}
			return total, readErr
		}
	}
}

type multiCloser struct {
	mu      sync.Mutex
	closers []io.Closer
	closed  bool
}

func (m *multiCloser) Add(c io.Closer) {
	if c == nil {
		return
	}
	m.mu.Lock()
	closed := m.closed
	if !closed {
		m.closers = append(m.closers, c)
	}
	m.mu.Unlock()
	if closed {
		_ = c.Close()
	}
}

func (m *multiCloser) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	items := m.closers
	m.closers = nil
	m.mu.Unlock()
	for _, c := range items {
		_ = c.Close()
	}
	return nil
}
