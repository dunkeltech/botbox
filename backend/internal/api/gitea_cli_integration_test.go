// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/api"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/secrets/mitmproxy"
	"github.com/google/uuid"
)

type giteaPublicResolver struct{}

func (giteaPublicResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}

func initBareGiteaRepo(t *testing.T) string {
	t.Helper()
	bareDir := filepath.Join(t.TempDir(), "repo.git")
	seedDir := filepath.Join(t.TempDir(), "seed")
	runGit := func(dir string, args ...string) {
		t.Helper()
		// #nosec G204 -- git is a declared devenv binary operating only on temp test directories.
		cmd := exec.CommandContext(context.Background(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.MkdirAll(bareDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(seedDir, 0o750); err != nil {
		t.Fatal(err)
	}
	runGit(bareDir, "init", "--bare", "--initial-branch=main")
	runGit(bareDir, "config", "http.receivepack", "true")
	runGit(seedDir, "init", "--initial-branch=main")
	runGit(seedDir, "config", "user.name", "Seed")
	runGit(seedDir, "config", "user.email", "seed@example.org")
	if err := os.WriteFile(filepath.Join(seedDir, "README.md"), []byte("seed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(seedDir, "add", "README.md")
	runGit(seedDir, "commit", "-m", "initial")
	runGit(seedDir, "remote", "add", "origin", bareDir)
	runGit(seedDir, "push", "-u", "origin", "main")
	return bareDir
}

func serveGitSmartHTTP(t *testing.T, bareDir string, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/info/refs"):
		service := r.URL.Query().Get("service")
		var cmd *exec.Cmd
		switch service {
		case "git-upload-pack":
			cmd = exec.CommandContext(r.Context(), "git", "upload-pack", "--stateless-rpc", "--advertise-refs", bareDir) // #nosec G204,G702 -- git is a declared devenv binary operating on the test bare repository
		case "git-receive-pack":
			cmd = exec.CommandContext(r.Context(), "git", "receive-pack", "--stateless-rpc", "--advertise-refs", bareDir) // #nosec G204,G702 -- git is a declared devenv binary operating on the test bare repository
		default:
			w.WriteHeader(http.StatusForbidden)
			return
		}
		out, err := cmd.Output()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
		header := fmt.Sprintf("# service=%s\n", service)
		pkt := fmt.Sprintf("%04x%s0000", len(header)+4, header)
		_, _ = io.WriteString(w, pkt) // #nosec G705 -- local smart-HTTP test fixture
		_, _ = w.Write(out)           // #nosec G705 -- local smart-HTTP test fixture
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-upload-pack"):
		cmd := exec.CommandContext(r.Context(), "git", "upload-pack", "--stateless-rpc", bareDir) // #nosec G204,G702 -- git is a declared devenv binary operating on the test bare repository
		cmd.Stdin = r.Body
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
		_, _ = w.Write(out.Bytes()) // #nosec G705 -- local smart-HTTP test fixture
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack"):
		cmd := exec.CommandContext(r.Context(), "git", "receive-pack", "--stateless-rpc", bareDir) // #nosec G204,G702 -- git is a declared devenv binary operating on the test bare repository
		cmd.Stdin = r.Body
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
		_, _ = w.Write(out.Bytes()) // #nosec G705 -- local smart-HTTP test fixture
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestSelfHostedGiteaCLIGrantsAndRevocation(t *testing.T) {
	ctx := context.Background()
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 500})
	owner, _ := h.completeSetup("gitea-cli-owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "gitea-cli")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-gitea-cli")
	mia := createPiBot(t, h, base, owner.AccessToken, "Mia", "mia-gitea-cli")
	origin := "https://gitea.example.org"
	registry := base + "/gitea-instances"
	must := func(method, path string, body any, status int) {
		t.Helper()
		r := h.request(method, path, body, owner.AccessToken, nil, true)
		if r.status != status {
			t.Fatalf("%s %s: status %d want %d: %s", method, path, r.status, status, r.body)
		}
	}
	must(http.MethodPost, registry, map[string]any{"name": "Company Gitea", "origin": origin}, 201)
	for _, bot := range []uuid.UUID{atlas.Id, mia.Id} {
		must(http.MethodPatch, base+"/bots/"+bot.String()+"/egress", map[string]any{"policy": "allowlist", "allowedHosts": []string{"gitea.example.org"}, "expectedRevision": 0}, 200)
	}
	assignments := func(bot uuid.UUID, origins []string) {
		t.Helper()
		must(http.MethodPut, base+"/bots/"+bot.String()+"/gitea-instances", map[string]any{"origins": origins}, 200)
	}

	group := askGroup(t, h, base, owner.AccessToken, "Gitea CLI", atlas.Id, false, 20, []any{}, []any{groupBot(atlas.Id, "lead")})
	botName := "Atlas"
	adapterID := "gitea_api"
	var tryAgain bool
	var savedCredentialPrompt string
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
		if s.ContinuationPrompt != "" {
			if strings.Contains(s.ContinuationPrompt, "saved Gitea credential") {
				savedCredentialPrompt = s.ContinuationPrompt
			}
			if !tryAgain {
				return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Continue with the credential placeholder"})
			}
		}
		input, _ := json.Marshal(map[string]string{"kind": "cli_egress", "adapter_id": adapterID, "target_origin": origin, "reason": "Use Gitea API and Git"})
		return emit(engine.Event{Kind: engine.EventKindToolCall, ToolID: "gitea-credential", ToolName: "request_secret", ToolInput: input})
	}}
	history := func() apigen.ChatHistory {
		t.Helper()
		r := h.request(http.MethodGet, base+"/groups/"+group.Id.String()+"/messages", nil, owner.AccessToken, nil, false)
		var result apigen.ChatHistory
		r.decode(t, &result)
		return result
	}
	start := func() {
		t.Helper()
		postGroup(t, h, base, owner.AccessToken, group.Id, "@"+botName+" configure Gitea")
		drainTurns(t, worker, queue, 2)
	}
	start()
	turns, err := h.queries.ListConversationTurns(ctx, db.ListConversationTurnsParams{WorkspaceID: pgUUID(ws), ConversationID: pgUUID(group.Id)})
	if err != nil || len(turns) == 0 || turns[0].ErrorCode != "secret_request.gitea_not_assigned" {
		t.Fatalf("unassigned bot did not receive gitea_not_assigned: %v %+v", err, turns)
	}

	assignments(atlas.Id, []string{origin})
	assignments(mia.Id, []string{origin})
	const realAPIToken = "fixture-real-gitea-api-token-never-in-sandbox"
	const realGitToken = "fixture-real-gitea-git-token-never-in-sandbox"
	requestWith := func(scope, username, secret string, replace bool) apigen.SecretRequestSummary {
		t.Helper()
		start()
		var pending *apigen.SecretRequestSummary
		for _, message := range history().Messages {
			if sr := message.SecretRequest; sr != nil && string(sr.Status) == "pending" {
				copy := *sr
				pending = &copy
			}
		}
		if pending == nil {
			t.Fatal("no pending Gitea credential request")
		}
		if pending.TargetOrigin != origin+":443" || pending.PlaceholderValue == nil || !strings.HasPrefix(*pending.PlaceholderValue, "botbox-placeholder-") {
			t.Fatalf("wrong origin or missing default placeholder: %+v", pending)
		}
		payload := map[string]any{"secretValue": secret, "scope": scope, "replaceExisting": replace}
		if username != "" {
			payload["username"] = username
		}
		must(http.MethodPost, base+"/secret-requests/"+pending.SecretRequestId.String()+"/fulfill", payload, 200)
		return *pending
	}

	bareRepo := initBareGiteaRepo(t)
	ca, err := mitmproxy.NewBotCA("gitea-upstream")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.LeafCertificate("gitea.example.org")
	if err != nil {
		t.Fatal(err)
	}
	var authenticated atomic.Int64
	var wrongCredential atomic.Bool
	var forceAPI401 atomic.Bool
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/user/login" {
			_, _ = io.WriteString(w, "Public Gitea sign-in")
			return
		}
		if strings.Contains(r.URL.Path, ".git/") {
			username, password, ok := r.BasicAuth()
			namedAuth := username == "alice" && password == realGitToken
			tokenAuth := username == realGitToken && password == "x-oauth-basic" // #nosec G101 -- synthetic test fixture check for Gitea Basic fallback
			if !ok || (!namedAuth && !tokenAuth) {
				wrongCredential.Store(true)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			authenticated.Add(1)
			serveGitSmartHTTP(t, bareRepo, w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			t.Errorf("credentials escaped reviewed API paths: %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if forceAPI401.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "token "+realAPIToken {
			wrongCredential.Store(true)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		authenticated.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/user":
			_, _ = io.WriteString(w, `{"id":7,"login":"fixture-gitea-user","username":"fixture-gitea-user"}`)
		case "/api/v1/repos/team/repo/issues":
			_, _ = io.WriteString(w, `[{"id":11,"number":1,"title":"Gitea Issue One","state":"open"}]`)
		case "/api/v1/repos/team/repo/pulls":
			_, _ = io.WriteString(w, `[{"id":22,"number":2,"title":"Gitea PR Two","state":"open"}]`)
		case "/api/v1/echo":
			_ = json.NewEncoder(w).Encode(map[string]string{"echo": realAPIToken})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	upstream.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*cert}}
	upstream.StartTLS()
	defer upstream.Close()

	makeProxy := func(bot uuid.UUID) (*http.Client, *mitmproxy.Handler, string, []byte) {
		t.Helper()
		botCA, err := mitmproxy.NewBotCA(bot.String())
		if err != nil {
			t.Fatal(err)
		}
		handler, err := api.NewBotEgressProxyHandler(api.BotEgressProxyDeps{
			Pool:            h.pool,
			KeyRing:         h.keyRing,
			WorkspaceID:     ws,
			BotID:           bot,
			CA:              botCA,
			UpstreamRootCAs: ca.CertPool(),
			Now:             h.clock.Now,
			PublicResolver:  giteaPublicResolver{},
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				if address != "8.8.8.8:443" {
					t.Errorf("destination not pinned to validated public IP: %s", address)
				}
				return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(upstream.URL, "https://"))
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		proxyURL, _ := url.Parse(server.URL)
		transport := &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: botCA.CertPool()},
		}
		t.Cleanup(transport.CloseIdleConnections)
		return &http.Client{Transport: transport, Timeout: 5 * time.Second}, handler, server.URL, botCA.CertPEM()
	}
	client, proxy, proxyURL, rootPEM := makeProxy(atlas.Id)
	other, otherProxy, _, _ := makeProxy(mia.Id)

	callAPI := func(c *http.Client, path, placeholder string, want bool) {
		t.Helper()
		before := authenticated.Load()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+path, nil)
		req.Header.Set("Authorization", "token "+placeholder)
		resp, err := c.Do(req)
		if err != nil {
			if want {
				t.Fatal(err)
			}
			if authenticated.Load() != before {
				t.Fatal("revoked request reached upstream")
			}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		if want && resp.StatusCode != 200 {
			t.Fatalf("API %s status %d: %s", path, resp.StatusCode, body)
		}
		if !want && (resp.StatusCode == 200 || authenticated.Load() != before) {
			t.Fatalf("unauthorized credential use on %s: %d", path, resp.StatusCode)
		}
		if strings.Contains(string(body), realAPIToken) {
			t.Fatal("API token echoed into client response")
		}
	}

	// Unauthenticated reachability probe remains permitted over public-DNS MITM.
	publicResp, err := client.Get(origin + "/user/login")
	if err != nil {
		t.Fatal(err)
	}
	_ = publicResp.Body.Close()
	if publicResp.StatusCode != 200 {
		t.Fatalf("public Gitea probe blocked: %d", publicResp.StatusCode)
	}

	ephemeral := requestWith("ephemeral", "", realAPIToken, false)
	placeholder := *ephemeral.PlaceholderValue
	callAPI(client, "/api/v1/user", placeholder, true)
	callAPI(client, "/api/v1/repos/team/repo/issues", placeholder, true)
	callAPI(client, "/api/v1/repos/team/repo/pulls", placeholder, true)
	callAPI(client, "/api/v1/echo", placeholder, true)
	callAPI(client, "/api/v1evil/user", placeholder, false)
	callAPI(other, "/api/v1/user", placeholder, false)

	// Upstream 401 sets X-Botbox-Error without exposing credentials.
	forceAPI401.Store(true)
	req401, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/user", nil)
	req401.Header.Set("Authorization", "token "+placeholder)
	resp401, err := client.Do(req401)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp401.Body.Close()
	if resp401.StatusCode != http.StatusUnauthorized || resp401.Header.Get("X-Botbox-Error") != "secret_request.gitea_auth_rejected" {
		t.Fatalf("unexpected upstream 401 response: status=%d errhdr=%q", resp401.StatusCode, resp401.Header.Get("X-Botbox-Error"))
	}
	forceAPI401.Store(false)

	// Real gt CLI (gitea.com/gitea/cli) executes with only the placeholder and never persists real tokens.
	gtPath, err := exec.LookPath("gt")
	if err != nil {
		t.Fatal("gt is required; run tests inside devenv shell")
	}
	home := t.TempDir()
	rootFile := filepath.Join(home, "root.pem")
	if err = os.WriteFile(rootFile, rootPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	gtEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + home,
		"GITEA_CLI_CONFIG_DIR=" + home,
		"GITEA_CLI_HOST=" + origin,
		"GITEA_TOKEN=" + placeholder,
		"GITEA_CLI_NO_UPDATE_NOTIFIER=1",
		"HTTPS_PROXY=" + proxyURL,
		"HTTP_PROXY=" + proxyURL,
		"NO_PROXY=",
		"SSL_CERT_FILE=" + rootFile,
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"api", "user"}, "fixture-gitea-user"},
		{[]string{"api", "repos/team/repo/issues"}, "Gitea Issue One"},
		{[]string{"api", "repos/team/repo/pulls"}, "Gitea PR Two"},
	} {
		// #nosec G204 -- gt is a declared devenv executable invoked only against the local fake Gitea server.
		cmd := exec.CommandContext(ctx, gtPath, tc.args...)
		cmd.Env = gtEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("gt %v failed: %v %s", tc.args, err, out)
		}
		if !strings.Contains(string(out), tc.want) || strings.Contains(string(out), realAPIToken) {
			t.Fatalf("unexpected gt %v output: %s", tc.args, out)
		}
	}

	h.clock.Advance(16 * time.Minute)
	if err = proxy.RevalidatePassthrough(ctx); err != nil {
		t.Fatal(err)
	}
	callAPI(client, "/api/v1/user", placeholder, false)
	login := h.request(http.MethodPost, "/api/auth/login", map[string]any{"email": "gitea-cli-owner@example.com", "password": "CorrectHorse123!"}, "", nil, true)
	if login.status != 200 {
		t.Fatalf("refresh test login: %d", login.status)
	}
	login.decode(t, &owner)
	drainTurns(t, worker, queue, 2)

	// Persistent bot API grant works across new groups without opening a new card.
	botAPIGrant := requestWith("bot_secret", "", realAPIToken, false)
	callAPI(client, "/api/v1/user", *botAPIGrant.PlaceholderValue, true)
	drainTurns(t, worker, queue, 2)

	planning := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Gitea Planning", lead: atlas.Id, turnLimit: 20, members: []any{groupBot(mia.Id, ""), groupBot(atlas.Id, "lead")},
	})
	postGroup(t, h, base, owner.AccessToken, planning.Id, "Check Gitea issues")
	drainTurns(t, worker, queue, 2)
	planningHistory := groupHistory(t, h, base, owner.AccessToken, planning.Id)
	if !strings.Contains(savedCredentialPrompt, "GITEA_TOKEN=botbox-placeholder-") ||
		!strings.Contains(savedCredentialPrompt, "GITEA_CLI_HOST="+origin) ||
		strings.Contains(savedCredentialPrompt, realAPIToken) {
		t.Fatalf("lead did not receive safe Gitea CLI guidance: %q", savedCredentialPrompt)
	}
	if len(planningHistory.Turns) != 1 || planningHistory.Turns[0].Status != "completed" || getGroup(t, h, base, owner.AccessToken, planning.Id).Paused {
		t.Fatal("expected saved Gitea credential turn to complete without pausing group")
	}

	// API grant does NOT satisfy gitea_git or another bot.
	for _, tc := range []struct{ adapter, name string }{{"gitea_git", "Atlas"}, {"gitea_api", "Mia"}} {
		adapterID = tc.adapter
		savedCredentialPrompt = ""
		postGroup(t, h, base, owner.AccessToken, planning.Id, "@"+tc.name+" check Gitea")
		drainTurns(t, worker, queue, 2)
		if savedCredentialPrompt != "" {
			t.Fatalf("unexpected saved credential for %s with %s", tc.name, tc.adapter)
		}
		msgs := groupHistory(t, h, base, owner.AccessToken, planning.Id).Messages
		card := msgs[len(msgs)-1].SecretRequest
		if card == nil || card.Status != "pending" {
			t.Fatal("expected human secret request when scoped credential is missing")
		}
		must(http.MethodPost, base+"/secret-requests/"+card.SecretRequestId.String()+"/deny", nil, 200)
		drainTurns(t, worker, queue, 2)
	}

	// Failed probe can still ask human to replace saved credential.
	tryAgain = true
	adapterID = "gitea_api"
	start()
	tryAgain = false
	var replacement *apigen.SecretRequestSummary
	for _, m := range history().Messages {
		if card := m.SecretRequest; card != nil && card.Status == "pending" {
			replacement = card
			break
		}
	}
	if replacement == nil {
		t.Fatal("expected human request after retrying saved credential")
	}
	must(http.MethodPost, base+"/secret-requests/"+replacement.SecretRequestId.String()+"/deny", nil, 200)
	drainTurns(t, worker, queue, 2)

	// Workspace storage is bound to the approved bot and requires fresh approval after reassignment.
	assignments(atlas.Id, []string{})
	if err = proxy.RevalidatePassthrough(ctx); err != nil {
		t.Fatal(err)
	}
	assignments(atlas.Id, []string{origin})
	callAPI(client, "/api/v1/user", placeholder, false)
	drainTurns(t, worker, queue, 2)

	// Pre-binding workspace secrets must never supply or block a new grant.
	legacyID := uuid.New()
	legacy, err := h.keyRing.Encrypt([]byte(realAPIToken), secrets.SecretAAD(ws, "workspace", legacyID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.queries.CreateWorkspaceSecretWithAdapter(ctx, db.CreateWorkspaceSecretWithAdapterParams{
		ID: pgUUID(legacyID), WorkspaceID: pgUUID(ws), Name: "legacy gitea", DomainMatch: "gitea.example.org",
		AdapterID: "gitea_api", AuthScheme: "token", HeaderName: "Authorization",
		KekID: legacy.KeyID, WrappedDek: legacy.WrappedDEK, EncryptedValue: legacy.Ciphertext, MaskedPreview: "••••••••",
	}); err != nil {
		t.Fatal(err)
	}
	callAPI(client, "/api/v1/user", placeholder, false)

	wsGrant := requestWith("workspace_secret", "", realAPIToken, false)
	callAPI(client, "/api/v1/user", *wsGrant.PlaceholderValue, true)
	callAPI(other, "/api/v1/user", placeholder, false)
	result := h.request(http.MethodGet, base+"/bots/"+atlas.Id.String()+"/secrets", nil, owner.AccessToken, nil, false)
	var atlasSecrets apigen.SecretListResponse
	result.decode(t, &atlasSecrets)
	if result.status != http.StatusOK || len(atlasSecrets.Secrets) != 1 || atlasSecrets.Secrets[0].BotId == nil || *atlasSecrets.Secrets[0].BotId != atlas.Id {
		t.Fatalf("expected only Atlas's approved workspace credential: %d %s", result.status, result.body)
	}
	metadata := atlasSecrets.Secrets[0]
	must(http.MethodPut, base+"/secrets/"+metadata.Id.String(), map[string]any{
		"name": metadata.Name, "domainMatch": "other.example.org", "authScheme": "token",
	}, http.StatusBadRequest)
	must(http.MethodPut, base+"/secrets/"+metadata.Id.String(), map[string]any{
		"name": metadata.Name, "domainMatch": metadata.DomainMatch, "authScheme": "token",
		"pathPrefix": "/api/v1/", "headerName": "X-Custom-Auth",
	}, http.StatusOK)
	drainTurns(t, worker, queue, 2)
	replacementGrant := requestWith("workspace_secret", "", realAPIToken, true)
	callAPI(client, "/api/v1/user", *replacementGrant.PlaceholderValue, true)
	replaced, err := h.queries.GetWorkspaceSecretByWorkspaceAndID(ctx, db.GetWorkspaceSecretByWorkspaceAndIDParams{
		WorkspaceID: pgUUID(ws), ID: pgUUID(metadata.Id),
	})
	if err != nil || replaced.PathPrefix != "" || replaced.HeaderName != "Authorization" || replaced.GiteaBotID != pgUUID(atlas.Id) {
		t.Fatalf("replacement did not restore the reviewed settings on the existing grant: %v", err)
	}
	drainTurns(t, worker, queue, 2)
	atlasGroup := group
	group = askGroup(t, h, base, owner.AccessToken, "Mia Gitea CLI", mia.Id, false, 20, []any{}, []any{groupBot(mia.Id, "lead")})
	botName = "Mia"
	miaGrant := requestWith("workspace_secret", "", realAPIToken, false)
	callAPI(other, "/api/v1/user", *miaGrant.PlaceholderValue, true)
	drainTurns(t, worker, queue, 2)
	group = atlasGroup
	botName = "Atlas"
	assignments(atlas.Id, []string{})
	if err = proxy.RevalidatePassthrough(ctx); err != nil {
		t.Fatal(err)
	}
	assignments(atlas.Id, []string{origin})
	callAPI(client, "/api/v1/user", placeholder, false)
	callAPI(other, "/api/v1/user", *miaGrant.PlaceholderValue, true)
	drainTurns(t, worker, queue, 2)
	fresh := requestWith("workspace_secret", "", realAPIToken, false)
	callAPI(client, "/api/v1/user", *fresh.PlaceholderValue, true)
	drainTurns(t, worker, queue, 2)

	// Separate gitea_git grant coexists with gitea_api on the SAME host without conflict!
	adapterID = "gitea_git"
	gitGrant := requestWith("bot_secret", "alice", realGitToken, false)
	_ = gitGrant
	callAPI(client, "/api/v1/user", *fresh.PlaceholderValue, true)

	// Real git clone, fetch, and push over HTTPS through the proxy.
	workDir := filepath.Join(t.TempDir(), "work")
	gitEnv := append(append([]string{}, gtEnv...), "GIT_SSL_CAINFO="+rootFile, "GIT_TERMINAL_PROMPT=0")
	runGit := func(dir string, args ...string) string {
		t.Helper()
		// #nosec G204 -- git is a declared devenv binary talking only to the local fake Gitea proxy.
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = gitEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v %s", args, err, out)
		}
		return string(out)
	}
	runGit(t.TempDir(), "clone", origin+"/team/repo.git", workDir)
	runGit(workDir, "config", "user.name", "Alice")
	runGit(workDir, "config", "user.email", "alice@example.org")
	if err := os.WriteFile(filepath.Join(workDir, "HELLO.txt"), []byte("hello gitea\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(workDir, "add", "HELLO.txt")
	runGit(workDir, "commit", "-m", "add hello")
	runGit(workDir, "push", "origin", "main")
	runGit(workDir, "fetch", "origin")

	// Also verify empty-username fallback (x-oauth-basic) works on gitea_git.
	tryAgain = true
	_ = requestWith("bot_secret", "", realGitToken, true)
	tryAgain = false
	drainTurns(t, worker, queue, 2)
	runGit(workDir, "fetch", "origin")

	// Removing workspace instance revokes all API and Git grants across both scopes.
	must(http.MethodDelete, registry, map[string]any{"origin": origin}, 204)
	if err = proxy.RevalidatePassthrough(ctx); err != nil {
		t.Fatal(err)
	}
	if err = otherProxy.RevalidatePassthrough(ctx); err != nil {
		t.Fatal(err)
	}
	must(http.MethodPost, registry, map[string]any{"name": "Company Gitea", "origin": origin}, 201)
	assignments(atlas.Id, []string{origin})
	callAPI(client, "/api/v1/user", placeholder, false)

	if wrongCredential.Load() {
		t.Fatal("upstream received a placeholder, wrong header, or wrong credential")
	}
	for _, m := range history().Messages {
		if strings.Contains(m.Content, realAPIToken) || strings.Contains(m.Content, realGitToken) {
			t.Fatal("token leaked into chat")
		}
	}
	if strings.Contains(h.logs.String(), realAPIToken) || strings.Contains(h.logs.String(), realGitToken) {
		t.Fatal("token leaked into logs")
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	_ = filepath.WalkDir(home, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr == nil && !entry.IsDir() {
			rel, relErr := filepath.Rel(home, path)
			if relErr != nil {
				return relErr
			}
			data, _ := root.ReadFile(rel)
			if strings.Contains(string(data), realAPIToken) || strings.Contains(string(data), realGitToken) {
				t.Error("token persisted in gt files")
			}
		}
		return nil
	})
}

func TestLegacyWorkspaceSecretCannotBypassGiteaBoundary(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("legacy-gitea@example.com", "CorrectHorse123!", "Owner", "Workspace", "legacy-gitea")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	bot := createPiBot(t, h, base, owner.AccessToken, "Atlas", "legacy-gitea-atlas")
	origin := "https://gitea.example.org"
	must := func(method, path string, body any, status int) {
		t.Helper()
		r := h.request(method, path, body, owner.AccessToken, nil, true)
		if r.status != status {
			t.Fatalf("%s %s status %d: %s", method, path, r.status, r.body)
		}
	}
	must(http.MethodPost, base+"/secrets", map[string]any{"name": "legacy-gitea-token", "domainMatch": "example.org", "matchSubdomains": true, "authScheme": "token", "headerName": "Authorization", "value": "fixture-legacy-gitea-token"}, 201)
	register := func() {
		t.Helper()
		must(http.MethodPost, base+"/gitea-instances", map[string]any{"name": "Gitea", "origin": origin}, 201)
	}
	register()
	ca, err := mitmproxy.NewBotCA("legacy-gitea-upstream")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.LeafCertificate("gitea.example.org")
	if err != nil {
		t.Fatal(err)
	}
	var reached atomic.Int64
	var credentialLeaked atomic.Bool
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		if r.Header.Get("Authorization") != "" {
			credentialLeaked.Store(true)
		}
		w.WriteHeader(200)
	}))
	upstream.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*cert}}
	upstream.StartTLS()
	defer upstream.Close()
	botCA, err := mitmproxy.NewBotCA("legacy-gitea-bot")
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := api.NewBotEgressProxyHandler(api.BotEgressProxyDeps{
		Pool:            h.pool,
		KeyRing:         h.keyRing,
		WorkspaceID:     ws,
		BotID:           bot.Id,
		CA:              botCA,
		UpstreamRootCAs: ca.CertPool(),
		PublicResolver:  giteaPublicResolver{},
		Now:             h.clock.Now,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(upstream.URL, "https://"))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(proxy)
	defer server.Close()
	proxyURL, _ := url.Parse(server.URL)
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: botCA.CertPool()}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}

	denied := func() {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/user", nil)
		req.Header.Set("Authorization", "token botbox-placeholder-legacy")
		response, err := client.Do(req)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode < 400 {
				t.Fatalf("legacy credential bypass: %d", response.StatusCode)
			}
		}
		if reached.Load() != 0 || credentialLeaked.Load() {
			t.Fatal("legacy wildcard secret bypassed the reviewed Gitea boundary")
		}
	}
	denied()
	must(http.MethodPatch, base+"/bots/"+bot.Id.String()+"/egress", map[string]any{"policy": "allowlist", "allowedHosts": []string{"gitea.example.org"}, "expectedRevision": 0}, 200)
	denied()
	assignments := base + "/bots/" + bot.Id.String() + "/gitea-instances"
	must(http.MethodPut, assignments, map[string]any{"origins": []string{origin}}, 200)
	denied()
	must(http.MethodDelete, base+"/gitea-instances", map[string]any{"origin": origin}, 204)
	denied()
	register()
	must(http.MethodPut, assignments, map[string]any{"origins": []string{origin}}, 200)
	denied()
}
