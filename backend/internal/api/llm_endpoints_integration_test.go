// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/budgets"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/llmendpoints"
	"github.com/dunkeltech/botbox/backend/internal/netguard"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
)

const llmEndpointTestKey = "sk-local-endpoint-secret-7d1"

// fakeModelServer answers GET /v1/models like LM Studio and records the
// Authorization header it received.
func fakeModelServer(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		_, _ = fmt.Fprint(w, `{"object":"list","data":[{"id":"thinkingmachines/inkling-2-mini"},{"id":"qwen2.5-coder:7b"}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv, &gotAuth
}

func TestLLMEndpointCRUDRBACIsolationAndSecretHandling(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{turnQueue: &fakeTurnQueue{}})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Local Alpha", "local-alpha")
	ws := owner.ActiveWorkspace.Id
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	base := "/api/workspaces/" + ws.String() + "/llm-endpoints"
	modelSrv, gotAuth := fakeModelServer(t)

	valid := map[string]any{"name": "LM Studio", "baseUrl": modelSrv.URL + "/v1/", "apiKey": llmEndpointTestKey}

	if res := h.request(http.MethodPost, base, valid, "", nil, true); res.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create=%d", res.status)
	}
	if res := h.request(http.MethodGet, base, nil, "", nil, false); res.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list=%d", res.status)
	}
	for name, token := range map[string]string{"member": member.AccessToken, "viewer": viewer.AccessToken} {
		if res := h.request(http.MethodPost, base, valid, token, nil, true); res.status != http.StatusForbidden {
			t.Fatalf("%s create=%d, want 403", name, res.status)
		}
	}

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"missing baseUrl", map[string]any{"name": "x"}},
		{"empty name", map[string]any{"name": " ", "baseUrl": "http://localhost:1234/v1"}},
		{"long name", map[string]any{"name": strings.Repeat("n", 101), "baseUrl": "http://localhost:1234/v1"}},
		{"ftp scheme", map[string]any{"name": "x", "baseUrl": "ftp://localhost/v1"}},
		{"credentials in url", map[string]any{"name": "x", "baseUrl": "http://user:pw@localhost:1234/v1"}}, //nolint:gosec // synthetic rejected input
		{"query", map[string]any{"name": "x", "baseUrl": "http://localhost:1234/v1?key=1"}},
		{"metadata", map[string]any{"name": "x", "baseUrl": "http://169.254.169.254/latest"}},
		{"multicast", map[string]any{"name": "x", "baseUrl": "http://224.0.0.1:1234"}},
		{"too long", map[string]any{"name": "x", "baseUrl": "http://localhost:1234/" + strings.Repeat("v", 520)}},
		{"header injection key", map[string]any{"name": "x", "baseUrl": "http://localhost:1234/v1", "apiKey": "a\r\nX-Evil: 1"}}, //nolint:gosec // synthetic rejected input
		{"empty key", map[string]any{"name": "x", "baseUrl": "http://localhost:1234/v1", "apiKey": ""}},
		{"oversized key", map[string]any{"name": "x", "baseUrl": "http://localhost:1234/v1", "apiKey": strings.Repeat("k", 4097)}},
		{"unknown field", map[string]any{"name": "x", "baseUrl": "http://localhost:1234/v1", "secret": "y"}},
		{"wrong type", map[string]any{"name": "x", "baseUrl": 1234}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if res := h.request(http.MethodPost, base, tc.body, owner.AccessToken, nil, true); res.status != http.StatusBadRequest {
				t.Fatalf("status=%d %s, want 400", res.status, res.body)
			}
		})
	}

	created := h.request(http.MethodPost, base, valid, admin.AccessToken, nil, true)
	if created.status != http.StatusCreated {
		t.Fatalf("admin create=%d %s", created.status, created.body)
	}
	var endpoint apigen.LLMEndpoint
	created.decode(t, &endpoint)
	if endpoint.BaseUrl != modelSrv.URL+"/v1" || !endpoint.HasApiKey || endpoint.BotCount != 0 {
		t.Fatalf("created endpoint = %+v", endpoint)
	}
	if res := h.request(http.MethodPost, base, valid, owner.AccessToken, nil, true); res.status != http.StatusConflict {
		t.Fatalf("duplicate name=%d", res.status)
	}

	// The key is write-only: never in list, create, update, audit or logs.
	list := h.request(http.MethodGet, base, nil, viewer.AccessToken, nil, false)
	if list.status != http.StatusOK {
		t.Fatalf("viewer list=%d", list.status)
	}
	var endpoints apigen.LLMEndpointList
	list.decode(t, &endpoints)
	if len(endpoints.Endpoints) != 1 || endpoints.Endpoints[0].Id != endpoint.Id {
		t.Fatalf("list = %+v", endpoints)
	}
	audit := h.request(http.MethodGet, "/api/workspaces/"+ws.String()+"/audit-logs", nil, owner.AccessToken, nil, false)
	for name, body := range map[string][]byte{"create": created.body, "list": list.body, "audit": audit.body, "logs": h.logs.Bytes()} {
		if strings.Contains(string(body), llmEndpointTestKey) {
			t.Fatalf("%s leaks the endpoint API key", name)
		}
	}
	var stored []byte
	if err := h.pool.QueryRow(context.Background(), `SELECT encrypted_value FROM llm_endpoints WHERE id = $1`, endpoint.Id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), llmEndpointTestKey) {
		t.Fatal("API key stored in plaintext")
	}

	// Model discovery sends the key upstream as a bearer token only.
	modelsPath := base + "/" + endpoint.Id.String() + "/models"
	if res := h.request(http.MethodGet, modelsPath, nil, viewer.AccessToken, nil, false); res.status != http.StatusForbidden {
		t.Fatalf("viewer models=%d, want 403", res.status)
	}
	if res := h.request(http.MethodGet, modelsPath, nil, "", nil, false); res.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated models=%d", res.status)
	}
	models := h.request(http.MethodGet, modelsPath, nil, member.AccessToken, nil, false)
	if models.status != http.StatusOK {
		t.Fatalf("member models=%d %s", models.status, models.body)
	}
	var modelList apigen.LLMEndpointModelList
	models.decode(t, &modelList)
	if fmt.Sprint(modelList.Models) != "[qwen2.5-coder:7b thinkingmachines/inkling-2-mini]" || *gotAuth != "Bearer "+llmEndpointTestKey {
		t.Fatalf("models=%v auth=%q", modelList.Models, *gotAuth)
	}
	if strings.Contains(string(models.body), llmEndpointTestKey) {
		t.Fatal("model list leaks the API key")
	}

	// Update: rename, clear the key, reject a combined set and clear.
	epPath := base + "/" + endpoint.Id.String()
	for name, token := range map[string]string{"member": member.AccessToken, "viewer": viewer.AccessToken} {
		if res := h.request(http.MethodPatch, epPath, map[string]any{"name": "x"}, token, nil, true); res.status != http.StatusForbidden {
			t.Fatalf("%s update=%d", name, res.status)
		}
		if res := h.request(http.MethodDelete, epPath, nil, token, nil, true); res.status != http.StatusForbidden {
			t.Fatalf("%s delete=%d", name, res.status)
		}
	}
	if res := h.request(http.MethodPatch, epPath, map[string]any{"apiKey": "x", "clearApiKey": true}, owner.AccessToken, nil, true); res.status != http.StatusBadRequest {
		t.Fatalf("combined key update=%d", res.status)
	}
	if res := h.request(http.MethodPatch, epPath, map[string]any{"baseUrl": "http://[fe80::1]:1234/v1"}, owner.AccessToken, nil, true); res.status != http.StatusBadRequest {
		t.Fatalf("link-local update=%d", res.status)
	}
	updated := h.request(http.MethodPatch, epPath, map[string]any{"name": "LM Studio Mac", "clearApiKey": true}, owner.AccessToken, nil, true)
	var afterUpdate apigen.LLMEndpoint
	updated.decode(t, &afterUpdate)
	if updated.status != http.StatusOK || afterUpdate.HasApiKey || afterUpdate.Name != "LM Studio Mac" || afterUpdate.BaseUrl != endpoint.BaseUrl {
		t.Fatalf("update=%d %+v", updated.status, afterUpdate)
	}
	if res := h.request(http.MethodGet, modelsPath, nil, owner.AccessToken, nil, false); res.status != http.StatusOK || *gotAuth != "" {
		t.Fatalf("models without key=%d auth=%q", res.status, *gotAuth)
	}

	// Cross-workspace access is not found, never forbidden.
	otherRes := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Local Beta", "slug": "local-beta"}, owner.AccessToken, nil, true)
	var other apigen.WorkspaceSummary
	otherRes.decode(t, &other)
	otherBase := "/api/workspaces/" + other.Id.String() + "/llm-endpoints/" + endpoint.Id.String()
	for _, tc := range []struct{ method, path string }{
		{http.MethodPatch, otherBase}, {http.MethodDelete, otherBase}, {http.MethodGet, otherBase + "/models"},
	} {
		if res := h.request(tc.method, tc.path, map[string]any{"name": "steal"}, owner.AccessToken, nil, true); res.status != http.StatusNotFound {
			t.Fatalf("cross-workspace %s %s=%d", tc.method, tc.path, res.status)
		}
	}
	outsider, _ := h.inviteAndAcceptNewUser(owner.AccessToken, other.Id, "outsider@example.com", "owner", "Outsider", "CorrectHorse123!")
	if res := h.request(http.MethodGet, base, nil, outsider.AccessToken, nil, false); res.status != http.StatusNotFound {
		t.Fatalf("outsider list=%d", res.status)
	}
	if res := h.request(http.MethodGet, base+"/"+uuid.NewString()+"/models", nil, owner.AccessToken, nil, false); res.status != http.StatusNotFound {
		t.Fatalf("unknown endpoint models=%d", res.status)
	}
	if res := h.request(http.MethodGet, base+"/not-a-uuid/models", nil, owner.AccessToken, nil, false); res.status != http.StatusBadRequest {
		t.Fatalf("invalid id models=%d", res.status)
	}

	if res := h.request(http.MethodDelete, epPath, nil, owner.AccessToken, nil, true); res.status != http.StatusNoContent {
		t.Fatalf("delete=%d %s", res.status, res.body)
	}
	if res := h.request(http.MethodDelete, epPath, nil, owner.AccessToken, nil, true); res.status != http.StatusNotFound {
		t.Fatalf("second delete=%d", res.status)
	}
}

func TestLLMEndpointModelsFailClosedWhenEndpointIsDownSlowOrDenied(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(release) })
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("control-plane address reached through model discovery")
	}))
	t.Cleanup(denied.Close)
	_, deniedPort, _ := strings.Cut(strings.TrimPrefix(denied.URL, "http://"), ":")
	client := llmendpoints.NewHTTPClient(nil, []netguard.HostPort{{Host: "127.0.0.1", Port: deniedPort}}, 0, 50*time.Millisecond)

	h := newTestHarness(t, nil, harnessOpts{llmEndpointClient: client})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Local", "local")
	base := "/api/workspaces/" + owner.ActiveWorkspace.Id.String() + "/llm-endpoints"
	down := httptest.NewServer(http.NotFoundHandler())
	downURL := down.URL
	down.Close()

	for name, url := range map[string]string{"down": downURL + "/v1", "slow": slow.URL + "/v1", "denied": denied.URL + "/v1"} {
		t.Run(name, func(t *testing.T) {
			res := h.request(http.MethodPost, base, map[string]any{"name": name, "baseUrl": url, "apiKey": llmEndpointTestKey}, owner.AccessToken, nil, true)
			var ep apigen.LLMEndpoint
			res.decode(t, &ep)
			models := h.request(http.MethodGet, base+"/"+ep.Id.String()+"/models", nil, owner.AccessToken, nil, false)
			if models.status != http.StatusBadGateway || models.errorCode(t) != "llm_endpoint.unreachable" {
				t.Fatalf("models=%d %s", models.status, models.body)
			}
			if strings.Contains(string(models.body), llmEndpointTestKey) || strings.Contains(string(models.body), "127.0.0.1") {
				t.Fatalf("error leaks details: %s", models.body)
			}
		})
	}
	if strings.Contains(h.logs.String(), llmEndpointTestKey) {
		t.Fatal("logs leak the endpoint API key")
	}
}

func TestOpenAICompatibleBotBindingValidationAndEndpointLifecycle(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{turnQueue: &fakeTurnQueue{}})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Local Alpha", "local-alpha")
	ws := owner.ActiveWorkspace.Id
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	base := "/api/workspaces/" + ws.String()

	createEndpoint := func(wsPath, name string) apigen.LLMEndpoint {
		t.Helper()
		res := h.request(http.MethodPost, wsPath+"/llm-endpoints", map[string]any{"name": name, "baseUrl": "http://localhost:1234/v1"}, owner.AccessToken, nil, true)
		if res.status != http.StatusCreated {
			t.Fatalf("create endpoint=%d %s", res.status, res.body)
		}
		var ep apigen.LLMEndpoint
		res.decode(t, &ep)
		return ep
	}
	endpoint := createEndpoint(base, "LM Studio")
	otherRes := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Beta", "slug": "beta"}, owner.AccessToken, nil, true)
	var other apigen.WorkspaceSummary
	otherRes.decode(t, &other)
	foreign := createEndpoint("/api/workspaces/"+other.Id.String(), "Foreign")

	bot := func(extra map[string]any) map[string]any {
		body := map[string]any{
			"name": "Local", "avatarSeed": "local", "llmMode": "cli",
			"llmProvider": "openai-compatible", "llmModel": "qwen2.5-coder:7b",
			"llmEndpointId": endpoint.Id.String(),
		}
		for k, v := range extra {
			if v == nil {
				delete(body, k)
			} else {
				body[k] = v
			}
		}
		return body
	}
	for _, tc := range []struct {
		name   string
		body   map[string]any
		status int
	}{
		{"missing endpoint", bot(map[string]any{"llmEndpointId": nil}), http.StatusBadRequest},
		{"unknown endpoint", bot(map[string]any{"llmEndpointId": uuid.NewString()}), http.StatusNotFound},
		{"cross-workspace endpoint", bot(map[string]any{"llmEndpointId": foreign.Id.String()}), http.StatusNotFound},
		{"invalid endpoint id", bot(map[string]any{"llmEndpointId": "nope"}), http.StatusBadRequest},
		{"model with space", bot(map[string]any{"llmModel": "qwen coder"}), http.StatusBadRequest},
		{"model with newline", bot(map[string]any{"llmModel": "qwen\nx"}), http.StatusBadRequest},
		{"context too small", bot(map[string]any{"llmContextWindow": 2047}), http.StatusBadRequest},
		{"context too large", bot(map[string]any{"llmContextWindow": 2000001}), http.StatusBadRequest},
		{"context wrong type", bot(map[string]any{"llmContextWindow": "big"}), http.StatusBadRequest},
		{"image input wrong type", bot(map[string]any{"llmImageInput": "yes"}), http.StatusBadRequest},
		{"endpoint on other provider", bot(map[string]any{"llmProvider": "openrouter", "llmModel": "openrouter/auto"}), http.StatusBadRequest},
		{"context on other provider", bot(map[string]any{"llmProvider": "openrouter", "llmModel": "openrouter/auto", "llmEndpointId": nil, "llmContextWindow": 4096}), http.StatusBadRequest},
		{"image input on other provider", bot(map[string]any{"llmProvider": "anthropic", "llmModel": "sonnet", "llmEndpointId": nil, "llmImageInput": false}), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if res := h.request(http.MethodPost, base+"/bots", tc.body, owner.AccessToken, nil, true); res.status != tc.status {
				t.Fatalf("status=%d %s, want %d", res.status, res.body, tc.status)
			}
		})
	}
	if res := h.request(http.MethodPost, base+"/bots", bot(nil), viewer.AccessToken, nil, true); res.status != http.StatusForbidden {
		t.Fatalf("viewer create=%d", res.status)
	}
	if res := h.request(http.MethodPost, base+"/bots", bot(nil), "", nil, true); res.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create=%d", res.status)
	}

	created := h.request(http.MethodPost, base+"/bots", bot(map[string]any{"llmContextWindow": 65536, "llmImageInput": true}), member.AccessToken, nil, true)
	if created.status != http.StatusCreated {
		t.Fatalf("member create=%d %s", created.status, created.body)
	}
	var b apigen.Bot
	created.decode(t, &b)
	if b.LlmEndpointId == nil || *b.LlmEndpointId != endpoint.Id || b.LlmContextWindow == nil || *b.LlmContextWindow != 65536 || b.LlmImageInput == nil || !*b.LlmImageInput {
		t.Fatalf("created bot = %+v", b)
	}
	botPath := base + "/bots/" + b.Id.String()

	// Computer start requires a price under the canonical provider, as for every provider.
	env := h.request(http.MethodPost, botPath+"/environment/start", nil, owner.AccessToken, nil, true)
	if env.status != http.StatusConflict || env.errorCode(t) != "environment.model_price_required" {
		t.Fatalf("start without price=%d %s", env.status, env.body)
	}
	setEnvironmentModelPrice(t, h, base, owner.AccessToken, "openai-compatible", "qwen2.5-coder:7b")

	// Deleting an endpoint in use is refused; the bot keeps working.
	epPath := base + "/llm-endpoints/" + endpoint.Id.String()
	if res := h.request(http.MethodDelete, epPath, nil, owner.AccessToken, nil, true); res.status != http.StatusConflict || res.errorCode(t) != "llm_endpoint.in_use" {
		t.Fatalf("delete in use=%d %s", res.status, res.body)
	}
	list := h.request(http.MethodGet, base+"/llm-endpoints", nil, owner.AccessToken, nil, false)
	var endpoints apigen.LLMEndpointList
	list.decode(t, &endpoints)
	if endpoints.Endpoints[0].BotCount != 1 {
		t.Fatalf("bot count = %+v", endpoints.Endpoints)
	}

	// Updates keep unspecified endpoint fields and validate new ones.
	if res := h.request(http.MethodPatch, botPath, map[string]any{"llmEndpointId": foreign.Id.String()}, member.AccessToken, nil, true); res.status != http.StatusNotFound {
		t.Fatalf("cross-workspace rebind=%d", res.status)
	}
	if res := h.request(http.MethodPatch, botPath, map[string]any{"llmModel": "bad model"}, member.AccessToken, nil, true); res.status != http.StatusBadRequest {
		t.Fatalf("bad model update=%d", res.status)
	}
	upd := h.request(http.MethodPatch, botPath, map[string]any{"llmModel": "thinkingmachines/inkling-2-mini"}, member.AccessToken, nil, true)
	var afterModel apigen.Bot
	upd.decode(t, &afterModel)
	if upd.status != http.StatusOK || afterModel.LlmEndpointId == nil || *afterModel.LlmContextWindow != 65536 || !*afterModel.LlmImageInput {
		t.Fatalf("model update=%d %+v", upd.status, afterModel)
	}

	// Switching provider clears the endpoint fields, which frees the endpoint.
	sw := h.request(http.MethodPatch, botPath, map[string]any{"llmProvider": "openrouter", "llmModel": "openrouter/auto"}, member.AccessToken, nil, true)
	var switched apigen.Bot
	sw.decode(t, &switched)
	if sw.status != http.StatusOK || switched.LlmEndpointId != nil || switched.LlmContextWindow != nil || switched.LlmImageInput != nil {
		t.Fatalf("provider switch=%d %+v", sw.status, switched)
	}
	if res := h.request(http.MethodPatch, botPath, map[string]any{"llmProvider": "openai-compatible", "llmModel": "qwen2.5-coder:7b"}, member.AccessToken, nil, true); res.status != http.StatusBadRequest {
		t.Fatalf("switch back without endpoint=%d", res.status)
	}
	if res := h.request(http.MethodDelete, epPath, nil, owner.AccessToken, nil, true); res.status != http.StatusNoContent {
		t.Fatalf("delete unused=%d %s", res.status, res.body)
	}
	if res := h.request(http.MethodPatch, botPath, map[string]any{"llmProvider": "openai-compatible", "llmModel": "qwen2.5-coder:7b", "llmEndpointId": endpoint.Id.String()}, member.AccessToken, nil, true); res.status != http.StatusNotFound {
		t.Fatalf("bind deleted endpoint=%d", res.status)
	}
}

func TestWorkspaceDeleteCascadesLLMEndpointsAndBots(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Keep", "keep")
	res := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Gone", "slug": "gone"}, owner.AccessToken, nil, true)
	var gone apigen.WorkspaceSummary
	res.decode(t, &gone)
	base := "/api/workspaces/" + gone.Id.String()
	epRes := h.request(http.MethodPost, base+"/llm-endpoints", map[string]any{"name": "LM", "baseUrl": "http://localhost:1234/v1"}, owner.AccessToken, nil, true)
	var ep apigen.LLMEndpoint
	epRes.decode(t, &ep)
	if r := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Local", "avatarSeed": "local", "llmMode": "cli", "llmProvider": "openai-compatible",
		"llmModel": "qwen2.5-coder:7b", "llmEndpointId": ep.Id.String(),
	}, owner.AccessToken, nil, true); r.status != http.StatusCreated {
		t.Fatalf("create bot=%d %s", r.status, r.body)
	}
	if r := h.request(http.MethodDelete, base, nil, owner.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("delete workspace=%d %s", r.status, r.body)
	}
	var n int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM llm_endpoints WHERE workspace_id = $1`, gone.Id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("endpoints left=%d err=%v", n, err)
	}
}

func TestOpenAICompatibleProxyResolvesEndpointLiveAndSettlesZeroPricedUsage(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Local", "local")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	var auths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		auths = append(auths, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n"+
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":5}}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)

	epRes := h.request(http.MethodPost, base+"/llm-endpoints", map[string]any{"name": "LM Studio", "baseUrl": upstream.URL + "/v1"}, owner.AccessToken, nil, true)
	var ep apigen.LLMEndpoint
	epRes.decode(t, &ep)
	botRes := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Local", "avatarSeed": "local", "llmMode": "cli", "llmProvider": "openai-compatible",
		"llmModel": "qwen2.5-coder:7b", "llmEndpointId": ep.Id.String(),
	}, owner.AccessToken, nil, true)
	var bot apigen.Bot
	botRes.decode(t, &bot)

	resolve := secrets.CLIProviderResolver(h.queries, h.keyRing, ws, bot.Id)
	proxy, err := llmproxy.NewScopedHandler(ws.String(), bot.Id.String(), resolve, &llmproxy.Options{
		Admit:          budgets.ProxyAdmission(h.pool, ws, bot.Id, h.clock.Now),
		EndpointClient: llmendpoints.NewHTTPClient(nil, nil, 0, 5*time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func(model string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/llm/openai-compatible/chat/completions",
			strings.NewReader(`{"model":"`+model+`","stream":true,"stream_options":{"include_usage":true},"messages":[]}`))
		req.Header.Set("Authorization", "Bearer botbox-placeholder")
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		if rec.Code != want || strings.Contains(rec.Body.String(), llmEndpointTestKey) {
			t.Fatalf("model %s: status=%d want=%d body=%s", model, rec.Code, want, rec.Body.String())
		}
	}
	// Engine and proxy see the keyless endpoint without any provider secret.
	cfg, err := resolve(context.Background(), bot.Id.String(), llmproxy.ProviderOpenAICompatible)
	if err != nil || cfg.AuthKind != llmproxy.AuthKindNone || cfg.UpstreamURL != upstream.URL+"/v1" {
		t.Fatalf("resolved %+v err=%v", cfg, err)
	}
	if _, err := secrets.CLIProviderResolver(h.queries, h.keyRing, ws, uuid.New())(context.Background(), bot.Id.String(), llmproxy.ProviderOpenAICompatible); err == nil {
		t.Fatal("resolver for another bot identity returned the endpoint")
	}

	// The computer needs a model price before it starts; local models use zero rates.
	setEnvironmentModelPrice(t, h, base, owner.AccessToken, "openai-compatible", "qwen2.5-coder:7b")
	call("qwen2.5-coder:7b", http.StatusOK)
	call("llama-70b", http.StatusServiceUnavailable)
	// A key added later applies to the next request without a restart.
	if r := h.request(http.MethodPatch, base+"/llm-endpoints/"+ep.Id.String(), map[string]any{"apiKey": llmEndpointTestKey}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("set key=%d %s", r.status, r.body)
	}
	call("qwen2.5-coder:7b", http.StatusOK)
	if len(auths) != 2 || auths[0] != "" || auths[1] != "Bearer "+llmEndpointTestKey {
		t.Fatalf("upstream authorization = %q", auths)
	}

	// A monetary budget keeps working: zero-priced usage never exhausts it.
	if r := h.request(http.MethodPut, base+"/budgets", map[string]any{"botId": bot.Id, "period": "day", "limitMicros": 1}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("budget=%d %s", r.status, r.body)
	}
	call("qwen2.5-coder:7b", http.StatusOK)
	call("qwen2.5-coder:7b", http.StatusOK)
	var priced, input, output int64
	var provider string
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE cost_micros = 0), max(input_tokens), max(output_tokens), max(provider)
		FROM usage_records WHERE workspace_id=$1 AND bot_id=$2 AND usage_known`, ws, bot.Id).Scan(&priced, &input, &output, &provider); err != nil {
		t.Fatal(err)
	}
	if priced != 4 || input != 20 || output != 5 || provider != "openai-compatible" {
		t.Fatalf("usage priced=%d input=%d output=%d provider=%q", priced, input, output, provider)
	}
}

// A local server that crashes mid-stream (for example out of GPU memory)
// reports no usage. With zero rates the cost is still known to be zero, so
// the aborted request must not block the workspace budget for later turns.
func TestAbortedZeroPricedStreamDoesNotBlockBudgets(t *testing.T) {
	t.Parallel()
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Local", "local")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	abort := true
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if abort {
			// The stream ends without usage and without [DONE].
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n")
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":5}}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)

	epRes := h.request(http.MethodPost, base+"/llm-endpoints", map[string]any{"name": "LM Studio", "baseUrl": upstream.URL + "/v1"}, owner.AccessToken, nil, true)
	var ep apigen.LLMEndpoint
	epRes.decode(t, &ep)
	botRes := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Local", "avatarSeed": "local", "llmMode": "cli", "llmProvider": "openai-compatible",
		"llmModel": "qwen2.5-coder:7b", "llmEndpointId": ep.Id.String(),
	}, owner.AccessToken, nil, true)
	var bot apigen.Bot
	botRes.decode(t, &bot)
	setEnvironmentModelPrice(t, h, base, owner.AccessToken, "openai-compatible", "qwen2.5-coder:7b")
	// A workspace-wide budget applies to every bot, as in a real workspace.
	if r := h.request(http.MethodPut, base+"/budgets", map[string]any{"period": "month", "limitMicros": 100000000}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("budget=%d %s", r.status, r.body)
	}
	proxy, err := llmproxy.NewScopedHandler(ws.String(), bot.Id.String(), secrets.CLIProviderResolver(h.queries, h.keyRing, ws, bot.Id), &llmproxy.Options{
		Admit:          budgets.ProxyAdmission(h.pool, ws, bot.Id, h.clock.Now),
		EndpointClient: llmendpoints.NewHTTPClient(nil, nil, 0, 5*time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func(want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/llm/openai-compatible/chat/completions",
			strings.NewReader(`{"model":"qwen2.5-coder:7b","stream":true,"stream_options":{"include_usage":true},"messages":[]}`))
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("status=%d want=%d body=%s", rec.Code, want, rec.Body.String())
		}
	}
	unresolved := func() int {
		t.Helper()
		var n int
		if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM usage_records WHERE workspace_id=$1 AND cost_micros IS NULL AND internal_charge_micros IS NULL`, ws).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	call(http.StatusOK)
	if n := unresolved(); n != 0 {
		t.Fatalf("aborted zero-priced stream left %d unpriced usage records", n)
	}
	abort = false
	call(http.StatusOK)

	// With a real price, unknown usage surfaces as unresolved without blocking the bot.
	if r := h.request(http.MethodPut, base+"/model-prices", map[string]any{
		"provider": "openai-compatible", "model": "qwen2.5-coder:7b",
		"inputMicrosPerMillion": 1000000, "outputMicrosPerMillion": 1000000, "cacheMicrosPerMillion": 0,
	}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("price=%d %s", r.status, r.body)
	}
	abort = true
	call(http.StatusOK)
	if n := unresolved(); n != 1 {
		t.Fatalf("priced unknown usage records=%d, want 1", n)
	}
	var gotBot apigen.Bot
	h.request(http.MethodGet, base+"/bots/"+bot.Id.String(), nil, owner.AccessToken, nil, false).decode(t, &gotBot)
	if gotBot.UnresolvedUsageCount == nil || *gotBot.UnresolvedUsageCount != 1 {
		t.Fatalf("unresolvedUsageCount=%v want=1", gotBot.UnresolvedUsageCount)
	}
	abort = false
	call(http.StatusOK)
}
