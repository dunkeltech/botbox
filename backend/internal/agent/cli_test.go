// SPDX-License-Identifier: AGPL-3.0-only

package agent_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/agent"
	"github.com/dunkeltech/botbox/backend/internal/chatattachments"
	agentv1 "github.com/dunkeltech/botbox/backend/internal/gen/proto/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type fakeCLIStream struct {
	ctx    context.Context
	frames []*agentv1.RunCLIResponse
	onSend func(*agentv1.RunCLIResponse)
}

func (s *fakeCLIStream) Context() context.Context     { return s.ctx }
func (s *fakeCLIStream) SetHeader(metadata.MD) error  { return nil }
func (s *fakeCLIStream) SendHeader(metadata.MD) error { return nil }
func (s *fakeCLIStream) SetTrailer(metadata.MD)       {}
func (s *fakeCLIStream) SendMsg(any) error            { return nil }
func (s *fakeCLIStream) RecvMsg(any) error            { return nil }
func (s *fakeCLIStream) Send(frame *agentv1.RunCLIResponse) error {
	s.frames = append(s.frames, frame)
	if s.onSend != nil {
		s.onSend(frame)
	}
	return nil
}

func TestRunCLIFixtureAndValidation(t *testing.T) {
	home := t.TempDir()
	binary := filepath.Join(home, "fake-cli")
	script := "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"type\":\"turn.started\"}'\nprintf '%s\\n' 'permission denied' >&2\nprintenv BOTBOX_AGENT_TOKEN || true\nexit 7\n"
	//nolint:gosec // only the test owner can execute this synthetic fixture
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOTBOX_AGENT_TOKEN", "agent-credential-must-not-leak")
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"codex": binary}})
	stream := &fakeCLIStream{ctx: context.Background()}
	if err := server.RunCLI(&agentv1.RunCLIRequest{Cli: "codex", Prompt: "fixture"}, stream); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	exited := false
	for _, frame := range stream.frames {
		if frame.Stderr {
			stderr.Write(frame.Data)
		} else {
			stdout.Write(frame.Data)
		}
		if frame.Exited {
			exited = frame.ExitCode == 7
		}
	}
	if !exited || !strings.Contains(stdout.String(), "turn.started") || !strings.Contains(stderr.String(), "permission denied") || strings.Contains(stdout.String(), "agent-credential") {
		t.Fatalf("unexpected output stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	for _, req := range []*agentv1.RunCLIRequest{nil, {Cli: "sh", Prompt: "fixture"}, {Cli: "codex"}, {Cli: "codex", Prompt: strings.Repeat("x", 65537)}} {
		if err := server.RunCLI(req, &fakeCLIStream{ctx: context.Background()}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("validation=%v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := server.RunCLI(&agentv1.RunCLIRequest{Cli: "codex", Prompt: "fixture"}, &fakeCLIStream{ctx: ctx}); err == nil {
		t.Fatal("canceled process started")
	}
}

func TestRunCLICancellationKillsToolProcessGroup(t *testing.T) {
	home := t.TempDir()
	fifo := filepath.Join(home, "hold")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(home, "fake-blocking-cli")
	//nolint:gosec // executable fixture owned only by the current test user
	if err := os.WriteFile(binary, []byte("#!/bin/sh\ncat \"$HOME/hold\" &\nprintf ready\nwait\n"), 0700); err != nil {
		t.Fatal(err)
	}
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"codex": binary}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := &fakeCLIStream{ctx: ctx, onSend: func(frame *agentv1.RunCLIResponse) {
		if strings.Contains(string(frame.Data), "ready") {
			cancel()
		}
	}}
	if err := server.RunCLI(&agentv1.RunCLIRequest{Cli: "codex", Prompt: "fixture"}, stream); status.Code(err) != codes.Canceled {
		t.Fatalf("cancel=%v", err)
	}
}

func TestAgyPrintTimeoutFollowsTurnDeadline(t *testing.T) {
	home := t.TempDir()
	binary := filepath.Join(home, "fake-agy")
	//nolint:gosec // executable fixture owned by this test
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"agy": binary}})
	t.Setenv("HTTP_PROXY", "")
	for _, tc := range []struct {
		name                   string
		deadline               time.Duration
		minSeconds, maxSeconds int
	}{
		{"without deadline", 0, 600, 600},
		{"longer turn", 30 * time.Minute, 601, 1800},
		{"above sandbox cap", 3 * time.Hour, 7200, 7200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.deadline > 0 {
				withDeadline, cancelDeadline := context.WithTimeout(ctx, tc.deadline)
				defer cancelDeadline()
				ctx = withDeadline
			}
			stream := &fakeCLIStream{ctx: ctx}
			if err := server.RunCLI(&agentv1.RunCLIRequest{Cli: "agy", Prompt: "fixture"}, stream); err != nil {
				t.Fatal(err)
			}
			var output strings.Builder
			for _, frame := range stream.frames {
				if !frame.Stderr {
					output.Write(frame.Data)
				}
			}
			_, timeoutArg, found := strings.Cut(output.String(), "--print-timeout\n")
			timeoutArg, _, _ = strings.Cut(timeoutArg, "\n")
			seconds, err := strconv.Atoi(strings.TrimSuffix(timeoutArg, "s"))
			if !found || err != nil || seconds < tc.minSeconds || seconds > tc.maxSeconds {
				t.Fatalf("agy arguments = %q, want print timeout in [%d, %d] seconds", output.String(), tc.minSeconds, tc.maxSeconds)
			}
		})
	}
}

// agyRun records what one fake agy process received.
type agyRun struct {
	stdin string
	args  []string
	env   map[string]string
}

func runFakeAgy(t *testing.T, cli string, req *agentv1.RunCLIRequest) agyRun {
	t.Helper()
	home := t.TempDir()
	binary := filepath.Join(home, "fake-"+cli)
	script := "#!/bin/sh\ncat > \"$HOME/stdin\"\nprintf '%s\\n' \"$@\" > \"$HOME/args\"\nenv > \"$HOME/env\"\n"
	//nolint:gosec // executable fixture owned by this test
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{cli: binary}})
	stream := &fakeCLIStream{ctx: t.Context()}
	if err := server.RunCLI(req, stream); err != nil {
		t.Fatal(err)
	}
	if last := stream.frames[len(stream.frames)-1]; !last.Exited || last.ExitCode != 0 {
		t.Fatalf("fake %s failed: %+v", cli, last)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(home, name)) // #nosec G304 -- file written by the fixture inside t.TempDir
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	run := agyRun{stdin: read("stdin"), args: strings.Split(strings.TrimSuffix(read("args"), "\n"), "\n"), env: map[string]string{}}
	for _, line := range strings.Split(read("env"), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			run.env[key] = value
		}
	}
	return run
}

func TestAgyUsesGeminiPlaceholderAndEventInput(t *testing.T) {
	proxy := httptest.NewServer(http.NotFoundHandler())
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL+"/")
	for _, key := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "AGY_ADC_AUTH", "GOOGLE_GEMINI_BASE_URL"} {
		t.Setenv(key, "host-value-must-not-enter-sandbox")
	}

	run := runFakeAgy(t, "agy", &agentv1.RunCLIRequest{Cli: "agy", Prompt: "fixture prompt", SessionId: "fixture-conversation", Model: "gemini-3.8-flash"})

	var input map[string]any
	if err := json.Unmarshal([]byte(run.stdin), &input); err != nil {
		t.Fatalf("stdin = %q: %v", run.stdin, err)
	}
	message, _ := input["message"].(map[string]any)
	if input["event"] != "user" || input["type"] != nil || message["role"] != "user" || message["content"] != "fixture prompt" {
		t.Fatalf("agy 1.5.9 rejects input without an event field, got %q", run.stdin)
	}
	joined := strings.Join(run.args, " ")
	for _, want := range []string{
		`--settings {"modelProvider":"gemini"}`,
		"--dangerously-skip-permissions",
		"--conversation fixture-conversation",
		"--model gemini-3.8-flash",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("agy arguments %q miss %q", joined, want)
		}
	}
	if run.env["GEMINI_API_KEY"] != "botbox-placeholder" {
		t.Fatalf("GEMINI_API_KEY = %q, want the placeholder", run.env["GEMINI_API_KEY"])
	}
	if run.env["GOOGLE_GEMINI_BASE_URL"] != proxy.URL+"/llm/google" {
		t.Fatalf("GOOGLE_GEMINI_BASE_URL = %q, want the metered route", run.env["GOOGLE_GEMINI_BASE_URL"])
	}
	for key, value := range run.env {
		if strings.Contains(value, "must-not-enter-sandbox") {
			t.Fatalf("host value of %s reached agy", key)
		}
	}
	for _, key := range []string{"GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "AGY_ADC_AUTH"} {
		if _, ok := run.env[key]; ok {
			t.Fatalf("%s must not select another agy credential", key)
		}
	}
}

func TestAgyWithoutProxyGetsNoGeminiEndpoint(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "http://host-endpoint.invalid")
	run := runFakeAgy(t, "agy", &agentv1.RunCLIRequest{Cli: "agy", Prompt: "fixture"})
	if _, ok := run.env["GOOGLE_GEMINI_BASE_URL"]; ok {
		t.Fatal("agy got a Gemini endpoint without the metered proxy")
	}
	if run.env["GEMINI_API_KEY"] != "botbox-placeholder" {
		t.Fatal("agy without proxy must still hold only the placeholder")
	}
	if strings.Contains(strings.Join(run.args, " "), "--conversation") {
		t.Fatal("new conversation must not resume")
	}
}

func TestOtherCLIsGetNoGeminiSettings(t *testing.T) {
	proxy := httptest.NewServer(http.NotFoundHandler())
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	run := runFakeAgy(t, "codex", &agentv1.RunCLIRequest{Cli: "codex", Prompt: "fixture"})
	for _, key := range []string{"GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL"} {
		if _, ok := run.env[key]; ok {
			t.Fatalf("codex got %s", key)
		}
	}
	if strings.Contains(strings.Join(run.args, " "), "modelProvider") {
		t.Fatal("codex got agy settings")
	}
	if strings.Contains(strings.Join(run.args, " "), "WebFetch") {
		t.Fatal("codex got claude disallowedTools")
	}
}

func TestClaudeRequestsPartialMessages(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	for _, sessionID := range []string{"", "fixture-session"} {
		t.Run("session="+sessionID, func(t *testing.T) {
			run := runFakeAgy(t, "claude", &agentv1.RunCLIRequest{Cli: "claude", Prompt: "fixture", SessionId: sessionID})
			if !slices.Contains(run.args, "--include-partial-messages") {
				t.Fatalf("Claude arguments %q do not enable partial messages", run.args)
			}
		})
	}
}

func TestClaudeDisallowsWebFetchAndWebSearch(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	run := runFakeAgy(t, "claude", &agentv1.RunCLIRequest{Cli: "claude", Prompt: "fetch site"})
	joined := strings.Join(run.args, " ")
	if !strings.Contains(joined, "--disallowedTools WebFetch,WebSearch") {
		t.Fatalf("claude arguments %q missing --disallowedTools WebFetch,WebSearch", joined)
	}
}

func TestClaudeSubscriptionUsesOnlyPlaceholderAndNoAPIKey(t *testing.T) {
	home := t.TempDir()
	binary := filepath.Join(home, "fake-claude")
	script := `#!/bin/sh
cat >/dev/null
if [ "$CLAUDE_CODE_OAUTH_TOKEN" != botbox-placeholder ]; then exit 2; fi
if [ -n "${ANTHROPIC_API_KEY:-}" ] || [ -n "${ANTHROPIC_AUTH_TOKEN:-}" ] || [ -n "${BOTBOX_AGENT_TOKEN:-}" ]; then exit 3; fi
printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"subscription fixture"}]}}'
`
	//nolint:gosec // executable fixture owned by this test
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "host-token-must-not-enter-sandbox")
	t.Setenv("ANTHROPIC_API_KEY", "host-key-must-not-enter-sandbox")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "host-auth-must-not-enter-sandbox")
	t.Setenv("BOTBOX_AGENT_TOKEN", "agent-token-must-not-enter-cli")
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"claude": binary}})
	stream := &fakeCLIStream{ctx: context.Background()}
	if err := server.RunCLI(&agentv1.RunCLIRequest{Cli: "claude", Prompt: "fixture", Model: "sonnet", ClaudeSubscription: true}, stream); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for _, frame := range stream.frames {
		output.Write(frame.Data)
		if frame.Exited && frame.ExitCode != 0 {
			t.Fatalf("subscription environment check failed: %d", frame.ExitCode)
		}
	}
	if !strings.Contains(output.String(), "subscription fixture") || strings.Contains(output.String(), "must-not") {
		t.Fatal("unsafe or missing subscription output")
	}
	if err := server.RunCLI(&agentv1.RunCLIRequest{Cli: "codex", Prompt: "fixture", ClaudeSubscription: true}, &fakeCLIStream{ctx: context.Background()}); status.Code(err) != codes.InvalidArgument {
		t.Fatal("subscription auth accepted for another CLI")
	}
}

func TestRunCLIDiscoversMCPSlugsAndBypassesProxyHost(t *testing.T) {
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/mcp" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"mcp__gitlab__get_job","description":"Fetch GitLab job","inputSchema":{"type":"object"}}]}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer proxySrv.Close()

	home := t.TempDir()
	binary := filepath.Join(home, "fake-claude")
	script := `#!/bin/sh
cat >/dev/null
printf '%s|%s\n' "$NO_PROXY" "$no_proxy"
`
	//nolint:gosec // executable fixture owned only by this test
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("NO_PROXY", "localhost,127.0.0.1,::1")

	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"claude": binary}})
	stream := &fakeCLIStream{ctx: context.Background()}
	if err := server.RunCLI(&agentv1.RunCLIRequest{Cli: "claude", Prompt: "list tools"}, stream); err != nil {
		t.Fatal(err)
	}

	var stdout strings.Builder
	for _, frame := range stream.frames {
		if !frame.Stderr {
			stdout.Write(frame.Data)
		}
	}
	if !strings.Contains(stdout.String(), "127.0.0.1") {
		t.Fatalf("expected NO_PROXY to preserve loopback hosts, got %q", stdout.String())
	}
	cfgRaw, err := os.ReadFile(filepath.Join(home, ".botbox", "desktop-mcp.json")) // #nosec G304 -- config written inside t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfgRaw), `"mcp-gitlab"`) || !strings.Contains(string(cfgRaw), "http://egress:8081/mcp/gitlab") {
		t.Fatalf("expected desktop-mcp.json to register mcp-gitlab, got %s", cfgRaw)
	}
}

func TestPiUsesManagedOpenRouterConfiguration(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"mcp__test-tools__echo"}]}}`))
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("OPENROUTER_API_KEY", "host-secret")
	t.Setenv("PI_CODING_AGENT_DIR", "host-configuration")

	home := t.TempDir()
	binary := filepath.Join(home, "fake-pi")
	script := `#!/bin/sh
set -eu
[ -z "${OPENROUTER_API_KEY:-}" ]
[ -z "${OPENAI_API_KEY:-}" ]
[ -z "${ANTHROPIC_API_KEY:-}" ]
[ "$PI_CODING_AGENT_DIR" != "host-configuration" ]
grep -F "$HTTP_PROXY/llm/openrouter/v1" "$PI_CODING_AGENT_DIR/models.json" >/dev/null
grep -F '"botbox-desktop"' "$PI_CODING_AGENT_DIR/mcp.json" >/dev/null
grep -F '"botbox-team"' "$PI_CODING_AGENT_DIR/mcp.json" >/dev/null
grep -F '"botbox-memory"' "$PI_CODING_AGENT_DIR/mcp.json" >/dev/null
grep -F '"url":"http://egress:8081/mcp/test-tools"' "$PI_CODING_AGENT_DIR/mcp.json" >/dev/null
case "$*" in
  *'--provider openrouter --api-key botbox-placeholder'*'--session-id fixture-session --model openrouter/openrouter/auto') ;;
  *) exit 2 ;;
esac
[ "$(cat)" = "fixture prompt" ]
printf '%s\n' '{"type":"agent_settled","aborted":false}'
`
	//nolint:gosec // the process is an executable fixture under the test home
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"pi": binary}})
	req := &agentv1.RunCLIRequest{Cli: "pi", Prompt: "fixture prompt", Model: "openrouter/auto", SessionId: "fixture-session"}
	stream := &fakeCLIStream{ctx: context.Background()}
	if err := server.RunCLI(req, stream); err != nil {
		t.Fatal(err)
	}
	if len(stream.frames) < 2 || !stream.frames[len(stream.frames)-1].Exited || stream.frames[len(stream.frames)-1].ExitCode != 0 {
		t.Fatalf("unexpected Pi subprocess frames: %v", stream.frames)
	}
	for _, invalid := range []*agentv1.RunCLIRequest{
		{Cli: "pi", Prompt: "prompt"},
		{Cli: "pi", Prompt: "prompt", Model: "--provider"},
		{Cli: "pi", Prompt: "prompt", Model: "openrouter/auto", SessionId: "../different-session"},
		{Cli: "pi", Prompt: "prompt", Model: "openrouter/auto", ClaudeSubscription: true},
	} {
		if err := server.RunCLI(invalid, &fakeCLIStream{ctx: context.Background()}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid request accepted: %v", err)
		}
	}
	t.Setenv("HTTP_PROXY", "")
	if err := server.RunCLI(req, &fakeCLIStream{ctx: context.Background()}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("Pi started without a proxy: %v", err)
	}
}

func TestPiUsesManagedOpenAICompatibleEndpointConfiguration(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`))
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("OPENAI_BASE_URL", "http://192.168.1.20:1234/v1")
	t.Setenv("OPENAI_API_KEY", "host-secret")

	home := t.TempDir()
	captured := filepath.Join(home, "captured-models.json")
	binary := filepath.Join(home, "fake-pi")
	script := `#!/bin/sh
set -eu
[ -z "${OPENAI_API_KEY:-}" ]
[ -z "${OPENAI_BASE_URL:-}" ]
cp "$PI_CODING_AGENT_DIR/models.json" "` + captured + `"
printf '%s\n' "$*" > "` + captured + `.args"
printf '%s\n' '{"type":"agent_settled","aborted":false}'
`
	//nolint:gosec // the process is an executable fixture under the test home
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"pi": binary}})
	for _, tc := range []struct {
		name          string
		req           *agentv1.RunCLIRequest
		contextWindow int
		maxTokens     int
		input         string
	}{
		{"defaults", &agentv1.RunCLIRequest{Model: "qwen2.5-coder:7b"}, 32768, 8192, `["text"]`},
		{"vision model", &agentv1.RunCLIRequest{Model: "thinkingmachines/inkling-2-mini", ContextWindow: 262144, ImageInput: true}, 262144, 16384, `["text","image"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Cli, tc.req.Prompt, tc.req.PiProvider = "pi", "fixture prompt", "openai-compatible"
			stream := &fakeCLIStream{ctx: context.Background()}
			if err := server.RunCLI(tc.req, stream); err != nil {
				t.Fatal(err)
			}
			if last := stream.frames[len(stream.frames)-1]; !last.Exited || last.ExitCode != 0 {
				t.Fatalf("unexpected Pi subprocess frames: %v", stream.frames)
			}
			raw, err := os.ReadFile(captured) //nolint:gosec // test fixture path
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct {
				Providers map[string]struct {
					BaseURL string         `json:"baseUrl"`
					API     string         `json:"api"`
					APIKey  string         `json:"apiKey"`
					Compat  map[string]any `json:"compat"`
					Models  []struct {
						ID            string          `json:"id"`
						ContextWindow int             `json:"contextWindow"`
						MaxTokens     int             `json:"maxTokens"`
						Input         json.RawMessage `json:"input"`
					} `json:"models"`
				} `json:"providers"`
			}
			if err := json.Unmarshal(raw, &cfg); err != nil {
				t.Fatal(err)
			}
			provider, ok := cfg.Providers["openai-compatible"]
			if len(cfg.Providers) != 1 || !ok {
				t.Fatalf("providers = %s", raw)
			}
			// The sandbox only knows the proxy route and a placeholder key.
			if provider.BaseURL != proxy.URL+"/llm/openai-compatible" || provider.API != "openai-completions" || provider.APIKey != "botbox-placeholder" {
				t.Fatalf("provider = %+v", provider)
			}
			if strings.Contains(string(raw), "192.168.1.20") || strings.Contains(string(raw), "host-secret") {
				t.Fatal("host endpoint or key reached the Pi configuration")
			}
			if provider.Compat["supportsDeveloperRole"] != false || provider.Compat["maxTokensField"] != "max_tokens" || provider.Compat["supportsUsageInStreaming"] != true {
				t.Fatalf("compat = %v", provider.Compat)
			}
			if len(provider.Models) != 1 || provider.Models[0].ID != tc.req.Model || provider.Models[0].ContextWindow != tc.contextWindow ||
				provider.Models[0].MaxTokens != tc.maxTokens || string(provider.Models[0].Input) != tc.input {
				t.Fatalf("models = %+v", provider.Models)
			}
			args, err := os.ReadFile(captured + ".args") //nolint:gosec // test fixture path
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(args), "--provider openai-compatible --api-key botbox-placeholder") ||
				!strings.HasSuffix(strings.TrimSpace(string(args)), "--model openai-compatible/"+tc.req.Model) {
				t.Fatalf("args = %s", args)
			}
		})
	}
	for _, invalid := range []*agentv1.RunCLIRequest{
		{Cli: "pi", Prompt: "p", PiProvider: "openai-compatible"},
		{Cli: "pi", Prompt: "p", PiProvider: "openai-compatible", Model: "bad model"},
		{Cli: "pi", Prompt: "p", PiProvider: "openai-compatible", Model: "m\n--provider"},
		{Cli: "pi", Prompt: "p", PiProvider: "openai-compatible", Model: "m", ContextWindow: 1024},
		{Cli: "pi", Prompt: "p", PiProvider: "openai-compatible", Model: "m", ContextWindow: 3000000},
		{Cli: "pi", Prompt: "p", PiProvider: "lmstudio", Model: "m"},
		{Cli: "pi", Prompt: "p", Model: "openrouter/auto", ContextWindow: 32768},
		{Cli: "pi", Prompt: "p", Model: "openrouter/auto", ImageInput: true},
		{Cli: "codex", Prompt: "p", PiProvider: "openai-compatible", Model: "m"},
		{Cli: "claude", Prompt: "p", PiProvider: "openrouter", Model: "m"},
	} {
		if err := server.RunCLI(invalid, &fakeCLIStream{ctx: context.Background()}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid request %v accepted: %v", invalid, err)
		}
	}
}

func TestAgyGoogleCloudUsesADCEndpointsAndRejectsInvalidInputs(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`))
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("GEMINI_API_KEY", "host-gemini-secret")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "http://host-endpoint.invalid")

	run := runFakeAgy(t, "agy", &agentv1.RunCLIRequest{
		Cli:                "agy",
		Prompt:             "fixture",
		Model:              "gemini-3.1-pro",
		AgyGoogleCloud:     true,
		GoogleCloudProject: "my-gcp-project",
	})
	if run.env["AGY_ADC_AUTH"] != "true" {
		t.Fatalf("AGY_ADC_AUTH = %q, want true", run.env["AGY_ADC_AUTH"])
	}
	if run.env["GOOGLE_CLOUD_PROJECT"] != "my-gcp-project" {
		t.Fatalf("GOOGLE_CLOUD_PROJECT = %q, want my-gcp-project", run.env["GOOGLE_CLOUD_PROJECT"])
	}
	wantProxyHost := strings.TrimPrefix(proxy.URL, "http://")
	if run.env["GCE_METADATA_HOST"] != wantProxyHost {
		t.Fatalf("GCE_METADATA_HOST = %q, want %q", run.env["GCE_METADATA_HOST"], wantProxyHost)
	}
	if run.env["HTTPS_PROXY"] != proxy.URL {
		t.Fatalf("HTTPS_PROXY = %q, want %q", run.env["HTTPS_PROXY"], proxy.URL)
	}
	if _, ok := run.env["GEMINI_API_KEY"]; ok {
		t.Fatal("google-cloud mode must not inject GEMINI_API_KEY")
	}
	if _, ok := run.env["GOOGLE_GEMINI_BASE_URL"]; ok {
		t.Fatal("google-cloud mode must not inject GOOGLE_GEMINI_BASE_URL")
	}
	if slices.Contains(run.args, "--settings") {
		t.Fatalf("google-cloud mode must not pass --settings: %v", run.args)
	}
	if !slices.Contains(run.args, "--model") || !slices.Contains(run.args, "gemini-3.1-pro") {
		t.Fatalf("expected --model gemini-3.1-pro in args: %v", run.args)
	}

	home := t.TempDir()
	binary := filepath.Join(home, "fake-agy")
	//nolint:gosec // executable fixture owned by this test
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"agy": binary}})
	for _, invalid := range []*agentv1.RunCLIRequest{
		{Cli: "agy", Prompt: "fixture", AgyGoogleCloud: true, GoogleCloudProject: ""},
		{Cli: "agy", Prompt: "fixture", AgyGoogleCloud: true, GoogleCloudProject: "INVALID_ID"},
		{Cli: "claude", Prompt: "fixture", AgyGoogleCloud: true, GoogleCloudProject: "my-gcp-project"},
		{Cli: "agy", Prompt: "fixture", AgyGoogleCloud: false, GoogleCloudProject: "my-gcp-project"},
	} {
		if err := server.RunCLI(invalid, &fakeCLIStream{ctx: context.Background()}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid google-cloud request accepted (%+v): %v", invalid, err)
		}
	}

	t.Setenv("HTTP_PROXY", "")
	if err := server.RunCLI(&agentv1.RunCLIRequest{
		Cli:                "agy",
		Prompt:             "fixture",
		AgyGoogleCloud:     true,
		GoogleCloudProject: "my-gcp-project",
	}, &fakeCLIStream{ctx: context.Background()}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("agy google-cloud started without HTTP_PROXY: %v", err)
	}
}

func TestClaudeHelperModelsArePinnedOnlyWhenRequested(t *testing.T) {
	home := t.TempDir()
	binary := filepath.Join(home, "fake-claude")
	script := `#!/bin/sh
cat >/dev/null
printf '{"type":"assistant","message":{"content":[{"type":"text","text":"haiku=%s sonnet=%s opus=%s fast=%s sub=%s"}]}}\n' \
  "${ANTHROPIC_DEFAULT_HAIKU_MODEL:-unset}" "${ANTHROPIC_DEFAULT_SONNET_MODEL:-unset}" "${ANTHROPIC_DEFAULT_OPUS_MODEL:-unset}" \
  "${ANTHROPIC_SMALL_FAST_MODEL:-unset}" "${CLAUDE_CODE_SUBAGENT_MODEL:-unset}"
`
	//nolint:gosec // executable fixture owned by this test
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	// A host value must not leak into an unpinned run either.
	t.Setenv("ANTHROPIC_DEFAULT_HAIKU_MODEL", "host-model-must-not-enter-sandbox")
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"claude": binary}})
	output := func(req *agentv1.RunCLIRequest) string {
		t.Helper()
		stream := &fakeCLIStream{ctx: context.Background()}
		if err := server.RunCLI(req, stream); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		for _, frame := range stream.frames {
			out.Write(frame.Data)
		}
		return out.String()
	}
	model := "anthropic/claude-opus-5-5"
	pinned := output(&agentv1.RunCLIRequest{Cli: "claude", Prompt: "fixture", Model: model, PinHelperModels: true})
	want := "haiku=" + model + " sonnet=" + model + " opus=" + model + " fast=" + model + " sub=" + model
	if !strings.Contains(pinned, want) {
		t.Fatalf("pinned run output %q, want %q", pinned, want)
	}
	for name, req := range map[string]*agentv1.RunCLIRequest{
		"not requested": {Cli: "claude", Prompt: "fixture", Model: model},
		"no model":      {Cli: "claude", Prompt: "fixture", PinHelperModels: true},
	} {
		if out := output(req); !strings.Contains(out, "haiku=unset sonnet=unset opus=unset fast=unset sub=unset") {
			t.Fatalf("%s: output %q", name, out)
		}
	}
}

func TestRunCLIImageAttachments(t *testing.T) {
	home := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(2, 2, color.RGBA{R: 10, G: 180, B: 90, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := pngBuf.Bytes()

	// Write a tiny script capturing argv and stdin for inspection.
	inspectBin := filepath.Join(home, "inspect-cli")
	script := `#!/bin/sh
printf 'ARGS='
for a in "$@"; do
  printf '%s|' "$a"
done
printf '\nSTDIN='
cat
printf '\n'
`
	//nolint:gosec // executable test fixture owned by test user
	if err := os.WriteFile(inspectBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	// Provide a stub LLM proxy for Pi config generation.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)

	server := agent.NewServerWithOptions(agent.ServerOptions{
		HomeDir: home,
		CLIBinaries: map[string]string{
			"claude": inspectBin,
			"codex":  inspectBin,
			"pi":     inspectBin,
			"agy":    inspectBin,
		},
	})
	staged, err := server.StageAttachment(context.Background(), &agentv1.StageAttachmentRequest{
		Filename: "photo.png",
		Content:  pngBytes,
	})
	if err != nil {
		t.Fatalf("StageAttachment: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "outside.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	runCLI := func(req *agentv1.RunCLIRequest) (string, error) {
		stream := &fakeCLIStream{ctx: context.Background()}
		err := server.RunCLI(req, stream)
		var out strings.Builder
		for _, frame := range stream.frames {
			if !frame.Stderr {
				out.Write(frame.Data)
			}
		}
		return out.String(), err
	}

	// Claude embeds base64 content blocks in stream-json stdin.
	claudeOut, err := runCLI(&agentv1.RunCLIRequest{
		Cli:       "claude",
		Prompt:    "describe image",
		SessionId: "sess-1",
		Images:    []*agentv1.CLIImage{{Path: staged.Path, MimeType: "image/png"}},
	})
	if err != nil {
		t.Fatalf("claude RunCLI: %v", err)
	}
	wantB64 := base64.StdEncoding.EncodeToString(pngBytes)
	if !strings.Contains(claudeOut, `"type":"image"`) || !strings.Contains(claudeOut, wantB64) || !strings.Contains(claudeOut, `"describe image"`) {
		t.Fatalf("claude output missing image content block: %s", claudeOut)
	}

	// Codex puts --image=<path> before resume and stdin dash "-".
	codexOut, err := runCLI(&agentv1.RunCLIRequest{
		Cli:       "codex",
		Prompt:    "inspect screenshot",
		SessionId: "codex-sess",
		Images:    []*agentv1.CLIImage{{Path: staged.Path, MimeType: "image/png"}},
	})
	if err != nil {
		t.Fatalf("codex RunCLI: %v", err)
	}
	resolvedHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		resolvedHome = home
	}
	localStaged := filepath.Join(resolvedHome, chatattachments.StagedRelDir, "photo.png")
	wantImgFlag := "--image=" + localStaged
	imgIdx := strings.Index(codexOut, wantImgFlag)
	resumeIdx := strings.Index(codexOut, "|resume|codex-sess|-|")
	if imgIdx == -1 || resumeIdx == -1 || imgIdx > resumeIdx {
		t.Fatalf("codex args order unexpected: %s", codexOut)
	}

	// Pi passes @<path> for vision models and skips @<path> when OpenAI-compatible disables image_input.
	piOut, err := runCLI(&agentv1.RunCLIRequest{
		Cli:    "pi",
		Model:  "anthropic/claude-sonnet-4",
		Prompt: "read chart",
		Images: []*agentv1.CLIImage{{Path: staged.Path, MimeType: "image/png"}},
	})
	if err != nil {
		t.Fatalf("pi RunCLI: %v", err)
	}
	if !strings.Contains(piOut, "|@"+localStaged+"|") {
		t.Fatalf("pi missing @path arg: %s", piOut)
	}
	piNoVisionOut, err := runCLI(&agentv1.RunCLIRequest{
		Cli:           "pi",
		Model:         "openai/local-text-only",
		Prompt:        "read chart",
		PiProvider:    "openai-compatible",
		ContextWindow: 32768,
		ImageInput:    false,
		Images:        []*agentv1.CLIImage{{Path: staged.Path, MimeType: "image/png"}},
	})
	if err != nil {
		t.Fatalf("pi text-only RunCLI: %v", err)
	}
	if strings.Contains(piNoVisionOut, "@"+localStaged) {
		t.Fatalf("pi text-only should omit @path arg: %s", piNoVisionOut)
	}

	// Agy stages cleanly and passes prompt on stdin.
	agyOut, err := runCLI(&agentv1.RunCLIRequest{
		Cli:    "agy",
		Prompt: "see staged image",
		Images: []*agentv1.CLIImage{{Path: staged.Path, MimeType: "image/png"}},
	})
	if err != nil || !strings.Contains(agyOut, "see staged image") {
		t.Fatalf("agy RunCLI failed: err=%v out=%s", err, agyOut)
	}

	// Negative cases: summary run, >4 images, path outside attachments dir, missing image.
	if _, err := runCLI(&agentv1.RunCLIRequest{
		Cli: "claude", Prompt: "summary", Summary: true,
		Images: []*agentv1.CLIImage{{Path: staged.Path}},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("summary with images code = %v, want InvalidArgument", status.Code(err))
	}
	if _, err := runCLI(&agentv1.RunCLIRequest{
		Cli: "claude", Prompt: "five",
		Images: []*agentv1.CLIImage{{Path: staged.Path}, {Path: staged.Path}, {Path: staged.Path}, {Path: staged.Path}, {Path: staged.Path}},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("five images code = %v, want InvalidArgument", status.Code(err))
	}
	if _, err := runCLI(&agentv1.RunCLIRequest{
		Cli: "claude", Prompt: "escape",
		Images: []*agentv1.CLIImage{{Path: "/home/bot/outside.png"}},
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("outside attachment dir code = %v, want PermissionDenied", status.Code(err))
	}
	if _, err := runCLI(&agentv1.RunCLIRequest{
		Cli: "claude", Prompt: "missing",
		Images: []*agentv1.CLIImage{{Path: "/home/bot/.botbox/attachments/missing.png"}},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing attachment code = %v, want InvalidArgument", status.Code(err))
	}
}
