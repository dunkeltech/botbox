// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/approvals"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/groups"
	"github.com/dunkeltech/botbox/backend/internal/mcpproxy"
	"github.com/dunkeltech/botbox/backend/internal/sandboxaccess"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

type fakeSandboxRevoker struct {
	mu       sync.Mutex
	handlers map[uuid.UUID]*sandboxaccess.ProxyHandler
}

func (f *fakeSandboxRevoker) register(botID uuid.UUID, h *sandboxaccess.ProxyHandler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.handlers == nil {
		f.handlers = make(map[uuid.UUID]*sandboxaccess.ProxyHandler)
	}
	f.handlers[botID] = h
}

func (f *fakeSandboxRevoker) PublishSandboxGrantRevoke(_ context.Context, _, sourceBot, grantID uuid.UUID) error {
	f.mu.Lock()
	h := f.handlers[sourceBot]
	f.mu.Unlock()
	if h != nil {
		h.RevokeGrant(grantID)
	}
	return nil
}

type apiLoopbackAdapter struct {
	mu    sync.Mutex
	addrs map[string]string
}

func (a *apiLoopbackAdapter) set(envID string, port int, addr string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.addrs == nil {
		a.addrs = make(map[string]string)
	}
	a.addrs[fmt.Sprintf("%s:%d", envID, port)] = addr
}

func (a *apiLoopbackAdapter) DialApprovedLoopback(ctx context.Context, id compute.EnvID, port int, _ time.Duration) (net.Conn, error) {
	a.mu.Lock()
	addr := a.addrs[fmt.Sprintf("%s:%d", string(id), port)]
	a.mu.Unlock()
	if addr == "" {
		return nil, errors.New("connection refused")
	}
	var nd net.Dialer
	return nd.DialContext(ctx, "tcp", addr)
}

func createSandboxTestBot(t *testing.T, h *testHarness, ws uuid.UUID, token, name, seed string) apigen.Bot {
	t.Helper()
	resp := h.request(http.MethodPost, "/api/workspaces/"+ws.String()+"/bots", map[string]any{
		"name":        name,
		"avatarSeed":  seed,
		"llmMode":     "cli",
		"llmProvider": "claude",
		"llmModel":    "claude-sonnet-4-5",
	}, token, nil, true)
	if resp.status != http.StatusCreated {
		t.Fatalf("create bot %s = %d (%s)", name, resp.status, resp.body)
	}
	var bot apigen.Bot
	resp.decode(t, &bot)
	return bot
}

func TestSandboxGrantsManagementRBACValidationAndLifecycle(t *testing.T) {
	streams := sandboxaccess.NewStreamRegistry()
	revoker := &fakeSandboxRevoker{}
	h := newTestHarness(t, nil, harnessOpts{
		sandboxStreams: streams,
		sandboxRevoker: revoker,
	})

	owner, _ := h.completeSetup("sg-owner@example.com", "CorrectHorse123!", "Owner", "Grants WS", "sg-ws")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()

	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "sg-admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "sg-member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "sg-viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")

	otherWSResp := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other WS", "slug": "other-sg"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	otherWSResp.decode(t, &otherWS)
	eve, _ := h.inviteAndAcceptNewUser(owner.AccessToken, otherWS.Id, "sg-eve@example.com", "owner", "Eve", "CorrectHorse123!")
	otherBase := "/api/workspaces/" + otherWS.Id.String()

	botA := createSandboxTestBot(t, h, ws, owner.AccessToken, "Bot A", "bot-a-001")
	botB := createSandboxTestBot(t, h, ws, owner.AccessToken, "Bot B", "bot-b-002")
	botForeign := createSandboxTestBot(t, h, otherWS.Id, eve.AccessToken, "Bot Foreign", "bot-f-003")

	// Unauthenticated -> 401
	if rec := h.request(http.MethodGet, base+"/sandbox-grants", nil, "", nil, false); rec.status != http.StatusUnauthorized {
		t.Fatalf("unauth list = %d, want 401", rec.status)
	}
	if rec := h.request(http.MethodPost, base+"/sandbox-grants", map[string]any{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 8080}, "", nil, true); rec.status != http.StatusUnauthorized {
		t.Fatalf("unauth create = %d, want 401", rec.status)
	}
	if rec := h.request(http.MethodDelete, base+"/sandbox-grants/"+uuid.NewString(), nil, "", nil, true); rec.status != http.StatusUnauthorized {
		t.Fatalf("unauth delete = %d, want 401", rec.status)
	}

	// Member & Viewer -> 403
	for _, tok := range []string{member.AccessToken, viewer.AccessToken} {
		if rec := h.request(http.MethodGet, base+"/sandbox-grants", nil, tok, nil, false); rec.status != http.StatusForbidden {
			t.Fatalf("non-admin list = %d, want 403", rec.status)
		}
		if rec := h.request(http.MethodPost, base+"/sandbox-grants", map[string]any{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 8080}, tok, nil, true); rec.status != http.StatusForbidden {
			t.Fatalf("non-admin create = %d, want 403", rec.status)
		}
		if rec := h.request(http.MethodDelete, base+"/sandbox-grants/"+uuid.NewString(), nil, tok, nil, true); rec.status != http.StatusForbidden {
			t.Fatalf("non-admin delete = %d, want 403", rec.status)
		}
	}

	// Cross-workspace workspace ID -> 404
	if rec := h.request(http.MethodGet, otherBase+"/sandbox-grants", nil, admin.AccessToken, nil, false); rec.status != http.StatusNotFound {
		t.Fatalf("cross-ws list = %d, want 404", rec.status)
	}
	// Cross-workspace bot IDs -> 404
	if rec := h.request(http.MethodPost, base+"/sandbox-grants", map[string]any{
		"sourceBotId":      botA.Id,
		"destinationBotId": botForeign.Id,
		"destinationPort":  8080,
	}, owner.AccessToken, nil, true); rec.status != http.StatusNotFound {
		t.Fatalf("cross-ws dest bot create = %d, want 404", rec.status)
	}

	// Input validation: missing fields, wrong types, self-target, invalid & platform ports, bad protocol
	badPayloads := []map[string]any{
		{},
		{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": "8080"},
		{"sourceBotId": botA.Id, "destinationBotId": botA.Id, "destinationPort": 8080},
		{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 0},
		{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 65536},
		{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 5900},
		{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 6080},
		{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 9090},
		{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 9091},
		{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 9222},
		{"sourceBotId": botA.Id, "destinationBotId": botB.Id, "destinationPort": 8080, "protocol": "tcp"},
	}
	for i, body := range badPayloads {
		if rec := h.request(http.MethodPost, base+"/sandbox-grants", body, owner.AccessToken, nil, true); rec.status != http.StatusBadRequest {
			t.Fatalf("bad payload #%d status = %d (%s), want 400", i, rec.status, rec.body)
		}
	}

	// Admin creates grant A -> B :8080
	createRec := h.request(http.MethodPost, base+"/sandbox-grants", map[string]any{
		"sourceBotId":      botA.Id,
		"destinationBotId": botB.Id,
		"destinationPort":  8080,
		"protocol":         "http",
	}, admin.AccessToken, nil, true)
	if createRec.status != http.StatusCreated {
		t.Fatalf("create status = %d (%s), want 201", createRec.status, createRec.body)
	}
	var grant apigen.SandboxHTTPGrant
	createRec.decode(t, &grant)
	if grant.SourceBotId != botA.Id || grant.DestinationBotId != botB.Id || grant.DestinationPort != 8080 || grant.Protocol != "http" {
		t.Fatalf("unexpected grant = %+v", grant)
	}
	wantURL := sandboxaccess.FormatInternalURL(botB.Id, 8080)
	if grant.InternalUrl != wantURL {
		t.Fatalf("internalUrl = %q, want %q", grant.InternalUrl, wantURL)
	}

	// Duplicate -> 409
	if dupRec := h.request(http.MethodPost, base+"/sandbox-grants", map[string]any{
		"sourceBotId":      botA.Id,
		"destinationBotId": botB.Id,
		"destinationPort":  8080,
	}, owner.AccessToken, nil, true); dupRec.status != http.StatusConflict {
		t.Fatalf("duplicate status = %d, want 409", dupRec.status)
	}

	// Owner lists grants
	listRec := h.request(http.MethodGet, base+"/sandbox-grants", nil, owner.AccessToken, nil, false)
	if listRec.status != http.StatusOK {
		t.Fatalf("list status = %d", listRec.status)
	}
	var listResp apigen.SandboxHTTPGrantList
	listRec.decode(t, &listResp)
	if len(listResp.Grants) != 1 || listResp.Grants[0].Id != grant.Id {
		t.Fatalf("listResp = %+v", listResp)
	}

	// Cross-workspace delete -> 404
	if rec := h.request(http.MethodDelete, otherBase+"/sandbox-grants/"+grant.Id.String(), nil, eve.AccessToken, nil, true); rec.status != http.StatusNotFound {
		t.Fatalf("cross-ws delete = %d, want 404", rec.status)
	}

	// Owner revokes grant -> 204
	if delRec := h.request(http.MethodDelete, base+"/sandbox-grants/"+grant.Id.String(), nil, owner.AccessToken, nil, true); delRec.status != http.StatusNoContent {
		t.Fatalf("delete status = %d (%s), want 204", delRec.status, delRec.body)
	}

	// Re-create and verify deleting destination bot cascades grant removal
	createRec2 := h.request(http.MethodPost, base+"/sandbox-grants", map[string]any{
		"sourceBotId":      botA.Id,
		"destinationBotId": botB.Id,
		"destinationPort":  8080,
	}, owner.AccessToken, nil, true)
	if createRec2.status != http.StatusCreated {
		t.Fatalf("re-create status = %d", createRec2.status)
	}
	if delBot := h.request(http.MethodDelete, base+"/bots/"+botB.Id.String(), nil, owner.AccessToken, nil, true); delBot.status != http.StatusNoContent {
		t.Fatalf("delete bot B = %d", delBot.status)
	}
	listRec2 := h.request(http.MethodGet, base+"/sandbox-grants", nil, owner.AccessToken, nil, false)
	listRec2.decode(t, &listResp)
	if len(listResp.Grants) != 0 {
		t.Fatalf("expected grant cascade delete on bot removal, got %d", len(listResp.Grants))
	}

	// Verify audit logs captured grant creation and revocation with metadata
	auditRec := h.request(http.MethodGet, base+"/audit-logs?action=sandbox_grant.created", nil, owner.AccessToken, nil, false)
	if auditRec.status != http.StatusOK {
		t.Fatalf("audit query = %d", auditRec.status)
	}
	var auditList apigen.AuditLogListResponse
	auditRec.decode(t, &auditList)
	if len(auditList.Entries) == 0 {
		t.Fatal("expected sandbox_grant.created audit log entry")
	}
}

func TestSandboxHTTPProxyRelayAuthorizationRevocationAndFailures(t *testing.T) {
	streams := sandboxaccess.NewStreamRegistry()
	revoker := &fakeSandboxRevoker{}
	h := newTestHarness(t, nil, harnessOpts{
		sandboxStreams: streams,
		sandboxRevoker: revoker,
	})

	owner, _ := h.completeSetup("relay-owner@example.com", "CorrectHorse123!", "Owner", "Relay WS", "relay-ws")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()

	otherWSResp := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Foreign WS", "slug": "foreign-relay"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	otherWSResp.decode(t, &otherWS)
	eve, _ := h.inviteAndAcceptNewUser(owner.AccessToken, otherWS.Id, "relay-eve@example.com", "owner", "Eve", "CorrectHorse123!")

	botA := createSandboxTestBot(t, h, ws, owner.AccessToken, "Atlas", "atlas-001")
	botB := createSandboxTestBot(t, h, ws, owner.AccessToken, "Ferrit", "ferrit-002")
	botC := createSandboxTestBot(t, h, ws, owner.AccessToken, "Beacon", "beacon-003")
	botE := createSandboxTestBot(t, h, otherWS.Id, eve.AccessToken, "EveBot", "eve-004")

	streamStarted := make(chan struct{}, 2)
	releaseStream := make(chan struct{})
	srvB1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stream" {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("chunk-1\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case streamStarted <- struct{}{}:
			default:
			}
			select {
			case <-releaseStream:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte("chunk-2\n"))
			return
		}
		if r.URL.Path == "/slow" {
			select {
			case <-time.After(500 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
			return
		}
		if authHdr := r.Header.Get("Authorization"); authHdr != "" {
			http.Error(w, "unexpected injected auth: "+authHdr, http.StatusInternalServerError)
			return
		}
		if r.Header.Get("X-BotBox-Relay-Token") != "" {
			http.Error(w, "unexpected relay token leaked to app", http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, "from-b1:%s:%s", r.Method, r.URL.RequestURI()) // #nosec G705 -- plain text test server response
	}))
	defer srvB1.Close()

	srvB2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "from-b2-restarted")
	}))
	defer srvB2.Close()

	srvB8081 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "from-b-8081")
	}))
	defer srvB8081.Close()

	queries := db.New(h.pool)
	seedEnv := func(botID uuid.UUID, envID, status string) {
		_, err := queries.UpsertEnvironment(context.Background(), db.UpsertEnvironmentParams{
			BotID:     pgtype.UUID{Bytes: botID, Valid: true},
			Driver:    "docker",
			EnvID:     envID,
			Status:    status,
			Image:     "botbox/sandbox:dev",
			CpuMillis: 2000,
			MemoryMib: 2048,
			VolumeRef: "vol-" + botID.String(),
			StartedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
		})
		if err != nil {
			t.Fatalf("UpsertEnvironment: %v", err)
		}
	}
	seedEnv(botA.Id, "env-a", "running")
	seedEnv(botB.Id, "env-b-1", "running")
	seedEnv(botC.Id, "env-c", "running")
	seedEnv(botE.Id, "env-e", "running")

	dialerMap := &apiLoopbackAdapter{}
	dialerMap.set("env-b-1", 8080, strings.TrimPrefix(srvB1.URL, "http://"))
	dialerMap.set("env-b-1", 8081, strings.TrimPrefix(srvB8081.URL, "http://"))
	dialerMap.set("env-b-2", 8080, strings.TrimPrefix(srvB2.URL, "http://"))

	relaySecret := sandboxaccess.DeriveRelaySecret("integration-relay-secret")
	relaySrvHandler, err := sandboxaccess.NewRelayServer(sandboxaccess.RelayConfig{
		Pool:           h.pool,
		Dialer:         dialerMap,
		Secret:         relaySecret,
		Streams:        streams,
		RequestTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	relaySrv := httptest.NewServer(relaySrvHandler)
	defer relaySrv.Close()

	makeProxyClient := func(wsID, botID uuid.UUID) (*httptest.Server, *http.Client) {
		ph, pErr := sandboxaccess.NewProxyHandler(sandboxaccess.ProxyConfig{
			Pool:        h.pool,
			WorkspaceID: wsID,
			BotID:       botID,
			RelayURL:    relaySrv.URL,
			RelayToken:  sandboxaccess.BotRelayToken(relaySecret, wsID, botID),
		})
		if pErr != nil {
			t.Fatalf("NewProxyHandler: %v", pErr)
		}
		revoker.register(botID, ph)
		ps := httptest.NewServer(ph)
		t.Cleanup(ps.Close)
		pu, _ := url.Parse(ps.URL)
		cli := &http.Client{
			Transport: &http.Transport{Proxy: http.ProxyURL(pu)},
		}
		return ps, cli
	}

	proxyASrv, clientA := makeProxyClient(ws, botA.Id)
	_, clientB := makeProxyClient(ws, botB.Id)
	_, clientC := makeProxyClient(ws, botC.Id)
	_, clientE := makeProxyClient(otherWS.Id, botE.Id)

	target8080 := sandboxaccess.FormatInternalURL(botB.Id, 8080)
	target8081 := sandboxaccess.FormatInternalURL(botB.Id, 8081)
	targetA8080 := sandboxaccess.FormatInternalURL(botA.Id, 8080)

	// Before grant -> 403
	if resp, err := clientA.Get(target8080 + "/hello"); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("before grant status = %v err=%v, want 403", resp, err)
	} else {
		_ = resp.Body.Close()
	}

	// Create grant A -> B :8080
	createRec := h.request(http.MethodPost, base+"/sandbox-grants", map[string]any{
		"sourceBotId":      botA.Id,
		"destinationBotId": botB.Id,
		"destinationPort":  8080,
	}, owner.AccessToken, nil, true)
	if createRec.status != http.StatusCreated {
		t.Fatalf("create grant = %d", createRec.status)
	}
	var createdGrant apigen.SandboxHTTPGrant
	createRec.decode(t, &createdGrant)

	// Immediately reachable with no sandbox restart
	resp, err := clientA.Get(target8080 + "/check?x=1")
	if err != nil {
		t.Fatalf("GET via proxy: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "from-b1:GET:/check?x=1" {
		t.Fatalf("got status=%d body=%q", resp.StatusCode, body)
	}

	// Percent-encoded paths and queries are preserved verbatim (never double-encoded)
	encResp, err := clientA.Get(target8080 + "/check%20name%2Fpart?q=a%20b%2Fc")
	if err != nil {
		t.Fatalf("encoded GET via proxy: %v", err)
	}
	encBody, _ := io.ReadAll(encResp.Body)
	_ = encResp.Body.Close()
	if encResp.StatusCode != http.StatusOK || string(encBody) != "from-b1:GET:/check%20name%2Fpart?q=a%20b%2Fc" {
		t.Fatalf("encoded GET status=%d body=%q", encResp.StatusCode, encBody)
	}

	// Negative authorization checks: Bot C, reversed B->A, port 8081, cross-workspace Bot E
	for _, tc := range []struct {
		name   string
		client *http.Client
		url    string
	}{
		{"unrelated bot C", clientC, target8080 + "/check"},
		{"reversed B->A", clientB, targetA8080 + "/check"},
		{"different port 8081", clientA, target8081 + "/check"},
		{"cross-workspace bot E", clientE, target8080 + "/check"},
	} {
		r, rErr := tc.client.Get(tc.url)
		if rErr != nil {
			t.Fatalf("%s request err: %v", tc.name, rErr)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("%s status = %d, want 403", tc.name, r.StatusCode)
		}
	}

	// Spoofed identity headers sent by Bot C cannot hijack Bot A's grant
	spoofReq, _ := http.NewRequest(http.MethodGet, target8080+"/check", nil)
	spoofReq.Header.Set("X-BotBox-Relay-Workspace", ws.String())
	spoofReq.Header.Set("X-BotBox-Relay-Source-Bot", botA.Id.String())
	spoofReq.Header.Set("X-BotBox-Relay-Token", sandboxaccess.BotRelayToken(relaySecret, ws, botA.Id))
	spoofResp, err := clientC.Do(spoofReq)
	if err != nil {
		t.Fatalf("spoof req err: %v", err)
	}
	_ = spoofResp.Body.Close()
	if spoofResp.StatusCode != http.StatusForbidden {
		t.Fatalf("spoofed header status = %d, want 403", spoofResp.StatusCode)
	}

	// Raw CONNECT to internal host is blocked (HTTP only, no public fallback)
	rawConn, err := net.Dial("tcp", strings.TrimPrefix(proxyASrv.URL, "http://"))
	if err != nil {
		t.Fatalf("dial proxyA: %v", err)
	}
	_, _ = fmt.Fprintf(rawConn, "CONNECT %s.sandbox.botbox.internal:8080 HTTP/1.1\r\nHost: %s.sandbox.botbox.internal:8080\r\n\r\n", botB.Id, botB.Id)
	connectReply, _ := bufio.NewReader(rawConn).ReadString('\n')
	_ = rawConn.Close()
	if !strings.Contains(connectReply, "403") {
		t.Fatalf("CONNECT reply = %q, want 403", connectReply)
	}

	// Timeout returns 504
	slowResp, slowErr := clientA.Get(target8080 + "/slow")
	if slowErr != nil {
		t.Fatalf("slow req err: %v", slowErr)
	}
	_ = slowResp.Body.Close()
	if slowResp.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("slow status = %d, want 504", slowResp.StatusCode)
	}

	// Live revocation terminates an active in-flight stream and blocks subsequent requests
	streamResp, err := clientA.Get(target8080 + "/stream")
	if err != nil {
		t.Fatalf("open stream err: %v", err)
	}
	<-streamStarted
	buf := make([]byte, 8)
	if _, rErr := io.ReadFull(streamResp.Body, buf); rErr != nil {
		t.Fatalf("read initial stream chunk: %v", rErr)
	}
	if delRec := h.request(http.MethodDelete, base+"/sandbox-grants/"+createdGrant.Id.String(), nil, owner.AccessToken, nil, true); delRec.status != http.StatusNoContent {
		t.Fatalf("revoke grant = %d", delRec.status)
	}
	rest, restErr := io.ReadAll(streamResp.Body)
	_ = streamResp.Body.Close()
	if restErr == nil {
		t.Fatalf("expected aborted stream read error after live revocation, got clean EOF (rest=%q)", rest)
	}
	if strings.Contains(string(rest), "chunk-2") {
		t.Fatalf("revoked stream continued delivering chunk-2 (err=%v)", restErr)
	}
	close(releaseStream)

	if afterRevoke, err := clientA.Get(target8080 + "/check"); err != nil || afterRevoke.StatusCode != http.StatusForbidden {
		t.Fatalf("after revoke status = %v err=%v, want 403", afterRevoke, err)
	} else {
		_ = afterRevoke.Body.Close()
	}

	// Re-create grant, simulate sandbox restart (env-b-1 -> env-b-2), stopped sandbox (503), and missing listener (502)
	recreate := h.request(http.MethodPost, base+"/sandbox-grants", map[string]any{
		"sourceBotId":      botA.Id,
		"destinationBotId": botB.Id,
		"destinationPort":  8080,
	}, owner.AccessToken, nil, true)
	if recreate.status != http.StatusCreated {
		t.Fatalf("recreate = %d", recreate.status)
	}
	seedEnv(botB.Id, "env-b-2", "running")
	restartedResp, err := clientA.Get(target8080 + "/check")
	if err != nil {
		t.Fatalf("restarted env req err: %v", err)
	}
	restartedBody, _ := io.ReadAll(restartedResp.Body)
	_ = restartedResp.Body.Close()
	if restartedResp.StatusCode != http.StatusOK || string(restartedBody) != "from-b2-restarted" {
		t.Fatalf("restarted env status=%d body=%q", restartedResp.StatusCode, restartedBody)
	}

	// Stopped destination sandbox -> 503
	seedEnv(botB.Id, "env-b-2", "stopped")
	if stoppedResp, err := clientA.Get(target8080 + "/check"); err != nil || stoppedResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("stopped sandbox status = %v err=%v, want 503", stoppedResp, err)
	} else {
		_ = stoppedResp.Body.Close()
	}

	// Running sandbox with no listener on port -> 502
	seedEnv(botB.Id, "env-b-dead", "running")
	if missingResp, err := clientA.Get(target8080 + "/check"); err != nil || missingResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("missing listener status = %v err=%v, want 502", missingResp, err)
	} else {
		_ = missingResp.Body.Close()
	}

	// Policy store unavailable fails closed (503)
	brokenPool := pgtest.Open(t)
	brokenPool.Close()
	brokenProxy, err := sandboxaccess.NewProxyHandler(sandboxaccess.ProxyConfig{
		Pool:        brokenPool,
		WorkspaceID: ws,
		BotID:       botA.Id,
		RelayURL:    relaySrv.URL,
		RelayToken:  sandboxaccess.BotRelayToken(relaySecret, ws, botA.Id),
	})
	if err != nil {
		t.Fatalf("brokenProxy: %v", err)
	}
	brokenRec := httptest.NewRecorder()
	brokenReq := httptest.NewRequest(http.MethodGet, target8080+"/check", nil)
	brokenProxy.ServeHTTP(brokenRec, brokenReq)
	if brokenRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("policy-store unavailable status = %d, want 503", brokenRec.Code)
	}
}

func TestInChatSandboxHTTPApprovalGroupAndDM(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})

	owner, _ := h.completeSetup("chat-sg-owner@example.com", "CorrectHorse123!", "Owner", "Chat SG WS", "chat-sg")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()

	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "chat-sg-member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "chat-sg-viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")

	botA := createSandboxTestBot(t, h, ws, owner.AccessToken, "Atlas", "atlas-001")
	botB := createSandboxTestBot(t, h, ws, owner.AccessToken, "Ferrit", "ferrit-002")

	// Create group with Bot A, Bot B, Owner, Member, Viewer
	groupRec := h.request(http.MethodPost, base+"/groups", map[string]any{
		"id":           uuid.New(),
		"name":         "preview-check",
		"goal":         "Review local preview",
		"leadBotId":    botA.Id,
		"botTalk":      true,
		"turnLimit":    20,
		"answerPolicy": "mentioned_else_lead",
		"askBefore":    []any{},
		"members": []map[string]any{
			{"id": owner.User.Id, "type": "user", "roleText": "Owner"},
			{"id": member.User.Id, "type": "user", "roleText": "Member"},
			{"id": viewer.User.Id, "type": "user", "roleText": "Viewer"},
			{"id": botA.Id, "type": "bot", "roleText": "QA"},
			{"id": botB.Id, "type": "bot", "roleText": "Frontend"},
		},
	}, owner.AccessToken, nil, true)
	if groupRec.status != http.StatusCreated {
		t.Fatalf("create group = %d (%s)", groupRec.status, groupRec.body)
	}
	var group apigen.Group
	groupRec.decode(t, &group)

	// Post a group message and simulate running turn for Bot A
	msgRec := h.request(http.MethodPost, fmt.Sprintf("%s/groups/%s/messages", base, group.Id), map[string]any{
		"id":      uuid.New(),
		"content": "@Atlas check Ferrit's server on port 8080",
	}, member.AccessToken, nil, true)
	if msgRec.status != http.StatusAccepted {
		t.Fatalf("post group msg = %d (%s)", msgRec.status, msgRec.body)
	}
	if len(queue.jobs) == 0 {
		t.Fatalf("expected queued turn after @Atlas mention")
	}
	groupTurnID := queue.jobs[len(queue.jobs)-1].TurnID

	queries := db.New(h.pool)
	if err := queries.StartBotTurn(context.Background(), db.StartBotTurnParams{
		WorkspaceID:   pgtype.UUID{Bytes: ws, Valid: true},
		ID:            pgtype.UUID{Bytes: groupTurnID, Valid: true},
		AsOf:          pgtype.Timestamptz{Time: time.Now(), Valid: true},
		RunDeadlineAt: pgtype.Timestamptz{Time: time.Now().Add(5 * time.Minute), Valid: true},
	}); err != nil {
		t.Fatalf("StartBotTurn group: %v", err)
	}

	teamMCP := mcpproxy.TeamHandler(groups.TeamTools{Pool: h.pool}, nil, ws, botA.Id)
	callTeamTool := func(handler http.Handler, name, arguments string) string {
		t.Helper()
		rpcBody := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, arguments)
		req := httptest.NewRequest(http.MethodPost, "/team-mcp", bytes.NewBufferString(rpcBody))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("team-mcp status = %d: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	callTeamMCP := func(turnID uuid.UUID, dest string, port int, reason string) string {
		t.Helper()
		args := fmt.Sprintf(`{"destination_bot_id":%q,"port":%d,"reason":%q,"turn_id":%q}`, dest, port, reason, turnID.String())
		return callTeamTool(teamMCP, groups.SandboxAccessTool, args)
	}

	// Bot A requests HTTP access to Ferrit :8080 by bot ID inside group turn
	res1 := callTeamMCP(groupTurnID, botB.Id.String(), 8080, "Run Playwright check on checkout preview")
	if !strings.Contains(res1, "pending_approval") {
		t.Fatalf("expected pending_approval, got %s", res1)
	}
	// Changing the reason does not create a second card for the pending route.
	res2 := callTeamMCP(groupTurnID, botB.Id.String(), 8080, "Repeat the checkout preview check")
	if !strings.Contains(res2, `\"created\":false`) {
		t.Fatalf("expected deduplicated approval, got %s", res2)
	}

	// List approvals and locate sandbox_http card
	appRec := h.request(http.MethodGet, base+"/approvals?status=pending", nil, owner.AccessToken, nil, false)
	if appRec.status != http.StatusOK {
		t.Fatalf("list approvals = %d", appRec.status)
	}
	var appList apigen.ApprovalList
	appRec.decode(t, &appList)
	if len(appList.Approvals) != 1 || appList.Approvals[0].Kind != apigen.ApprovalKindSandboxHttp {
		t.Fatalf("approvals = %+v", appList.Approvals)
	}
	card := appList.Approvals[0]
	if card.DestinationBotName == nil || *card.DestinationBotName != "Ferrit" || card.DestinationPort == nil || *card.DestinationPort != 8080 {
		t.Fatalf("unexpected sandbox_http card fields: %+v", card)
	}
	var notices int
	if err := h.pool.QueryRow(t.Context(), "SELECT count(*) FROM notifications WHERE workspace_id=$1 AND conversation_id=$2 AND kind='approval'", ws, group.Id).Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("pending route must notify once: count=%d err=%v", notices, err)
	}
	for _, port := range []int{8081, 8082} {
		if result := callTeamMCP(groupTurnID, botB.Id.String(), port, "Check another service"); !strings.Contains(result, "pending_approval") {
			t.Fatalf("request port %d: %s", port, result)
		}
	}
	pending := listApprovals(t, h, base, owner.AccessToken, "pending")
	if len(pending.Approvals) != 3 {
		t.Fatalf("expected three pending approvals: %+v", pending.Approvals)
	}
	for _, other := range pending.Approvals {
		if other.Id != card.Id {
			decision := h.request(http.MethodPost, fmt.Sprintf("%s/approvals/%s/decision", base, other.Id), map[string]any{"decision": "denied"}, owner.AccessToken, nil, true)
			if decision.status != http.StatusNoContent {
				t.Fatalf("deny extra sandbox approval: %d %s", decision.status, decision.body)
			}
		}
	}
	if result := callTeamMCP(groupTurnID, botB.Id.String(), 8083, "Check a fourth service"); !strings.Contains(result, "sandbox HTTP approval limit reached") {
		t.Fatalf("decided cards must count toward the same turn limit: %s", result)
	}
	if result := callTeamMCP(groupTurnID, botB.Id.String(), 8080, "Reuse the pending request at the limit"); !strings.Contains(result, card.Id.String()) {
		t.Fatalf("reuse pending route at the limit: %s", result)
	}

	// Member and Viewer cannot decide sandbox_http card -> 403
	for _, tok := range []string{member.AccessToken, viewer.AccessToken} {
		decRec := h.request(http.MethodPost, fmt.Sprintf("%s/approvals/%s/decision", base, card.Id), map[string]any{"decision": "approved"}, tok, nil, true)
		if decRec.status != http.StatusForbidden {
			t.Fatalf("non-admin decide sandbox_http = %d, want 403", decRec.status)
		}
	}

	// Owner approves -> creates grant and enqueues resumed turn
	beforeQueue := len(queue.jobs)
	okRec := h.request(http.MethodPost, fmt.Sprintf("%s/approvals/%s/decision", base, card.Id), map[string]any{"decision": "approved"}, owner.AccessToken, nil, true)
	if okRec.status != http.StatusNoContent {
		t.Fatalf("owner approve sandbox_http = %d (%s)", okRec.status, okRec.body)
	}
	if len(queue.jobs) != beforeQueue+1 {
		t.Fatalf("expected resumed turn enqueued, jobs=%d", len(queue.jobs))
	}

	// Verify grant exists now and repeat tool call returns already_granted
	grantsRec := h.request(http.MethodGet, base+"/sandbox-grants", nil, owner.AccessToken, nil, false)
	var grants apigen.SandboxHTTPGrantList
	grantsRec.decode(t, &grants)
	if len(grants.Grants) != 1 || grants.Grants[0].DestinationPort != 8080 {
		t.Fatalf("grants after approval = %+v", grants.Grants)
	}
	resAlready := callTeamMCP(groupTurnID, botB.Id.String(), 8080, "Run Playwright check on checkout preview")
	if !strings.Contains(resAlready, "already_granted") {
		t.Fatalf("expected already_granted, got %s", resAlready)
	}

	// Finish group turn so DM turn can become running for Bot A (and group can be deleted)
	if err := queries.FinishRunningBotTurn(context.Background(), db.FinishRunningBotTurnParams{
		WorkspaceID: pgtype.UUID{Bytes: ws, Valid: true},
		ID:          pgtype.UUID{Bytes: groupTurnID, Valid: true},
		Status:      "completed",
	}); err != nil {
		t.Fatalf("FinishRunningBotTurn: %v", err)
	}

	// Deleting the group cascades its approval row while preserving the approved sandbox grant
	// with approvalId cleared (ON DELETE SET NULL (approval_id)).
	delGroupRec := h.request(http.MethodDelete, fmt.Sprintf("%s/groups/%s", base, group.Id), nil, owner.AccessToken, nil, true)
	if delGroupRec.status != http.StatusNoContent {
		t.Fatalf("delete group = %d (%s)", delGroupRec.status, delGroupRec.body)
	}
	grantsAfterDel := h.request(http.MethodGet, base+"/sandbox-grants", nil, owner.AccessToken, nil, false)
	if grantsAfterDel.status != http.StatusOK {
		t.Fatalf("list grants after group delete = %d", grantsAfterDel.status)
	}
	var preservedGrants apigen.SandboxHTTPGrantList
	grantsAfterDel.decode(t, &preservedGrants)
	if len(preservedGrants.Grants) != 1 || preservedGrants.Grants[0].DestinationPort != 8080 {
		t.Fatalf("expected grant preserved after group delete, got %+v", preservedGrants.Grants)
	}
	grantRow, gErr := queries.GetSandboxHTTPGrantByWorkspaceAndID(context.Background(), db.GetSandboxHTTPGrantByWorkspaceAndIDParams{
		WorkspaceID: pgtype.UUID{Bytes: ws, Valid: true},
		ID:          pgtype.UUID{Bytes: preservedGrants.Grants[0].Id, Valid: true},
	})
	if gErr != nil || grantRow.ApprovalID.Valid {
		t.Fatalf("expected grant preserved in DB with null approval_id, row=%+v err=%v", grantRow, gErr)
	}

	// DM request flow: Member opens DM with Bot A, Bot A requests :3000, Member gets 403, Owner sees it in inbox and denies
	dmRec := h.request(http.MethodPost, fmt.Sprintf("%s/bots/%s/dm", base, botA.Id), nil, member.AccessToken, nil, true)
	if dmRec.status != http.StatusOK && dmRec.status != http.StatusCreated {
		t.Fatalf("open dm = %d (%s)", dmRec.status, dmRec.body)
	}
	var dmResp apigen.ChatConversation
	dmRec.decode(t, &dmResp)

	dmMsg, err := queries.CreateChatMessage(context.Background(), db.CreateChatMessageParams{
		ID:             pgtype.UUID{Bytes: uuid.New(), Valid: true},
		WorkspaceID:    pgtype.UUID{Bytes: ws, Valid: true},
		ConversationID: pgtype.UUID{Bytes: dmResp.Id, Valid: true},
		SenderType:     "user",
		SenderUserID:   pgtype.UUID{Bytes: member.User.Id, Valid: true},
		Kind:           "text",
		Content:        "Check Ferrit port 3000",
		Metadata:       []byte("{}"),
	})
	if err != nil {
		t.Fatalf("CreateChatMessage DM: %v", err)
	}
	dmTurn, err := queries.CreateBotTurn(context.Background(), db.CreateBotTurnParams{
		WorkspaceID:    pgtype.UUID{Bytes: ws, Valid: true},
		BotID:          pgtype.UUID{Bytes: botA.Id, Valid: true},
		ConversationID: pgtype.UUID{Bytes: dmResp.Id, Valid: true},
		MessageID:      dmMsg.ID,
	})
	if err != nil {
		t.Fatalf("CreateBotTurn DM: %v", err)
	}
	if err := queries.StartBotTurn(context.Background(), db.StartBotTurnParams{
		WorkspaceID:   pgtype.UUID{Bytes: ws, Valid: true},
		ID:            dmTurn.ID,
		AsOf:          pgtype.Timestamptz{Time: time.Now(), Valid: true},
		RunDeadlineAt: pgtype.Timestamptz{Time: time.Now().Add(5 * time.Minute), Valid: true},
	}); err != nil {
		t.Fatalf("StartBotTurn DM: %v", err)
	}

	// An approval that reaches persistence late must not move to the bot's new DM turn.
	lateRequest := approvals.SandboxHTTPRequest{
		WorkspaceID: ws, TurnID: groupTurnID, SourceBotID: botA.Id,
		DestinationBotID: botB.Id, DestinationBotName: "Ferrit", DestinationPort: 3000,
		Reason: "Preview check from the previous group turn",
	}
	if id, created, err := approvals.OpenSandboxHTTP(t.Context(), h.pool, lateRequest, nil); err != nil || created || id != uuid.Nil {
		t.Fatalf("late request must not create an approval in the new DM: id=%s created=%v err=%v", id, created, err)
	}

	// Bot names are strictly rejected even when unique or duplicated; only destination_bot_id (UUID) is accepted.
	botC := createSandboxTestBot(t, h, ws, owner.AccessToken, "ferrit", "ferrit-dup-003")
	nameRejected := callTeamMCP(uuid.UUID(dmTurn.ID.Bytes), "Ferrit", 3000, "Inspect dev server")
	if !strings.Contains(nameRejected, "invalid team tool arguments") {
		t.Fatalf("expected invalid team tool arguments for bot name, got %s", nameRejected)
	}
	nameInbox := h.request(http.MethodGet, base+"/approvals?status=pending", nil, owner.AccessToken, nil, false)
	nameInbox.decode(t, &appList)
	if len(appList.Approvals) != 0 {
		t.Fatalf("bot name target must not create approval, got %+v", appList.Approvals)
	}

	// Discover destination IDs through MCP, as a bot would in a fresh DM.
	foreignRec := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other Sandbox Workspace", "slug": "other-sandbox"}, owner.AccessToken, nil, true)
	var foreignWS apigen.WorkspaceSummary
	foreignRec.decode(t, &foreignWS)
	foreignBot := createSandboxTestBot(t, h, foreignWS.Id, owner.AccessToken, "Foreign Bot", "foreign-004")
	lookupArgs := fmt.Sprintf(`{"turn_id":%q}`, uuid.UUID(dmTurn.ID.Bytes).String())
	lookup := callTeamTool(teamMCP, "list_sandbox_destination_bots", lookupArgs)
	var rpc struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if err := json.Unmarshal([]byte(lookup), &rpc); err != nil || rpc.Result.IsError || len(rpc.Result.Content) != 1 {
		t.Fatalf("discover DM destinations: %s (decode: %v)", lookup, err)
	}
	var page struct {
		Bots []struct {
			ID   uuid.UUID `json:"bot_id"`
			Name string    `json:"name"`
		}
	}
	if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), &page); err != nil || len(page.Bots) != 2 {
		t.Fatalf("destination list must contain only the two eligible local bots: %s (decode: %v)", lookup, err)
	}
	var discovered uuid.UUID
	for _, bot := range page.Bots {
		if bot.ID == botA.Id || bot.ID == foreignBot.Id {
			t.Fatalf("ineligible bot in discovery: %+v", bot)
		}
		if bot.Name == "Ferrit" {
			discovered = bot.ID
		}
	}
	if discovered != botB.Id || !strings.Contains(lookup, botC.Id.String()) {
		t.Fatalf("destination list must distinguish bots by ID: %s", lookup)
	}
	lastID := page.Bots[len(page.Bots)-1].ID
	afterLast := fmt.Sprintf(`{"turn_id":%q,"after_bot_id":%q}`, uuid.UUID(dmTurn.ID.Bytes).String(), lastID.String())
	emptyPage := callTeamTool(teamMCP, "list_sandbox_destination_bots", afterLast)
	if !strings.Contains(emptyPage, `\"bots\":[]`) {
		t.Fatalf("expected empty page after last bot ID: %s", emptyPage)
	}
	wrongBot := mcpproxy.TeamHandler(groups.TeamTools{Pool: h.pool}, nil, ws, botB.Id)
	for _, denied := range []string{
		callTeamTool(wrongBot, "list_sandbox_destination_bots", lookupArgs),
		callTeamTool(teamMCP, "list_sandbox_destination_bots", fmt.Sprintf(`{"turn_id":%q}`, groupTurnID.String())),
	} {
		if !strings.Contains(denied, `"isError":true`) || strings.Contains(denied, botB.Id.String()) {
			t.Fatalf("discovery must require the calling bot's running turn: %s", denied)
		}
	}

	dmToolRes := callTeamMCP(uuid.UUID(dmTurn.ID.Bytes), discovered.String(), 3000, "Inspect dev server")
	if !strings.Contains(dmToolRes, "pending_approval") {
		t.Fatalf("DM tool result = %s", dmToolRes)
	}

	// Owner sees DM sandbox_http request in workspace Approvals inbox
	inboxRec := h.request(http.MethodGet, base+"/approvals?status=pending", nil, owner.AccessToken, nil, false)
	inboxRec.decode(t, &appList)
	if len(appList.Approvals) != 1 || appList.Approvals[0].DestinationPort == nil || *appList.Approvals[0].DestinationPort != 3000 {
		t.Fatalf("owner inbox pending = %+v", appList.Approvals)
	}
	dmCardID := appList.Approvals[0].Id

	// Member in their own DM still cannot approve sandbox_http -> 403
	if mDec := h.request(http.MethodPost, fmt.Sprintf("%s/approvals/%s/decision", base, dmCardID), map[string]any{"decision": "approved"}, member.AccessToken, nil, true); mDec.status != http.StatusForbidden {
		t.Fatalf("member DM decide sandbox_http = %d, want 403", mDec.status)
	}

	// Owner denies -> 204 and still only 1 grant (:8080)
	if denyRec := h.request(http.MethodPost, fmt.Sprintf("%s/approvals/%s/decision", base, dmCardID), map[string]any{"decision": "denied"}, owner.AccessToken, nil, true); denyRec.status != http.StatusNoContent {
		t.Fatalf("owner deny = %d", denyRec.status)
	}
	grantsRec2 := h.request(http.MethodGet, base+"/sandbox-grants", nil, owner.AccessToken, nil, false)
	grantsRec2.decode(t, &grants)
	if len(grants.Grants) != 1 {
		t.Fatalf("denied request must not create grant, got %d", len(grants.Grants))
	}

	// Stop the turn after the approval transaction has read it but before it
	// writes a card. The insert waits on the lock until the stop commits.
	stopCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stopTx, err := h.pool.Begin(stopCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stopTx.Rollback(t.Context()) }()
	if _, err := stopTx.Exec(stopCtx, "LOCK TABLE approvals IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	lateRequest.TurnID = uuid.UUID(dmTurn.ID.Bytes)
	result := make(chan error, 1)
	go func() {
		id, created, err := approvals.OpenSandboxHTTP(stopCtx, h.pool, lateRequest, nil)
		if err != nil || created || id != uuid.Nil {
			result <- fmt.Errorf("stopped turn created an approval result: id=%s created=%v err=%v", id, created, err)
			return
		}
		result <- nil
	}()
	for {
		var waiting bool
		err := h.pool.QueryRow(stopCtx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			  AND query LIKE '-- name: CreateAskApproval%'
		)`).Scan(&waiting)
		if err != nil {
			t.Fatalf("wait for the approval insert: %v", err)
		}
		if waiting {
			break
		}
	}
	if err := queries.WithTx(stopTx).RequestBotTurnStop(stopCtx, db.RequestBotTurnStopParams{
		WorkspaceID: dmTurn.WorkspaceID, ConversationID: dmTurn.ConversationID, ID: dmTurn.ID,
	}); err != nil {
		t.Fatalf("stop DM turn: %v", err)
	}
	if err := stopTx.Commit(stopCtx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-stopCtx.Done():
		t.Fatal(stopCtx.Err())
	}
	if pending := listApprovals(t, h, base, owner.AccessToken, "pending"); len(pending.Approvals) != 0 {
		t.Fatalf("stopped turn left a pending card: %+v", pending.Approvals)
	}
}
