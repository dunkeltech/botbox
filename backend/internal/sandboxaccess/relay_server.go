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
	"sync/atomic"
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
	defaultWriteTimeout   = 30 * time.Second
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
	WriteTimeout          time.Duration
	MaxRequestBodyBytes   int64
	MaxResponseBodyBytes  int64
}

// RelayServer terminates authenticated per-bot worker relay requests and forwards
// HTTP/1.1 traffic to an authorized destination sandbox's loopback port.
type RelayServer struct {
	cfg            RelayConfig
	beforeRegister func() // optional test hook run between initial grant lookup and stream registration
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
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = defaultWriteTimeout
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

	if s.beforeRegister != nil {
		s.beforeRegister()
	}

	closer := &multiCloser{}
	grantID := uuid.UUID(grant.ID.Bytes)
	handle := s.cfg.Streams.Register(grantID, wsID, sourceID, destID, reqCancel, closer)
	defer handle.Close()
	defer func() { _ = closer.Close() }()

	// Re-verify the exact grant after registration so any revocation committed
	// before the stream entered the registry is rejected fail-closed.
	if status, msg := recheckRegisteredGrant(r.Context(), q, handle, grant.ID, wsID, sourceID, destID, port, s.cfg.Logger); status != 0 {
		http.Error(w, msg, status)
		return
	}

	outURL := *r.URL
	outURL.Scheme = "http"
	outURL.Host = FormatInternalHostPort(destID, port)
	if outURL.Path == "" && outURL.RawPath == "" {
		outURL.Path = "/"
	}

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

	maxResp := s.cfg.MaxResponseBodyBytes
	if maxResp <= 0 {
		maxResp = MaxResponseBodyBytes
	}
	written, rejectedBeforeHeader, abortedMidStream, copyErr := writeBoundedResponse(reqCtx, w, r.Method, resp, maxResp, s.cfg.WriteTimeout, closer)
	if rejectedBeforeHeader {
		status := http.StatusBadGateway
		if !errors.Is(copyErr, errResponseTooLarge) {
			status = mapRelayErrorStatus(copyErr, handle.WasRevoked())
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
		}
		s.cfg.Logger.Info("sandbox relay request rejected",
			"workspace_id", wsID.String(),
			"source_bot_id", sourceID.String(),
			"destination_bot_id", destID.String(),
			"port", port,
			"method", r.Method,
			"status", status,
			"err", copyErr,
			"latency_ms", time.Since(start).Milliseconds(),
		)
		return
	}
	if abortedMidStream {
		s.cfg.Logger.Info("sandbox relay response aborted",
			"workspace_id", wsID.String(),
			"source_bot_id", sourceID.String(),
			"destination_bot_id", destID.String(),
			"port", port,
			"method", r.Method,
			"status", resp.StatusCode,
			"bytes", written,
			"err", copyErr,
			"latency_ms", time.Since(start).Milliseconds(),
		)
		if r.Context().Value(http.ServerContextKey) != nil {
			panic(http.ErrAbortHandler)
		}
		return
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

var errResponseTooLarge = errors.New("destination response exceeds size limit")

func recheckRegisteredGrant(
	ctx context.Context,
	q *db.Queries,
	handle *Handle,
	grantID pgtype.UUID,
	wsID, sourceID, destID uuid.UUID,
	port int,
	logger *slog.Logger,
) (int, string) {
	if handle.WasRevoked() {
		return http.StatusForbidden, "sandbox HTTP access revoked"
	}
	recheckCtx, cancel := context.WithTimeout(ctx, policyQueryTimeout)
	defer cancel()
	row, err := q.GetSandboxHTTPGrantByWorkspaceAndID(recheckCtx, db.GetSandboxHTTPGrantByWorkspaceAndIDParams{
		WorkspaceID: pgtype.UUID{Bytes: wsID, Valid: true},
		ID:          grantID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return http.StatusForbidden, "sandbox HTTP access revoked"
	}
	if err != nil {
		logger.Warn("sandbox grant recheck failed",
			"workspace_id", wsID.String(),
			"source_bot_id", sourceID.String(),
			"destination_bot_id", destID.String(),
			"port", port,
			"err", err,
		)
		return http.StatusServiceUnavailable, "sandbox access policy unavailable"
	}
	if handle.WasRevoked() ||
		uuid.UUID(row.SourceBotID.Bytes) != sourceID ||
		uuid.UUID(row.DestinationBotID.Bytes) != destID ||
		int(row.DestinationPort) != port ||
		row.Protocol != ProtocolHTTP {
		return http.StatusForbidden, "sandbox HTTP access revoked"
	}
	return 0, ""
}

func copyResponseHeaders(dst, src http.Header, preserveContentLength bool) {
	hopByHop := hopByHopSet(src)
	for key, values := range src {
		canon := textproto.CanonicalMIMEHeaderKey(key)
		if hopByHop[canon] || (!preserveContentLength && canon == "Content-Length") {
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

type writeDeadlineCloser func() error

func (f writeDeadlineCloser) Close() error { return f() }

func nextWriteDeadline(ctx context.Context, timeout time.Duration) time.Time {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		return ctxDeadline
	}
	return deadline
}

func setWriteDeadlineControlled(rc *http.ResponseController, deadline time.Time) {
	// Best effort: some test recorders (e.g. httptest.ResponseRecorder) return http.ErrNotSupported.
	_ = rc.SetWriteDeadline(deadline)
}

func flushControlled(rc *http.ResponseController) error {
	if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

func writeBoundedResponse(
	ctx context.Context,
	w http.ResponseWriter,
	method string,
	resp *http.Response,
	maxBytes int64,
	writeTimeout time.Duration,
	closer *multiCloser,
) (written int64, rejectedBeforeHeader bool, abortedMidStream bool, err error) {
	if writeTimeout <= 0 {
		writeTimeout = defaultWriteTimeout
	}
	rc := http.NewResponseController(w)
	var active atomic.Bool
	active.Store(true)
	if closer != nil {
		// Unblock a stalled downstream Write/Flush immediately when revoked asynchronously.
		closer.Add(writeDeadlineCloser(func() error {
			if active.Load() {
				setWriteDeadlineControlled(rc, time.Now())
			}
			return nil
		}))
	}
	defer func() {
		active.Store(false)
		if !abortedMidStream {
			setWriteDeadlineControlled(rc, time.Time{})
		}
	}()

	if strings.EqualFold(method, http.MethodHead) {
		copyResponseHeaders(w.Header(), resp.Header, true)
		setWriteDeadlineControlled(rc, nextWriteDeadline(ctx, writeTimeout))
		w.WriteHeader(resp.StatusCode)
		return 0, false, false, nil
	}
	if resp.ContentLength > maxBytes {
		active.Store(false)
		if closer != nil {
			_ = closer.Close()
		}
		setWriteDeadlineControlled(rc, nextWriteDeadline(ctx, writeTimeout))
		http.Error(w, "destination response exceeds size limit", http.StatusBadGateway)
		return 0, true, false, errResponseTooLarge
	}
	if resp.ContentLength >= 0 {
		copyResponseHeaders(w.Header(), resp.Header, true)
		setWriteDeadlineControlled(rc, nextWriteDeadline(ctx, writeTimeout))
		w.WriteHeader(resp.StatusCode)
		streamed, streamErr := streamBoundedBody(ctx, w, rc, resp.Body, maxBytes, writeTimeout, 0)
		if streamErr != nil {
			active.Store(false)
			if closer != nil {
				_ = closer.Close()
			}
			return streamed, false, true, streamErr
		}
		return streamed, false, false, nil
	}

	probeSize := 32 * 1024
	if maxBytes+1 < int64(probeSize) {
		probeSize = int(maxBytes + 1)
	}
	if probeSize < 1 {
		probeSize = 1
	}
	firstBuf := make([]byte, probeSize)
	n, readErr := resp.Body.Read(firstBuf)
	if int64(n) > maxBytes {
		active.Store(false)
		if closer != nil {
			_ = closer.Close()
		}
		setWriteDeadlineControlled(rc, nextWriteDeadline(ctx, writeTimeout))
		http.Error(w, "destination response exceeds size limit", http.StatusBadGateway)
		return 0, true, false, errResponseTooLarge
	}
	if n == 0 && readErr != nil && !errors.Is(readErr, io.EOF) {
		active.Store(false)
		if closer != nil {
			_ = closer.Close()
		}
		return 0, true, false, readErr
	}

	copyResponseHeaders(w.Header(), resp.Header, false)
	setWriteDeadlineControlled(rc, nextWriteDeadline(ctx, writeTimeout))
	w.WriteHeader(resp.StatusCode)
	if n > 0 {
		setWriteDeadlineControlled(rc, nextWriteDeadline(ctx, writeTimeout))
		nw, writeErr := w.Write(firstBuf[:n])
		written += int64(nw)
		if writeErr != nil {
			active.Store(false)
			if closer != nil {
				_ = closer.Close()
			}
			return written, false, true, writeErr
		}
		setWriteDeadlineControlled(rc, nextWriteDeadline(ctx, writeTimeout))
		if flushErr := flushControlled(rc); flushErr != nil {
			active.Store(false)
			if closer != nil {
				_ = closer.Close()
			}
			return written, false, true, flushErr
		}
	}
	if errors.Is(readErr, io.EOF) {
		return written, false, false, nil
	}
	if readErr != nil {
		active.Store(false)
		if closer != nil {
			_ = closer.Close()
		}
		return written, false, true, readErr
	}
	more, streamErr := streamBoundedBody(ctx, w, rc, resp.Body, maxBytes, writeTimeout, written)
	written += more
	if streamErr != nil {
		active.Store(false)
		if closer != nil {
			_ = closer.Close()
		}
		return written, false, true, streamErr
	}
	return written, false, false, nil
}

func streamBoundedBody(
	ctx context.Context,
	w http.ResponseWriter,
	rc *http.ResponseController,
	src io.Reader,
	maxBytes int64,
	writeTimeout time.Duration,
	alreadyWritten int64,
) (int64, error) {
	buf := make([]byte, 32*1024)
	var added int64
	for {
		remaining := maxBytes - (alreadyWritten + added)
		if remaining <= 0 {
			var probe [1]byte
			n, readErr := src.Read(probe[:])
			if n > 0 {
				return added, errResponseTooLarge
			}
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return added, readErr
			}
			return added, nil
		}
		readCap := len(buf)
		if remaining+1 < int64(readCap) {
			readCap = int(remaining + 1)
		}
		n, readErr := src.Read(buf[:readCap])
		if n > 0 {
			limitReached := int64(n) > remaining
			toWrite := n
			if limitReached {
				toWrite = int(remaining)
			}
			if toWrite > 0 {
				setWriteDeadlineControlled(rc, nextWriteDeadline(ctx, writeTimeout))
				nw, writeErr := w.Write(buf[:toWrite])
				added += int64(nw)
				if writeErr != nil {
					return added, writeErr
				}
				setWriteDeadlineControlled(rc, nextWriteDeadline(ctx, writeTimeout))
				if flushErr := flushControlled(rc); flushErr != nil {
					return added, flushErr
				}
			}
			if limitReached {
				return added, errResponseTooLarge
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return added, nil
			}
			return added, readErr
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
