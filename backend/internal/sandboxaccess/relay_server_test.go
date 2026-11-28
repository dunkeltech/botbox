// SPDX-License-Identifier: AGPL-3.0-only

package sandboxaccess

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fakeLoopbackDialer struct {
	mu         sync.Mutex
	targets    map[string]string
	dials      atomic.Int32
	atCapacity atomic.Bool
}

func (f *fakeLoopbackDialer) set(envID string, addr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.targets == nil {
		f.targets = make(map[string]string)
	}
	f.targets[envID] = addr
}

func (f *fakeLoopbackDialer) DialApprovedLoopback(_ context.Context, envID compute.EnvID, _ int, _ time.Duration) (net.Conn, error) {
	f.dials.Add(1)
	if f.atCapacity.Load() {
		return nil, compute.ErrLoopbackCapacity
	}
	f.mu.Lock()
	addr := f.targets[string(envID)]
	f.mu.Unlock()
	if addr == "" {
		return nil, errors.New("missing dial target")
	}
	return net.DialTimeout("tcp", addr, 2*time.Second)
}

func seedRelayTestGrant(
	t *testing.T,
	pool *pgxpool.Pool,
	destAddr string,
) (wsID, sourceID, destID uuid.UUID, grantID uuid.UUID, dialer *fakeLoopbackDialer) {
	t.Helper()
	ctx := context.Background()
	wsID = uuid.New()
	sourceID = uuid.New()
	destID = uuid.New()

	if _, err := pool.Exec(ctx, `INSERT INTO workspaces (id, name, slug) VALUES ($1, 'Sandbox Test WS', $2)`, wsID, "sb-ws-"+wsID.String()[:8]); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	for _, b := range []struct {
		id   uuid.UUID
		name string
		seed string
	}{
		{sourceID, "BotA", "bota-" + sourceID.String()[:8]},
		{destID, "BotB", "botb-" + destID.String()[:8]},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO bots (id, workspace_id, name, avatar_seed, llm_mode, llm_provider, llm_model)
			VALUES ($1, $2, $3, $4, 'cli', 'claude', 'sonnet')
		`, b.id, wsID, b.name, b.seed); err != nil {
			t.Fatalf("insert bot %s: %v", b.name, err)
		}
	}

	q := db.New(pool)
	envID := "env-" + destID.String()[:8]
	if _, err := q.UpsertEnvironment(ctx, db.UpsertEnvironmentParams{
		BotID:     pgtype.UUID{Bytes: destID, Valid: true},
		Driver:    "docker",
		EnvID:     envID,
		Status:    string(compute.StatusRunning),
		Image:     "botbox/sandbox:dev",
		CpuMillis: 2000,
		MemoryMib: 2048,
		VolumeRef: "vol-" + destID.String(),
		StartedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
	}); err != nil {
		t.Fatalf("UpsertEnvironment: %v", err)
	}

	grant, err := q.CreateSandboxHTTPGrant(ctx, db.CreateSandboxHTTPGrantParams{
		WorkspaceID:      pgtype.UUID{Bytes: wsID, Valid: true},
		SourceBotID:      pgtype.UUID{Bytes: sourceID, Valid: true},
		DestinationBotID: pgtype.UUID{Bytes: destID, Valid: true},
		DestinationPort:  8080,
		Protocol:         ProtocolHTTP,
	})
	if err != nil {
		t.Fatalf("CreateSandboxHTTPGrant: %v", err)
	}
	grantID = uuid.UUID(grant.ID.Bytes)

	dialer = &fakeLoopbackDialer{}
	if destAddr != "" {
		dialer.set(envID, destAddr)
	}
	return wsID, sourceID, destID, grantID, dialer
}

func TestRelayAndProxyRecheckGrantAfterStreamRegistration(t *testing.T) {
	pool := pgtest.Open(t)
	wsID, sourceID, destID, grantID, dialer := seedRelayTestGrant(t, pool, "127.0.0.1:1")
	secret := DeriveRelaySecret("race-secret")
	relayStreams := NewStreamRegistry()

	relaySrv, err := NewRelayServer(RelayConfig{
		Pool:    pool,
		Dialer:  dialer,
		Secret:  secret,
		Streams: relayStreams,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	// Simulate revocation committing after initial grant lookup and before stream registration,
	// so RevokeGrant observes no active stream yet.
	relaySrv.beforeRegister = func() {
		q := db.New(pool)
		_, _ = q.DeleteSandboxHTTPGrant(context.Background(), db.DeleteSandboxHTTPGrantParams{
			WorkspaceID: pgtype.UUID{Bytes: wsID, Valid: true},
			ID:          pgtype.UUID{Bytes: grantID, Valid: true},
		})
		relayStreams.RevokeGrant(grantID)
	}

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/check", nil)
	req.Header.Set(headerRelayWorkspace, wsID.String())
	req.Header.Set(headerRelaySourceBot, sourceID.String())
	req.Header.Set(headerRelayDestBot, destID.String())
	req.Header.Set(headerRelayDestPort, "8080")
	req.Header.Set(headerRelayToken, BotRelayToken(secret, wsID, sourceID))
	rec := httptest.NewRecorder()
	relaySrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("RelayServer post-register revocation status = %d, want 403", rec.Code)
	}
	if dialer.dials.Load() != 0 {
		t.Fatalf("expected 0 loopback dials after post-register revocation, got %d", dialer.dials.Load())
	}

	// Same race window on the egress worker ProxyHandler before forwarding to the relay.
	ws2, src2, dst2, grant2, _ := seedRelayTestGrant(t, pool, "")
	var relayHits atomic.Int32
	fakeRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		relayHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer fakeRelay.Close()

	proxyStreams := NewStreamRegistry()
	proxyHandler, err := NewProxyHandler(ProxyConfig{
		Pool:        pool,
		WorkspaceID: ws2,
		BotID:       src2,
		RelayURL:    fakeRelay.URL,
		RelayToken:  BotRelayToken(secret, ws2, src2),
		Streams:     proxyStreams,
	})
	if err != nil {
		t.Fatalf("NewProxyHandler: %v", err)
	}
	proxyHandler.beforeRegister = func() {
		q := db.New(pool)
		_, _ = q.DeleteSandboxHTTPGrant(context.Background(), db.DeleteSandboxHTTPGrantParams{
			WorkspaceID: pgtype.UUID{Bytes: ws2, Valid: true},
			ID:          pgtype.UUID{Bytes: grant2, Valid: true},
		})
		proxyStreams.RevokeGrant(grant2)
	}

	proxyReq := httptest.NewRequest(http.MethodGet, FormatInternalURL(dst2, 8080)+"/check", nil)
	proxyRec := httptest.NewRecorder()
	proxyHandler.ServeHTTP(proxyRec, proxyReq)
	if proxyRec.Code != http.StatusForbidden {
		t.Fatalf("ProxyHandler post-register revocation status = %d, want 403", proxyRec.Code)
	}
	if relayHits.Load() != 0 {
		t.Fatalf("expected 0 relay hits after post-register revocation, got %d", relayHits.Load())
	}
}

func TestSandboxHTTPRequestForwarding(t *testing.T) {
	const proxyLimit = 1024
	const relayLimit = 2048
	type requestHeaders struct {
		host, forwarded, forwardedHost, forwardedProto, forwardedFor string
	}
	headers := make(chan requestHeaders, 1)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/preview" {
			headers <- requestHeaders{
				host:           r.Host,
				forwarded:      r.Header.Get("Forwarded"),
				forwardedHost:  r.Header.Get("X-Forwarded-Host"),
				forwardedProto: r.Header.Get("X-Forwarded-Proto"),
				forwardedFor:   r.Header.Get("X-Forwarded-For"),
			}
		}
		if _, err := io.Copy(io.Discard, r.Body); err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer app.Close()

	pool := pgtest.Open(t)
	ws, src, dst, _, dialer := seedRelayTestGrant(t, pool, strings.TrimPrefix(app.URL, "http://"))
	secret := DeriveRelaySecret("request-limit-secret")
	token := BotRelayToken(secret, ws, src)
	relay, err := NewRelayServer(RelayConfig{Pool: pool, Dialer: dialer, Secret: secret, MaxRequestBodyBytes: relayLimit})
	if err != nil {
		t.Fatal(err)
	}
	relayHTTP := httptest.NewServer(relay)
	defer relayHTTP.Close()
	proxy, err := NewProxyHandler(ProxyConfig{
		Pool: pool, WorkspaceID: ws, BotID: src,
		RelayURL: relayHTTP.URL, RelayToken: token, MaxRequestBodyBytes: proxyLimit,
	})
	if err != nil {
		t.Fatal(err)
	}
	proxyHTTP := httptest.NewServer(proxy)
	defer proxyHTTP.Close()
	proxyURL, err := url.Parse(proxyHTTP.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxyClient := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	defer proxyClient.CloseIdleConnections()
	proxyTarget := FormatInternalURL(dst, 8080)
	relayClient := relayHTTP.Client()

	checkStatus := func(t *testing.T, client *http.Client, req *http.Request, want int) {
		t.Helper()
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != want {
			data, err := io.ReadAll(resp.Body)
			t.Fatalf("status = %d, want %d, body = %q, read error = %v", resp.StatusCode, want, data, err)
		}
	}
	t.Run("preview host", func(t *testing.T) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, proxyTarget+"/preview", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Forwarded", "host=forged.example")
		req.Header.Set("X-Forwarded-Host", "forged.example")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-For", "192.0.2.1")
		checkStatus(t, proxyClient, req, http.StatusNoContent)
		want := requestHeaders{
			host: "127.0.0.1:8080", forwardedHost: FormatInternalHostPort(dst, 8080), forwardedProto: "http",
		}
		select {
		case got := <-headers:
			if got != want {
				t.Fatalf("application headers = %+v, want %+v", got, want)
			}
		default:
			t.Fatal("application did not receive the preview request")
		}
	})
	for _, endpoint := range []struct {
		name   string
		client *http.Client
		target string
		limit  int
	}{
		{"proxy", proxyClient, proxyTarget, proxyLimit},
		{"relay", relayClient, relayHTTP.URL, relayLimit},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			for _, tc := range []struct {
				name    string
				size    int
				chunked bool
				want    int
			}{
				{"exact limit", endpoint.limit, false, http.StatusNoContent},
				{"known oversized", endpoint.limit + 1, false, http.StatusRequestEntityTooLarge},
				{"chunked oversized", endpoint.limit + 1, true, http.StatusRequestEntityTooLarge},
			} {
				t.Run(tc.name, func(t *testing.T) {
					req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint.target+"/upload", strings.NewReader(strings.Repeat("x", tc.size)))
					if err != nil {
						t.Fatal(err)
					}
					if tc.chunked {
						req.ContentLength = -1
					}
					if endpoint.client == relayClient {
						req.Header.Set(headerRelayWorkspace, ws.String())
						req.Header.Set(headerRelaySourceBot, src.String())
						req.Header.Set(headerRelayDestBot, dst.String())
						req.Header.Set(headerRelayDestPort, "8080")
						req.Header.Set(headerRelayToken, token)
					}
					dials := dialer.dials.Load()
					checkStatus(t, endpoint.client, req, tc.want)
					if tc.want == http.StatusRequestEntityTooLarge && !tc.chunked && dialer.dials.Load() != dials {
						t.Fatal("known oversized request dialed the application")
					}
				})
			}
		})
	}
	t.Run("destination at capacity", func(t *testing.T) {
		dialer.atCapacity.Store(true)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, proxyTarget+"/capacity", nil)
		if err != nil {
			t.Fatal(err)
		}
		checkStatus(t, proxyClient, req, http.StatusTooManyRequests)
	})
}

func TestRelayAndProxySurfaceOversizedResponses(t *testing.T) {
	const limit = 128

	var gateMu sync.Mutex
	gates := make(map[string]chan struct{})
	registerGate := func(id string) chan struct{} {
		ch := make(chan struct{})
		gateMu.Lock()
		gates[id] = ch
		gateMu.Unlock()
		return ch
	}

	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/exact":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat("a", limit)))
		case "/known-large":
			body := strings.Repeat("b", limit+72)
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Length", "200")
			_, _ = w.Write([]byte(body))
		case "/single-chunk-large":
			w.Header().Set("Content-Type", "text/plain")
			if flusher, ok := w.(http.Flusher); ok {
				w.WriteHeader(http.StatusOK)
				flusher.Flush()
			}
			_, _ = w.Write([]byte(strings.Repeat("c", limit+72)))
		case "/multi-chunk-large":
			gateMu.Lock()
			gate := gates[r.URL.Query().Get("id")]
			gateMu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte(strings.Repeat("d", 64)))
			flusher.Flush()
			if gate != nil {
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
			}
			_, _ = w.Write([]byte(strings.Repeat("e", 100)))
			flusher.Flush()
		default:
			http.NotFound(w, r)
		}
	}))
	defer app.Close()

	pool := pgtest.Open(t)
	destAddr := strings.TrimPrefix(app.URL, "http://")
	wsID, sourceID, destID, _, dialer := seedRelayTestGrant(t, pool, destAddr)
	secret := DeriveRelaySecret("limit-secret")

	relayHandler, err := NewRelayServer(RelayConfig{
		Pool:                 pool,
		Dialer:               dialer,
		Secret:               secret,
		MaxResponseBodyBytes: limit,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	relayHTTP := httptest.NewServer(relayHandler)
	defer relayHTTP.Close()

	proxyHandler, err := NewProxyHandler(ProxyConfig{
		Pool:                 pool,
		WorkspaceID:          wsID,
		BotID:                sourceID,
		RelayURL:             relayHTTP.URL,
		RelayToken:           BotRelayToken(secret, wsID, sourceID),
		MaxResponseBodyBytes: limit,
	})
	if err != nil {
		t.Fatalf("NewProxyHandler: %v", err)
	}
	proxyHTTP := httptest.NewServer(proxyHandler)
	defer proxyHTTP.Close()

	proxyURL, _ := url.Parse(proxyHTTP.URL)
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
	}
	targetBase := FormatInternalURL(destID, 8080)

	// 1. Exact limit succeeds with all 128 bytes.
	respExact, err := client.Get(targetBase + "/exact")
	if err != nil {
		t.Fatalf("exact GET: %v", err)
	}
	exactBody, exactErr := io.ReadAll(respExact.Body)
	_ = respExact.Body.Close()
	if respExact.StatusCode != http.StatusOK || exactErr != nil || len(exactBody) != limit {
		t.Fatalf("exact response status=%d len=%d err=%v", respExact.StatusCode, len(exactBody), exactErr)
	}

	// 2. Known Content-Length > limit is rejected with 502 before headers.
	respKnown, err := client.Get(targetBase + "/known-large")
	if err != nil {
		t.Fatalf("known-large GET: %v", err)
	}
	_, _ = io.ReadAll(respKnown.Body)
	_ = respKnown.Body.Close()
	if respKnown.StatusCode != http.StatusBadGateway {
		t.Fatalf("known-large status = %d, want 502", respKnown.StatusCode)
	}

	// 3. Single-write unknown-length oversized payload fails visibly with either 502 before headers
	// or a non-nil mid-stream read error (never 200 OK with clean EOF and silent truncation).
	respSingle, err := client.Get(targetBase + "/single-chunk-large")
	if err != nil {
		t.Fatalf("single-chunk-large GET: %v", err)
	}
	singleBody, singleErr := io.ReadAll(respSingle.Body)
	_ = respSingle.Body.Close()
	if respSingle.StatusCode == http.StatusOK && singleErr == nil {
		t.Fatalf("single-chunk-large silently succeeded with %d bytes and nil err", len(singleBody))
	}
	if len(singleBody) > limit {
		t.Fatalf("single-chunk-large exceeded limit: got %d > %d", len(singleBody), limit)
	}

	// 4. Multi-chunk stream that exceeds limit mid-transfer MUST commit 200 + chunk 1 first,
	// then return a read error and <= limit bytes once chunk 2 is released.
	proxyGate := registerGate("proxy")
	var proxyGateOnce sync.Once
	closeProxyGate := func() { proxyGateOnce.Do(func() { close(proxyGate) }) }
	defer closeProxyGate()

	respMulti, err := client.Get(targetBase + "/multi-chunk-large?id=proxy")
	if err != nil {
		t.Fatalf("multi-chunk-large GET: %v", err)
	}
	if respMulti.StatusCode != http.StatusOK {
		_ = respMulti.Body.Close()
		t.Fatalf("multi-chunk-large status = %d, want 200 after chunk 1", respMulti.StatusCode)
	}
	first64 := make([]byte, 64)
	if _, rErr := io.ReadFull(respMulti.Body, first64); rErr != nil {
		_ = respMulti.Body.Close()
		t.Fatalf("multi-chunk-large chunk 1 read: %v", rErr)
	}
	closeProxyGate()
	restMulti, multiErr := io.ReadAll(respMulti.Body)
	_ = respMulti.Body.Close()
	if multiErr == nil {
		t.Fatalf("multi-chunk-large returned clean EOF (len=%d) instead of transfer failure", len(first64)+len(restMulti))
	}
	if len(first64)+len(restMulti) > limit {
		t.Fatalf("multi-chunk-large exceeded limit: got %d > %d", len(first64)+len(restMulti), limit)
	}

	// Also verify direct RelayServer behavior deterministically on /multi-chunk-large.
	directGate := registerGate("direct")
	var directGateOnce sync.Once
	closeDirectGate := func() { directGateOnce.Do(func() { close(directGate) }) }
	defer closeDirectGate()

	directReq, _ := http.NewRequest(http.MethodGet, relayHTTP.URL+"/multi-chunk-large?id=direct", nil)
	directReq.Header.Set(headerRelayWorkspace, wsID.String())
	directReq.Header.Set(headerRelaySourceBot, sourceID.String())
	directReq.Header.Set(headerRelayDestBot, destID.String())
	directReq.Header.Set(headerRelayDestPort, "8080")
	directReq.Header.Set(headerRelayToken, BotRelayToken(secret, wsID, sourceID))
	directResp, err := http.DefaultClient.Do(directReq)
	if err != nil {
		t.Fatalf("direct relay GET: %v", err)
	}
	if directResp.StatusCode != http.StatusOK {
		_ = directResp.Body.Close()
		t.Fatalf("direct relay status = %d, want 200 after chunk 1", directResp.StatusCode)
	}
	directFirst64 := make([]byte, 64)
	if _, rErr := io.ReadFull(directResp.Body, directFirst64); rErr != nil {
		_ = directResp.Body.Close()
		t.Fatalf("direct relay chunk 1 read: %v", rErr)
	}
	closeDirectGate()
	directRest, directErr := io.ReadAll(directResp.Body)
	_ = directResp.Body.Close()
	if directErr == nil {
		t.Fatalf("direct relay returned clean EOF (len=%d) instead of transfer failure", len(directFirst64)+len(directRest))
	}
	if len(directFirst64)+len(directRest) > limit {
		t.Fatalf("direct relay exceeded limit: got %d > %d", len(directFirst64)+len(directRest), limit)
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
	beforeSet func(time.Time)
}

func (w *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.beforeSet(deadline)
	w.deadlines = append(w.deadlines, deadline)
	return nil
}

type cancelingBody struct {
	io.Reader
	cancel func()
}

func (b cancelingBody) Read(p []byte) (int, error) {
	b.cancel()
	return b.Reader.Read(p)
}

func TestWriteBoundedResponseStopsBeforeWritingBufferedDataAfterRevocation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := httptest.NewRecorder()
	closer := &multiCloser{}
	resp := &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: 5,
		Body: io.NopCloser(cancelingBody{Reader: strings.NewReader("chunk"), cancel: func() {
			cancel()
			_ = closer.Close()
		}}),
	}

	written, rejected, aborted, err := writeBoundedResponse(ctx, w, http.MethodGet, resp, 128, time.Minute, closer)
	if written != 0 || rejected || !aborted || !errors.Is(err, context.Canceled) || w.Body.Len() != 0 {
		t.Fatalf("revoked response wrote %d bytes, rejected=%v aborted=%v err=%v body=%q", written, rejected, aborted, err, w.Body.String())
	}
}

func TestWriteBoundedResponseWaitsForDeadlineCallbackBeforeReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		expiring := make(chan struct{})
		allowExpiration := make(chan struct{})
		w := &deadlineRecorder{
			ResponseRecorder: httptest.NewRecorder(),
			beforeSet: func(deadline time.Time) {
				if !deadline.IsZero() && !deadline.After(time.Now()) {
					close(expiring)
					<-allowExpiration
				}
			},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body: io.NopCloser(cancelingBody{Reader: strings.NewReader(""), cancel: func() {
				cancel()
				<-expiring
			}}),
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _, _, _ = writeBoundedResponse(ctx, w, http.MethodGet, resp, 128, time.Minute, &multiCloser{})
		}()
		<-expiring
		synctest.Wait()
		select {
		case <-done:
			t.Error("response finished with its deadline callback still running")
		default:
		}
		close(allowExpiration)
		<-done
		if len(w.deadlines) != 3 || !w.deadlines[len(w.deadlines)-1].IsZero() {
			t.Fatalf("expected arm, expire, then clear before connection reuse, got %v", w.deadlines)
		}
	})
}

func TestProxyHandlerWriteDeadlineUnblocksStalledClient(t *testing.T) {
	stopApp := make(chan struct{})
	var stopOnce sync.Once
	closeApp := func() { stopOnce.Do(func() { close(stopApp) }) }
	defer closeApp()

	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		flusher, _ := w.(http.Flusher)
		chunk := make([]byte, 64*1024)
		for {
			select {
			case <-r.Context().Done():
				return
			case <-stopApp:
				return
			default:
			}
			if _, wErr := w.Write(chunk); wErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer app.Close()

	pool := pgtest.Open(t)
	destAddr := strings.TrimPrefix(app.URL, "http://")
	wsID, sourceID, destID, _, dialer := seedRelayTestGrant(t, pool, destAddr)
	secret := DeriveRelaySecret("write-timeout-secret")

	relayHandler, err := NewRelayServer(RelayConfig{
		Pool:           pool,
		Dialer:         dialer,
		Secret:         secret,
		RequestTimeout: 10 * time.Second,
		WriteTimeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	relayHTTP := httptest.NewServer(relayHandler)
	defer relayHTTP.Close()

	proxyHandler, err := NewProxyHandler(ProxyConfig{
		Pool:                 pool,
		WorkspaceID:          wsID,
		BotID:                sourceID,
		RelayURL:             relayHTTP.URL,
		RelayToken:           BotRelayToken(secret, wsID, sourceID),
		RequestTimeout:       10 * time.Second,
		WriteTimeout:         150 * time.Millisecond,
		MaxResponseBodyBytes: 64 << 20,
	})
	if err != nil {
		t.Fatalf("NewProxyHandler: %v", err)
	}

	var doneOnce sync.Once
	handlerDone := make(chan struct{})
	proxyHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer doneOnce.Do(func() { close(handlerDone) })
		proxyHandler.ServeHTTP(w, r)
	}))
	defer proxyHTTP.Close()

	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(proxyHTTP.URL, "http://"), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Send proxy GET request and stop reading so OS socket buffers fill up.
	target := FormatInternalURL(destID, 8080) + "/stall"
	host := FormatInternalHostPort(destID, 8080)
	if _, err := io.WriteString(conn, "GET "+target+" HTTP/1.1\r\nHost: "+host+"\r\n\r\n"); err != nil {
		t.Fatalf("write raw request: %v", err)
	}

	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("ProxyHandler did not unblock stalled downstream client within write timeout")
	}
}
