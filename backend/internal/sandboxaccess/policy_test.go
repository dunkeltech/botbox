// SPDX-License-Identifier: AGPL-3.0-only

package sandboxaccess

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

func TestValidatePortAndProtocol(t *testing.T) {
	t.Parallel()

	for _, valid := range []int{1, 80, 443, 3000, 8080, 65535} {
		if err := ValidatePort(valid); err != nil {
			t.Fatalf("ValidatePort(%d) unexpected err = %v", valid, err)
		}
	}
	for _, invalid := range []int{-1, 0, 5900, 6080, 9090, 9091, 9222, 65536, 100000} {
		if err := ValidatePort(invalid); !errors.Is(err, ErrInvalidPort) {
			t.Fatalf("ValidatePort(%d) = %v, want ErrInvalidPort", invalid, err)
		}
	}

	if got, err := ValidateProtocol(""); err != nil || got != ProtocolHTTP {
		t.Fatalf("ValidateProtocol(\"\") = %q, %v", got, err)
	}
	if got, err := ValidateProtocol("HTTP"); err != nil || got != ProtocolHTTP {
		t.Fatalf("ValidateProtocol(\"HTTP\") = %q, %v", got, err)
	}
	if _, err := ValidateProtocol("tcp"); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("ValidateProtocol(\"tcp\") = %v, want ErrInvalidProtocol", err)
	}
}

func TestParseInternalTarget(t *testing.T) {
	t.Parallel()

	botID := uuid.New()
	gotID, gotPort, err := ParseInternalTarget(botID.String() + ".sandbox.botbox.internal:8080")
	if err != nil || gotID != botID || gotPort != 8080 {
		t.Fatalf("ParseInternalTarget valid = (%v, %d, %v)", gotID, gotPort, err)
	}

	gotID, gotPort, err = ParseInternalTarget(botID.String() + ".SANDBOX.BOTBOX.INTERNAL.")
	if err != nil || gotID != botID || gotPort != 80 {
		t.Fatalf("ParseInternalTarget default port = (%v, %d, %v)", gotID, gotPort, err)
	}

	for _, bad := range []string{
		"",
		"example.com:8080",
		"sandbox.botbox.internal:8080",
		"sub." + botID.String() + ".sandbox.botbox.internal:8080",
		"not-a-uuid.sandbox.botbox.internal:8080",
		uuid.Nil.String() + ".sandbox.botbox.internal:8080",
		botID.String() + ".sandbox.botbox.internal:9090",
		botID.String() + ".sandbox.botbox.internal:9222",
		botID.String() + ".sandbox.botbox.internal:6080",
		botID.String() + ".sandbox.botbox.internal:0",
		botID.String() + ".sandbox.botbox.internal:70000",
		botID.String() + ".sandbox.botbox.internal:abc",
	} {
		if _, _, err := ParseInternalTarget(bad); err == nil {
			t.Fatalf("ParseInternalTarget(%q) expected error, got nil", bad)
		}
	}
}

func TestBotRelayTokenAndStreamRegistry(t *testing.T) {
	t.Parallel()

	secret := DeriveRelaySecret("unit-test-seed")
	ws := uuid.New()
	botA := uuid.New()
	botB := uuid.New()
	tok := BotRelayToken(secret, ws, botA)
	if !VerifyBotRelayToken(secret, ws, botA, tok) {
		t.Fatal("expected valid token to verify")
	}
	if VerifyBotRelayToken(secret, ws, botB, tok) {
		t.Fatal("token verified for wrong bot")
	}
	if VerifyBotRelayToken(secret, uuid.New(), botA, tok) {
		t.Fatal("token verified for wrong workspace")
	}
	if VerifyBotRelayToken(secret, ws, botA, "tampered") {
		t.Fatal("tampered token verified")
	}

	reg := NewStreamRegistry()
	grantID := uuid.New()
	var closed atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	handle := reg.Register(grantID, ws, botA, botB, cancel, closerFunc(func() error {
		closed.Store(true)
		return nil
	}))
	if n := reg.RevokeGrant(grantID); n != 1 {
		t.Fatalf("RevokeGrant = %d, want 1", n)
	}
	if !handle.WasRevoked() || ctx.Err() == nil || !closed.Load() {
		t.Fatal("expected grant revocation to cancel context and close handle")
	}
	handle.Close()

	// Bot revocation covers both source and destination streams.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	reg.Register(uuid.New(), ws, botA, botB, cancel2, nil)
	if n := reg.RevokeBot(ws, botB); n != 1 || ctx2.Err() == nil {
		t.Fatalf("RevokeBot = %d, ctxErr = %v", n, ctx2.Err())
	}
}

func TestProxyHandlerRejectsConnectAndSpoofedTargets(t *testing.T) {
	t.Parallel()

	// ProxyHandler checks Handles() and CONNECT / scheme / target validation before touching Postgres.
	h := &ProxyHandler{}
	reqConnect := httptest.NewRequest(http.MethodConnect, "http://"+uuid.NewString()+".sandbox.botbox.internal:8080", nil)
	reqConnect.Host = uuid.NewString() + ".sandbox.botbox.internal:8080"
	if !h.Handles(reqConnect) {
		t.Fatal("expected ProxyHandler.Handles to intercept internal CONNECT")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, reqConnect)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CONNECT status = %d, want 403", rec.Code)
	}

	reqBadHost := httptest.NewRequest(http.MethodGet, "http://bad-host.sandbox.botbox.internal:8080/test", nil)
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBadHost)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("invalid target status = %d, want 403", recBad.Code)
	}

	reqUpgrade := httptest.NewRequest(http.MethodGet, "http://"+uuid.NewString()+".sandbox.botbox.internal:8080/ws", nil)
	reqUpgrade.Header.Set("Upgrade", "websocket")
	recUp := httptest.NewRecorder()
	h.ServeHTTP(recUp, reqUpgrade)
	if recUp.Code != http.StatusForbidden {
		t.Fatalf("upgrade status = %d, want 403", recUp.Code)
	}
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func TestRelayServerRejectsBadHeadersAndTokens(t *testing.T) {
	t.Parallel()

	secret := DeriveRelaySecret("relay-unit-secret")
	srv := &RelayServer{cfg: RelayConfig{Secret: secret}}

	// CONNECT rejected
	recConnect := httptest.NewRecorder()
	srv.ServeHTTP(recConnect, httptest.NewRequest(http.MethodConnect, "http://example.com", nil))
	if recConnect.Code != http.StatusForbidden {
		t.Fatalf("relay CONNECT = %d, want 403", recConnect.Code)
	}

	// Upgrade rejected
	reqUp := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/ws", nil)
	reqUp.Header.Set("Upgrade", "websocket")
	recUp := httptest.NewRecorder()
	srv.ServeHTTP(recUp, reqUp)
	if recUp.Code != http.StatusForbidden {
		t.Fatalf("relay Upgrade = %d, want 403", recUp.Code)
	}

	// Reserved port rejected
	reqReserved := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/health", nil)
	reqReserved.Header.Set(headerRelayWorkspace, uuid.NewString())
	reqReserved.Header.Set(headerRelaySourceBot, uuid.NewString())
	reqReserved.Header.Set(headerRelayDestBot, uuid.NewString())
	reqReserved.Header.Set(headerRelayDestPort, "9090")
	reqReserved.Header.Set(headerRelayToken, "invalid")
	recRes := httptest.NewRecorder()
	srv.ServeHTTP(recRes, reqReserved)
	if recRes.Code != http.StatusBadRequest {
		t.Fatalf("relay reserved port = %d, want 400", recRes.Code)
	}

	// Invalid token rejected with 403
	reqBadTok := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/health", nil)
	reqBadTok.Header.Set(headerRelayWorkspace, uuid.NewString())
	reqBadTok.Header.Set(headerRelaySourceBot, uuid.NewString())
	reqBadTok.Header.Set(headerRelayDestBot, uuid.NewString())
	reqBadTok.Header.Set(headerRelayDestPort, "8080")
	reqBadTok.Header.Set(headerRelayToken, "deadbeef")
	recTok := httptest.NewRecorder()
	srv.ServeHTTP(recTok, reqBadTok)
	if recTok.Code != http.StatusForbidden {
		t.Fatalf("relay bad token = %d, want 403", recTok.Code)
	}
}

func TestBuildForwardURLPreservesPercentEncoding(t *testing.T) {
	t.Parallel()

	base, err := url.Parse("http://127.0.0.1:8086")
	if err != nil {
		t.Fatalf("parse base: %v", err)
	}
	in, err := url.Parse("http://11111111-1111-1111-1111-111111111111.sandbox.botbox.internal:8080/check%20name%2Fpart?q=a%20b%2Fc")
	if err != nil {
		t.Fatalf("parse incoming: %v", err)
	}
	got := buildForwardURL(base, in)
	if got.EscapedPath() != "/check%20name%2Fpart" {
		t.Fatalf("EscapedPath() = %q, want /check%%20name%%2Fpart", got.EscapedPath())
	}
	if got.RawQuery != "q=a%20b%2Fc" {
		t.Fatalf("RawQuery = %q, want q=a%%20b%%2Fc", got.RawQuery)
	}
	if got.String() != "http://127.0.0.1:8086/check%20name%2Fpart?q=a%20b%2Fc" {
		t.Fatalf("String() = %q", got.String())
	}

	prefixedBase, _ := url.Parse("http://127.0.0.1:8086/relay")
	prefixed := buildForwardURL(prefixedBase, in)
	if prefixed.String() != "http://127.0.0.1:8086/relay/check%20name%2Fpart?q=a%20b%2Fc" {
		t.Fatalf("prefixed String() = %q", prefixed.String())
	}
}
