// SPDX-License-Identifier: AGPL-3.0-only

package docker

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/computermcp"
)

func TestACPContainerIsolatesNativeCredentials(t *testing.T) {
	const workspace = "0b25c24d-d74c-4f92-ae39-af64697d6b61"
	const bot = "029e8140-ccde-47d0-922e-e5502c12e663"
	work, workNetwork, _, err := BuildContainerSpec(compute.BotConfig{
		WorkspaceID: workspace, BotID: bot, ProxyURL: "http://egress:8081",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	acp := agyACPSpec(workspace, bot)
	if err := ValidateContainerSpec(acp); err != nil {
		t.Fatal(err)
	}
	if !acp.HostConfig.ReadonlyRootfs || acp.User != "bot" || len(acp.HostConfig.PortBindings) != 0 ||
		acp.HostConfig.NetworkMode == workNetwork || len(acp.NetworkingConfig.EndpointsConfig) != 1 {
		t.Fatal("ACP environment must be isolated from the desktop")
	}
	if !slices.Contains(acp.HostConfig.Binds, agyACPName(bot)+":/home/bot") {
		t.Fatal("ACP must persist its login in a separate volume")
	}
	for _, bind := range acp.HostConfig.Binds {
		if slices.Contains(work.HostConfig.Binds, bind) || strings.Contains(bind, "-private-") {
			t.Fatalf("ACP has access to another trust domain: %s", bind)
		}
	}
	for _, env := range acp.Env {
		if strings.Contains(env, "GEMINI_API_KEY") || strings.Contains(env, "GOOGLE_APPLICATION_CREDENTIALS") ||
			strings.Contains(env, "GOOGLE_GEMINI_BASE_URL") {
			t.Fatalf("ACP environment attempts to configure provider authentication: %s", env)
		}
	}
}

func TestStoppingAgyACPBotStopsItsDedicatedRuntime(t *testing.T) {
	const workspace = "0b25c24d-d74c-4f92-ae39-af64697d6b61"
	const bot = "029e8140-ccde-47d0-922e-e5502c12e663"
	var mu sync.Mutex
	var stopped []string
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1.45/containers/work/stop", "POST /v1.45/containers/acp-id/stop":
			mu.Lock()
			stopped = append(stopped, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case "GET /v1.45/containers/work/json":
			_, _ = fmt.Fprintf(w, `{"Config":{"Labels":{"botbox.workspace_id":%q,"botbox.bot_id":%q,%q:%q}}}`,
				workspace, bot, proxyIngressLabel, proxyIngressVersion)
		case "GET /v1.45/containers/" + agyACPName(bot) + "/json":
			_, _ = fmt.Fprintf(w, `{"Id":"acp-id","State":{"Running":true},"Config":{"Labels":{%q:"true","botbox.workspace_id":%q,"botbox.bot_id":%q}},"NetworkSettings":{"Networks":{%q:{}}}}`,
				agyACPLabel, workspace, bot, proxyNetworkName(agyACPProxyNamespace(bot)))
		default:
			t.Errorf("unexpected Docker request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer daemon.Close()
	d, err := NewDriver(Options{BaseURL: daemon.URL, Proxy: &ProxyOptions{
		Image: "egress:dev", DatabaseURL: "postgres://fixture/botbox", KeySpec: "fixture-key",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.StopEnvironment(t.Context(), "work"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(stopped, []string{"/v1.45/containers/work/stop", "/v1.45/containers/acp-id/stop"}) {
		t.Fatalf("stop calls = %v", stopped)
	}
}

// A worker that does not know a tool refuses the model call and ends the turn,
// so an API must never run with an older tool list in the worker.
func TestACPNeedsAProxyWithTheSameToolList(t *testing.T) {
	const bot = "029e8140-ccde-47d0-922e-e5502c12e663"
	for _, tc := range []struct {
		name, imageTools string
		native, accepted bool
	}{
		{"current tools", computermcp.ToolsVersion, true, true},
		{"older tools", "v1", true, false},
		{"no tools label", "", true, false},
		{"desktop bot with older tools", "v1", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"Id":"sha256:image","Config":{"Labels":{%q:%q,"botbox.agy_acp_tools":%q}}}`, proxyIngressLabel, proxyIngressVersion, tc.imageTools)
			}))
			defer daemon.Close()
			d, err := NewDriver(Options{BaseURL: daemon.URL, Proxy: &ProxyOptions{Image: "egress:dev", DatabaseURL: "postgres://fixture/botbox", KeySpec: "fixture-key"}})
			if err != nil {
				t.Fatal(err)
			}
			id, err := d.proxyIngressImage(t.Context(), tc.native)
			if (err == nil) != tc.accepted || (err == nil && id != "sha256:image") {
				t.Fatalf("image = %q %v, want accepted %v", id, err, tc.accepted)
			}
			if err != nil && !strings.Contains(err.Error(), "requires an ACP rebuild") {
				t.Fatalf("error does not say what to do: %v", err)
			}
		})
	}

	// A running worker from before the update must not be reused.
	d := &Driver{proxy: &ProxyOptions{DatabaseURL: "postgres://fixture/botbox", KeySpec: "fixture-key"}}
	current := append(d.workerServiceEnv("workspace", bot), "EGRESS_PROXY_AGY_ACP=true", "EGRESS_PROXY_AGY_ACP_TOOLS="+computermcp.ToolsVersion)
	old := append(d.workerServiceEnv("workspace", bot), "EGRESS_PROXY_AGY_ACP=true", "EGRESS_PROXY_AGY_ACP_TOOLS=v1")
	if !workerSettingsMatch(current, current) || workerSettingsMatch(old, current) {
		t.Fatal("a worker with an older tool list counts as current")
	}
}
