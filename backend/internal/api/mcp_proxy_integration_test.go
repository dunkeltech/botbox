// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/mcpproxy"
	"github.com/google/uuid"
)

type mcpRoundTripFunc func(*http.Request) (*http.Response, error)

func (f mcpRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMCPProxyWorkspaceAndBotPolicies(t *testing.T) {
	const mcpSecret = "lin_live_secret_value_abc123"
	const botSecret = "atlas-only-token"
	const otherBotSecret = "mia-only-token"
	const rejectedSecret = "expired-test"
	var sawAuth atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		sawAuth.Store(auth)
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": "2025-03-26"}})
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": []map[string]any{
				{"name": "list_issues", "description": "List issues", "inputSchema": map[string]any{"type": "object"}},
				{"name": "create_issue", "description": "Create issue", "inputSchema": map[string]any{"type": "object"}},
				{"name": "delete_issue", "description": "Delete issue", "inputSchema": map[string]any{"type": "object"}},
			}}})
		case "tools/call":
			if auth == "Bearer "+rejectedSecret {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"content": []map[string]any{{"type": "text", "text": "ok " + req.Params.Name + " " + strings.TrimPrefix(auth, "Bearer ")}},
			}})
		}
	}))
	defer upstream.Close()

	upstreamClient := &mcpproxy.UpstreamClient{
		Timeout: 5 * time.Second,
		HTTPClient: &http.Client{
			Transport: mcpRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				cloned := req.Clone(req.Context())
				cloned.URL.Scheme = "http"
				cloned.URL.Host = strings.TrimPrefix(upstream.URL, "http://")
				return http.DefaultTransport.RoundTrip(cloned)
			}),
		},
	}

	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, mcpUpstream: upstreamClient})
	owner, _ := h.completeSetup("mcp-owner@example.com", "CorrectHorse123!", "Owner", "MCP Workspace", "mcp-ws")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()

	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "mcp-admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "mcp-member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "mcp-viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")

	otherWSResp := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other WS", "slug": "other-mcp"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	otherWSResp.decode(t, &otherWS)
	eve, _ := h.inviteAndAcceptNewUser(owner.AccessToken, otherWS.Id, "mcp-eve@example.com", "owner", "Eve", "CorrectHorse123!")

	serversPath := base + "/mcp-servers"
	validCreate := map[string]any{
		"name":        "Linear",
		"slug":        "linear",
		"endpointUrl": "https://mcp.linear.app/mcp",
		"authScheme":  "bearer",
		"secretValue": mcpSecret,
	}

	// Unauthenticated -> 401
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		if r := h.request(m, serversPath, validCreate, "", nil, true); r.status != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s = %d", m, serversPath, r.status)
		}
	}

	// Member & Viewer cannot mutate workspace MCP servers -> 403
	for _, tok := range []string{member.AccessToken, viewer.AccessToken} {
		if r := h.request(http.MethodPost, serversPath, validCreate, tok, nil, true); r.status != http.StatusForbidden {
			t.Fatalf("forbidden create = %d", r.status)
		}
	}

	// Cross-workspace -> 404
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		if r := h.request(m, serversPath, validCreate, eve.AccessToken, nil, true); r.status != http.StatusNotFound {
			t.Fatalf("cross-workspace %s = %d", m, r.status)
		}
	}

	// Invalid payloads -> 400
	invalidPayloads := []map[string]any{
		{"name": "", "slug": "linear", "endpointUrl": "https://mcp.linear.app/mcp", "authScheme": "none"},
		{"name": "Linear", "slug": "bad_slug", "endpointUrl": "https://mcp.linear.app/mcp", "authScheme": "none"},
		{"name": "Linear", "slug": "linear", "endpointUrl": "http://mcp.linear.app/mcp", "authScheme": "none"},
		{"name": "Linear", "slug": "linear", "endpointUrl": "https://1.1.1.1/mcp", "authScheme": "none"},
		{"name": "Linear", "slug": "linear", "endpointUrl": "http://169.254.169.254/latest", "authScheme": "none"},
		{"name": "Linear", "slug": "linear", "endpointUrl": "https://mcp.linear.app:8443/mcp", "authScheme": "none"},
		{"name": "Linear", "slug": "linear", "endpointUrl": "https://mcp.linear.app/mcp", "authScheme": "bearer"},
	}
	for _, payload := range invalidPayloads {
		if r := h.request(http.MethodPost, serversPath, payload, owner.AccessToken, nil, true); r.status != http.StatusBadRequest {
			t.Fatalf("invalid create accepted (%v): %d %s", payload, r.status, r.body)
		}
	}

	// Admin creates server; secret never appears in response.
	createResp := h.request(http.MethodPost, serversPath, validCreate, admin.AccessToken, nil, true)
	if createResp.status != http.StatusCreated {
		t.Fatalf("create mcp server = %d %s", createResp.status, createResp.body)
	}
	if strings.Contains(string(createResp.body), mcpSecret) {
		t.Fatalf("secret leaked in create response: %s", createResp.body)
	}
	var created apigen.MCPServer
	createResp.decode(t, &created)

	// Duplicate slug -> 409
	if r := h.request(http.MethodPost, serversPath, validCreate, owner.AccessToken, nil, true); r.status != http.StatusConflict {
		t.Fatalf("duplicate slug = %d", r.status)
	}

	// Sync discovers tools from upstream using injected Bearer secret.
	syncPath := serversPath + "/" + created.Id.String() + "/sync"
	if r := h.request(http.MethodPost, syncPath, nil, member.AccessToken, nil, true); r.status != http.StatusForbidden {
		t.Fatalf("member sync = %d", r.status)
	}
	syncResp := h.request(http.MethodPost, syncPath, nil, owner.AccessToken, nil, true)
	if syncResp.status != http.StatusOK {
		t.Fatalf("sync = %d %s", syncResp.status, syncResp.body)
	}
	if sawAuth.Load() != "Bearer "+mcpSecret {
		t.Fatal("sync did not use the workspace token")
	}
	var synced apigen.MCPServer
	syncResp.decode(t, &synced)
	if len(synced.Tools) != 3 {
		t.Fatalf("synced tools = %d, want 3", len(synced.Tools))
	}

	// Verify GET list never returns secret to any role, and cross-workspace sync/patch/delete -> 404.
	for _, tok := range []string{owner.AccessToken, admin.AccessToken, member.AccessToken, viewer.AccessToken} {
		listResp := h.request(http.MethodGet, serversPath, nil, tok, nil, false)
		if listResp.status != http.StatusOK || strings.Contains(string(listResp.body), mcpSecret) {
			t.Fatalf("list status=%d leaked=%v", listResp.status, strings.Contains(string(listResp.body), mcpSecret))
		}
	}
	if r := h.request(http.MethodPost, syncPath, nil, eve.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace sync = %d", r.status)
	}

	// Bot policies: member's own bot vs owner's bot.
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-mcp")
	mia := createPiBot(t, h, base, member.AccessToken, "Mia", "mia-mcp")

	atlasMCPPath := base + "/bots/" + atlas.Id.String() + "/mcp"
	atlasServerPath := atlasMCPPath + "/" + created.Id.String()
	miaServerPath := base + "/bots/" + mia.Id.String() + "/mcp/" + created.Id.String()

	policyBody := map[string]any{
		"enabled":          true,
		"defaultPolicy":    "deny",
		"expectedRevision": 0,
		"toolPolicies": map[string]string{
			"list_issues":  "allow",
			"create_issue": "ask",
			"delete_issue": "deny",
		},
	}

	// Viewer and non-owner member cannot edit Atlas; member CAN edit Mia.
	if r := h.request(http.MethodPut, atlasServerPath, policyBody, viewer.AccessToken, nil, true); r.status != http.StatusForbidden {
		t.Fatalf("viewer bot mcp = %d", r.status)
	}
	if r := h.request(http.MethodPut, atlasServerPath, policyBody, member.AccessToken, nil, true); r.status != http.StatusForbidden {
		t.Fatalf("non-owner member bot mcp = %d", r.status)
	}
	if r := h.request(http.MethodPut, miaServerPath, policyBody, member.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("owner member bot mcp = %d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPut, atlasServerPath, policyBody, eve.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace bot mcp = %d", r.status)
	}

	putResp := h.request(http.MethodPut, atlasServerPath, policyBody, owner.AccessToken, nil, true)
	if putResp.status != http.StatusOK {
		t.Fatalf("put atlas mcp = %d %s", putResp.status, putResp.body)
	}
	var updatedPolicy apigen.BotMCPServerPolicy
	putResp.decode(t, &updatedPolicy)
	if updatedPolicy.Revision != 1 || updatedPolicy.ToolPolicies["list_issues"] != apigen.Allow || updatedPolicy.ToolPolicies["create_issue"] != apigen.Ask {
		t.Fatalf("unexpected bot policy: %+v", updatedPolicy)
	}

	// Stale expectedRevision -> 409 conflict
	if r := h.request(http.MethodPut, atlasServerPath, policyBody, owner.AccessToken, nil, true); r.status != http.StatusConflict {
		t.Fatalf("stale revision = %d, want 409", r.status)
	}

	// Execute via mcpproxy.Service against the same Postgres pool and verify logs API.
	svc := mcpproxy.NewService(h.pool, h.keyRing, upstreamClient, nil, nil)
	ctx := context.Background()
	exposed, err := svc.ListBotTools(ctx, ws, atlas.Id, "")
	if err != nil || len(exposed) != 2 {
		t.Fatalf("ListBotTools = %d, err=%v", len(exposed), err)
	}
	res, err := svc.CallBotTool(ctx, ws, atlas.Id, "linear", "list_issues", nil)
	if err != nil || strings.Contains(res.Text, mcpSecret) || !strings.Contains(res.Text, "[REDACTED]") {
		t.Fatalf("allowed call res=%+v err=%v", res, err)
	}
	if sawAuth.Load() != "Bearer "+mcpSecret {
		t.Fatal("bot without an override did not use the workspace token")
	}
	if _, err := svc.CallBotTool(ctx, ws, atlas.Id, "linear", "delete_issue", nil); err == nil {
		t.Fatal("denied tool unexpectedly succeeded")
	}

	logsResp := h.request(http.MethodGet, atlasMCPPath+"/logs", nil, owner.AccessToken, nil, false)
	if logsResp.status != http.StatusOK {
		t.Fatalf("logs status = %d %s", logsResp.status, logsResp.body)
	}
	if strings.Contains(string(logsResp.body), mcpSecret) {
		t.Fatalf("secret leaked in logs: %s", logsResp.body)
	}
	var logs apigen.MCPCallLogListResponse
	logsResp.decode(t, &logs)
	if len(logs.Logs) != 2 {
		t.Fatalf("logs count = %d, want 2", len(logs.Logs))
	}

	// Initial tool policy with allowed commands auto-enables an unassigned server cleanly.
	luke := createPiBot(t, h, base, owner.AccessToken, "Luke", "luke-mcp")
	lukeServerPath := base + "/bots/" + luke.Id.String() + "/mcp/" + created.Id.String()
	autoEnableResp := h.request(http.MethodPut, lukeServerPath, map[string]any{
		"enabled":          false,
		"defaultPolicy":    "deny",
		"expectedRevision": 0,
		"toolPolicies": map[string]string{
			"list_issues": "allow",
		},
	}, owner.AccessToken, nil, true)
	if autoEnableResp.status != http.StatusOK {
		t.Fatalf("auto-enable put status = %d %s", autoEnableResp.status, autoEnableResp.body)
	}
	var autoEnabled apigen.BotMCPServerPolicy
	autoEnableResp.decode(t, &autoEnabled)
	if !autoEnabled.Enabled {
		t.Fatal("expected initial allowed tool policy to auto-enable server assignment")
	}

	unauthenticatedServer := map[string]any{
		"name": "Public MCP", "slug": "public-mcp", "endpointUrl": "https://mcp.example.com/mcp", "authScheme": "none",
	}
	foreignCreate := h.request(http.MethodPost, "/api/workspaces/"+otherWS.Id.String()+"/mcp-servers", unauthenticatedServer, eve.AccessToken, nil, true)
	if foreignCreate.status != http.StatusCreated {
		t.Fatalf("register foreign server returned %d", foreignCreate.status)
	}
	var foreignServer apigen.MCPServer
	foreignCreate.decode(t, &foreignServer)
	localCreate := h.request(http.MethodPost, serversPath, unauthenticatedServer, owner.AccessToken, nil, true)
	if localCreate.status != http.StatusCreated {
		t.Fatalf("register local public server returned %d", localCreate.status)
	}
	var localServer apigen.MCPServer
	localCreate.decode(t, &localServer)

	credentialUpdate := map[string]any{"enabled": true, "secretValue": botSecret, "expectedRevision": 1}
	for _, tc := range []struct {
		name, path, token string
		status            int
	}{
		{"unauthenticated", atlasServerPath, "", http.StatusUnauthorized},
		{"viewer", atlasServerPath, viewer.AccessToken, http.StatusForbidden},
		{"member with another user's bot", atlasServerPath, member.AccessToken, http.StatusForbidden},
		{"foreign workspace", atlasServerPath, eve.AccessToken, http.StatusNotFound},
		{"foreign bot", "/api/workspaces/" + otherWS.Id.String() + "/bots/" + atlas.Id.String() + "/mcp/" + created.Id.String(), owner.AccessToken, http.StatusNotFound},
		{"foreign server", atlasMCPPath + "/" + foreignServer.Id.String(), owner.AccessToken, http.StatusNotFound},
		{"server without authentication", atlasMCPPath + "/" + localServer.Id.String(), owner.AccessToken, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := h.request(http.MethodPut, tc.path, credentialUpdate, tc.token, nil, true)
			if r.status != tc.status || strings.Contains(string(r.body), botSecret) {
				t.Fatalf("credential update returned %d, want %d", r.status, tc.status)
			}
		})
	}
	for _, value := range []any{123, "   ", "line\nbreak", "1234567", "    a    ", strings.Repeat("é", 7), strings.Repeat("x", 65537)} {
		r := h.request(http.MethodPut, atlasServerPath, map[string]any{"enabled": true, "secretValue": value}, owner.AccessToken, nil, true)
		if r.status != http.StatusBadRequest {
			t.Fatalf("invalid credential of type %T returned %d", value, r.status)
		}
	}

	putCredential := func(path, token string, body map[string]any, wantOverride bool) {
		t.Helper()
		r := h.request(http.MethodPut, path, body, token, nil, true)
		if r.status != http.StatusOK || strings.Contains(string(r.body), botSecret) || strings.Contains(string(r.body), otherBotSecret) {
			t.Fatalf("credential update returned %d or exposed the credential", r.status)
		}
		var policy apigen.BotMCPServerPolicy
		r.decode(t, &policy)
		if policy.HasBotSecret != wantOverride || !policy.HasSecret {
			t.Fatal("unexpected credential source in update response")
		}
	}
	callWithCredential := func(bot uuid.UUID, wantToken string) {
		t.Helper()
		res, callErr := svc.CallBotTool(ctx, ws, bot, "linear", "list_issues", nil)
		if callErr != nil || res.Text != "ok list_issues [REDACTED]" || sawAuth.Load() != "Bearer "+wantToken {
			t.Fatalf("call for bot %s failed to use and redact the expected credential: %v", bot, callErr)
		}
	}
	putCredential(atlasServerPath, admin.AccessToken, credentialUpdate, true)
	callWithCredential(atlas.Id, botSecret)
	callWithCredential(mia.Id, mcpSecret)
	putCredential(miaServerPath, member.AccessToken, map[string]any{"enabled": true, "secretValue": rejectedSecret, "expectedRevision": 1}, true)
	if _, err := svc.CallBotTool(ctx, ws, mia.Id, "linear", "list_issues", nil); !errors.Is(err, mcpproxy.ErrUpstreamFailed) || sawAuth.Load() != "Bearer "+rejectedSecret {
		t.Fatal("upstream rejection should not fall back to the workspace token")
	}
	putCredential(miaServerPath, member.AccessToken, map[string]any{"enabled": true, "secretValue": otherBotSecret, "expectedRevision": 2}, true)
	callWithCredential(mia.Id, otherBotSecret)

	for _, tok := range []string{owner.AccessToken, admin.AccessToken, member.AccessToken, viewer.AccessToken} {
		assertBotMCPSecret(t, h, atlasMCPPath, tok, created.Id, botSecret, true)
	}

	putCredential(atlasServerPath, owner.AccessToken, map[string]any{"enabled": true, "expectedRevision": 2}, true)
	callWithCredential(atlas.Id, botSecret)
	stale := h.request(http.MethodPut, atlasServerPath, map[string]any{"enabled": true, "secretValue": "", "expectedRevision": 2}, owner.AccessToken, nil, true)
	if stale.status != http.StatusConflict {
		t.Fatalf("stale clear returned %d", stale.status)
	}
	callWithCredential(atlas.Id, botSecret)

	// A broken bot envelope must never cause the proxy to send the workspace token.
	if _, err := h.pool.Exec(ctx, `UPDATE bot_mcp_assignments SET kek_id = 'missing' WHERE workspace_id = $1 AND bot_id = $2 AND server_id = $3`, ws, atlas.Id, created.Id); err != nil {
		t.Fatal(err)
	}
	sawAuth.Store("")
	if _, err := svc.CallBotTool(ctx, ws, atlas.Id, "linear", "list_issues", nil); !errors.Is(err, mcpproxy.ErrUpstreamFailed) || sawAuth.Load() != "" {
		t.Fatalf("broken override should fail before sending an upstream request: %v", err)
	}
	putCredential(atlasServerPath, owner.AccessToken, map[string]any{"enabled": true, "secretValue": "", "expectedRevision": 3}, false)
	callWithCredential(atlas.Id, mcpSecret)
	callWithCredential(mia.Id, otherBotSecret)
	putCredential(lukeServerPath, owner.AccessToken, map[string]any{"enabled": true, "secretValue": "", "expectedRevision": 1}, false)
	putCredential(lukeServerPath, owner.AccessToken, map[string]any{"enabled": true, "secretValue": "12345678", "expectedRevision": 2}, true)

	// Discovery always uses the workspace credential, even when a bot override exists.
	if r := h.request(http.MethodPost, syncPath, nil, owner.AccessToken, nil, true); r.status != http.StatusOK || sawAuth.Load() != "Bearer "+mcpSecret {
		t.Fatalf("workspace sync returned %d or used a bot credential", r.status)
	}

	delPath := serversPath + "/" + created.Id.String()
	const rotatedWorkspaceToken = "rotated-workspace-token"
	if r := h.request(http.MethodPatch, delPath, map[string]any{"secretValue": rotatedWorkspaceToken}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("workspace credential rotation returned %d", r.status)
	}
	callWithCredential(atlas.Id, rotatedWorkspaceToken)
	callWithCredential(mia.Id, otherBotSecret)

	// Both kinds of credential removal must roll back if their audit cannot be saved.
	if _, err := h.pool.Exec(ctx, `
		CREATE FUNCTION reject_mcp_credential_audit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.action IN ('bot.mcp_policy_updated', 'bot.mcp_credential_cleared')
				AND NEW.metadata ? 'credential' THEN
				RAISE EXCEPTION 'fixture audit failure';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER reject_mcp_credential_audit BEFORE INSERT ON audit_log
		FOR EACH ROW EXECUTE FUNCTION reject_mcp_credential_audit()`); err != nil {
		t.Fatal(err)
	}
	if r := h.request(http.MethodPut, miaServerPath, map[string]any{"enabled": true, "secretValue": "", "expectedRevision": 3}, member.AccessToken, nil, true); r.status != http.StatusInternalServerError || strings.Contains(string(r.body), "fixture audit failure") {
		t.Fatalf("manual clear with failing audit returned %d or exposed dependency details", r.status)
	}
	callWithCredential(mia.Id, otherBotSecret)
	if r := h.request(http.MethodPatch, delPath, map[string]any{"endpointUrl": "https://mcp.linear.app/new-target"}, owner.AccessToken, nil, true); r.status != http.StatusInternalServerError || strings.Contains(string(r.body), "fixture audit failure") {
		t.Fatalf("automatic clear with failing audit returned %d or exposed dependency details", r.status)
	}
	callWithCredential(mia.Id, otherBotSecret)
	if _, err := h.pool.Exec(ctx, `DROP TRIGGER reject_mcp_credential_audit ON audit_log`); err != nil {
		t.Fatal(err)
	}
	if r := h.request(http.MethodPatch, delPath, map[string]any{"endpointUrl": "https://mcp.linear.app/new-target"}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("change server endpoint returned %d", r.status)
	}
	callWithCredential(mia.Id, rotatedWorkspaceToken)
	callWithCredential(luke.Id, rotatedWorkspaceToken)
	assertBotMCPSecret(t, h, base+"/bots/"+mia.Id.String()+"/mcp", member.AccessToken, created.Id, otherBotSecret, false)
	if r := h.request(http.MethodGet, atlasMCPPath+"/logs", nil, owner.AccessToken, nil, false); r.status != http.StatusOK || strings.Contains(string(r.body), botSecret) {
		t.Fatalf("bot call log returned %d or exposed the credential", r.status)
	}

	type auditChange struct {
		bot, actor                 uuid.UUID
		action, credential, reason string
	}
	wantAudits := map[auditChange]int{
		{atlas.Id, admin.User.Id, "bot.mcp_policy_updated", "set", ""}:                             1,
		{atlas.Id, owner.User.Id, "bot.mcp_policy_updated", "cleared", ""}:                         1,
		{mia.Id, member.User.Id, "bot.mcp_policy_updated", "set", ""}:                              2,
		{luke.Id, owner.User.Id, "bot.mcp_policy_updated", "set", ""}:                              1,
		{mia.Id, owner.User.Id, "bot.mcp_credential_cleared", "cleared", "server_target_changed"}:  1,
		{luke.Id, owner.User.Id, "bot.mcp_credential_cleared", "cleared", "server_target_changed"}: 1,
	}
	rows, err := h.pool.Query(ctx, `SELECT target_id, actor_user_id, action, metadata
		FROM audit_log WHERE workspace_id = $1 AND target_type = 'bot' AND metadata ? 'credential'`, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var audit auditChange
		var raw []byte
		if err := rows.Scan(&audit.bot, &audit.actor, &audit.action, &raw); err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{botSecret, otherBotSecret, rejectedSecret, "12345678", mcpSecret, rotatedWorkspaceToken} {
			if strings.Contains(string(raw), `"`+secret+`"`) {
				t.Fatal("bot credential leaked in audit metadata")
			}
		}
		var meta struct {
			ServerID   uuid.UUID `json:"server_id"`
			Credential string    `json:"credential"`
			Reason     string    `json:"reason"`
		}
		if err := json.Unmarshal(raw, &meta); err != nil {
			t.Fatal(err)
		}
		audit.credential, audit.reason = meta.Credential, meta.Reason
		if meta.ServerID != created.Id || wantAudits[audit] == 0 {
			t.Fatalf("unexpected credential audit %+v", audit)
		}
		wantAudits[audit]--
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for audit, remaining := range wantAudits {
		if remaining != 0 {
			t.Errorf("missing %d credential audit entries for %+v", remaining, audit)
		}
	}

	if r := h.request(http.MethodDelete, delPath, nil, member.AccessToken, nil, true); r.status != http.StatusForbidden {
		t.Fatalf("member delete = %d", r.status)
	}
	if r := h.request(http.MethodDelete, delPath, nil, owner.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("owner delete = %d", r.status)
	}
	if r := h.request(http.MethodDelete, serversPath+"/"+uuid.NewString(), nil, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("missing delete = %d", r.status)
	}
}

func assertBotMCPSecret(t *testing.T, h *testHarness, path, token string, serverID uuid.UUID, secret string, wantOverride bool) {
	t.Helper()
	r := h.request(http.MethodGet, path, nil, token, nil, false)
	if r.status != http.StatusOK || strings.Contains(string(r.body), secret) {
		t.Fatalf("bot policy read returned %d or exposed the credential", r.status)
	}
	var cfg apigen.BotMCPConfigResponse
	r.decode(t, &cfg)
	for _, policy := range cfg.Servers {
		if policy.ServerId == serverID {
			if policy.HasBotSecret != wantOverride {
				t.Fatal("bot policy read reported the wrong credential source")
			}
			return
		}
	}
	t.Fatal("bot policy read did not return the server")
}

func TestMCPProxyLocalHTTPServerEndToEnd(t *testing.T) {
	const localHeaderVal = "local-http-fixture-9876"
	var sawAuth atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth.Store(r.Header.Get("Authorization"))
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": "2025-03-26"}})
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"tools": []map[string]any{
					{"name": "local_echo", "description": "Echo locally", "inputSchema": map[string]any{"type": "object"}},
				},
			}})
		case "tools/call":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"content": []map[string]any{{"type": "text", "text": "echo " + req.Params.Name + " " + localHeaderVal}},
			}})
		}
	}))
	defer upstream.Close()

	// Real private-endpoint dialer with no fake round-tripper.
	upstreamClient := mcpproxy.NewUpstreamClientWithOptions(mcpproxy.UpstreamClientOptions{Timeout: 5 * time.Second})
	h := newTestHarness(t, nil, harnessOpts{mcpUpstream: upstreamClient})
	owner, _ := h.completeSetup("local-mcp-owner@example.com", "CorrectHorse123!", "Owner", "Local MCP WS", "local-mcp-ws")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()

	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "local-mcp-member@example.com", "member", "Member", "CorrectHorse123!")
	otherWSResp := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other WS", "slug": "other-local-mcp"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	otherWSResp.decode(t, &otherWS)
	eve, _ := h.inviteAndAcceptNewUser(owner.AccessToken, otherWS.Id, "local-mcp-eve@example.com", "owner", "Eve", "CorrectHorse123!")

	serversPath := base + "/mcp-servers"
	createBody := map[string]any{
		"name":        "Local Dev MCP",
		"slug":        "local-dev",
		"endpointUrl": upstream.URL + "/mcp",
		"authScheme":  "bearer",
		"secretValue": localHeaderVal,
	}

	if r := h.request(http.MethodPost, serversPath, createBody, "", nil, true); r.status != http.StatusUnauthorized {
		t.Fatalf("unauth create = %d", r.status)
	}
	if r := h.request(http.MethodPost, serversPath, createBody, member.AccessToken, nil, true); r.status != http.StatusForbidden {
		t.Fatalf("member create = %d", r.status)
	}
	if r := h.request(http.MethodPost, serversPath, createBody, eve.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace create = %d", r.status)
	}

	createResp := h.request(http.MethodPost, serversPath, createBody, owner.AccessToken, nil, true)
	if createResp.status != http.StatusCreated {
		t.Fatalf("create local http mcp server = %d %s", createResp.status, createResp.body)
	}
	if strings.Contains(string(createResp.body), localHeaderVal) {
		t.Fatalf("secret leaked in create response")
	}
	var created apigen.MCPServer
	createResp.decode(t, &created)
	if created.EndpointUrl != upstream.URL+"/mcp" {
		t.Fatalf("endpointUrl = %q, want %q", created.EndpointUrl, upstream.URL+"/mcp")
	}

	syncResp := h.request(http.MethodPost, serversPath+"/"+created.Id.String()+"/sync", nil, owner.AccessToken, nil, true)
	if syncResp.status != http.StatusOK {
		t.Fatalf("sync local http mcp server = %d %s", syncResp.status, syncResp.body)
	}
	if sawAuth.Load() != "Bearer "+localHeaderVal {
		t.Fatalf("sync auth = %v, want Bearer token", sawAuth.Load())
	}
	var synced apigen.MCPServer
	syncResp.decode(t, &synced)
	if len(synced.Tools) != 1 || synced.Tools[0].ToolName != "local_echo" {
		t.Fatalf("unexpected synced tools: %+v", synced.Tools)
	}

	bot := createPiBot(t, h, base, owner.AccessToken, "LocalBot", "local-bot")
	putResp := h.request(http.MethodPut, base+"/bots/"+bot.Id.String()+"/mcp/"+created.Id.String(), map[string]any{
		"enabled":          true,
		"defaultPolicy":    "deny",
		"expectedRevision": 0,
		"toolPolicies":     map[string]string{"local_echo": "allow"},
	}, owner.AccessToken, nil, true)
	if putResp.status != http.StatusOK {
		t.Fatalf("assign bot mcp = %d %s", putResp.status, putResp.body)
	}

	svc := mcpproxy.NewService(h.pool, h.keyRing, upstreamClient, nil, nil)
	res, err := svc.CallBotTool(context.Background(), ws, bot.Id, "local-dev", "local_echo", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallBotTool on local http mcp server failed: %v", err)
	}
	if strings.Contains(res.Text, localHeaderVal) || !strings.Contains(res.Text, "[REDACTED]") {
		t.Fatalf("secret not scrubbed from local mcp tool result: %q", res.Text)
	}
}
