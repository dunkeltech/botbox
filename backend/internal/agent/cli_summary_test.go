// SPDX-License-Identifier: AGPL-3.0-only

package agent_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/agent"
	agentv1 "github.com/dunkeltech/botbox/backend/internal/gen/proto/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type summaryRun struct {
	args   []string
	stdin  string
	frames []*agentv1.RunCLIResponse
}

func runSummaryFixture(t *testing.T, cli string, req *agentv1.RunCLIRequest) summaryRun {
	t.Helper()
	home := t.TempDir()
	binary := filepath.Join(home, "fake-"+cli)
	script := "#!/bin/sh\ncat > \"$HOME/stdin\"\nprintf '%s\\n' \"$@\" > \"$HOME/args\"\n"
	//nolint:gosec // executable fixture owned by this test
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{cli: binary}})
	stream := &fakeCLIStream{ctx: t.Context()}
	if err := server.RunCLI(req, stream); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(home, name)) // #nosec G304 -- file written by the fixture inside t.TempDir
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return summaryRun{args: strings.Split(strings.TrimSuffix(read("args"), "\n"), "\n"), stdin: read("stdin"), frames: stream.frames}
}

// hasPair reports whether flag is directly followed by value.
func hasPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

// TestSummaryRunsTurnToolsOffWhereTheCLIAllows covers ADR-0062: summary runs
// resume and save no session, use no MCP servers, and switch tools off for
// Claude Code and Pi. Codex and agy cannot switch tools off and run with
// their most restricted permissions instead.
func TestSummaryRunsTurnToolsOffWhereTheCLIAllows(t *testing.T) {
	proxy := httptest.NewServer(http.NotFoundHandler())
	defer proxy.Close()
	tests := []struct {
		cli         string
		model       string
		proxy       bool
		wantPairs   [][2]string
		wantFlags   []string
		forbidden   []string
		inlineRules bool
	}{
		{
			cli: "claude", model: "claude-haiku-5-5",
			wantPairs: [][2]string{{"--tools", ""}, {"--system-prompt", "SUMMARY-RULES"}, {"--effort", "low"}},
			wantFlags: []string{"--strict-mcp-config", "--no-session-persistence"},
			forbidden: []string{"--dangerously-skip-permissions", "--mcp-config", "--resume"},
		},
		{
			cli: "pi", model: "anthropic/claude-haiku-5-5", proxy: true,
			wantPairs: [][2]string{{"--system-prompt", "SUMMARY-RULES"}, {"--thinking", "low"}},
			wantFlags: []string{"--no-tools", "--no-mcp", "--no-extensions", "--no-session"},
			forbidden: []string{"builtin:mcp", "--session-dir", "--session-id"},
		},
		{
			cli: "codex", model: "gpt-mini", inlineRules: true,
			wantPairs: [][2]string{{"-s", "read-only"}, {"-c", "mcp_servers={}"}, {"-c", `model_reasoning_effort="low"`}},
			wantFlags: []string{"--ephemeral"},
			forbidden: []string{"--dangerously-bypass-approvals-and-sandbox", "resume"},
		},
		{
			cli: "agy", model: "gemini-flash", inlineRules: true,
			wantPairs: [][2]string{{"--effort", "low"}},
			wantFlags: []string{"--disable-slash-commands"},
			forbidden: []string{"--dangerously-skip-permissions", "--conversation"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.cli, func(t *testing.T) {
			t.Setenv("HTTP_PROXY", "")
			if tt.proxy {
				t.Setenv("HTTP_PROXY", proxy.URL)
			}
			run := runSummaryFixture(t, tt.cli, &agentv1.RunCLIRequest{
				Cli: tt.cli, Prompt: "GROUP-MESSAGES", Model: tt.model,
				Summary: true, SystemPrompt: "SUMMARY-RULES", Effort: "low",
			})
			if len(run.frames) == 0 || !run.frames[0].SummaryMode {
				t.Fatal("summary run did not acknowledge summary mode before the CLI started")
			}
			for _, pair := range tt.wantPairs {
				if !hasPair(run.args, pair[0], pair[1]) {
					t.Errorf("arguments %q miss %s %q", run.args, pair[0], pair[1])
				}
			}
			for _, flag := range tt.wantFlags {
				if !slices.Contains(run.args, flag) {
					t.Errorf("arguments %q miss %s", run.args, flag)
				}
			}
			for _, flag := range tt.forbidden {
				if slices.Contains(run.args, flag) {
					t.Errorf("summary run passes %s: %q", flag, run.args)
				}
			}
			if !strings.Contains(run.stdin, "GROUP-MESSAGES") {
				t.Fatalf("prompt missing from input: %q", run.stdin)
			}
			if got := strings.Contains(run.stdin, "SUMMARY-RULES"); got != tt.inlineRules {
				t.Errorf("rules in the prompt=%t, want %t", got, tt.inlineRules)
			}
		})
	}
}

func TestNormalRunsSendNoSummaryAcknowledgement(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	run := runSummaryFixture(t, "claude", &agentv1.RunCLIRequest{Cli: "claude", Prompt: "hello"})
	for _, frame := range run.frames {
		if frame.SummaryMode {
			t.Fatal("normal run acknowledged summary mode")
		}
	}
	if slices.Contains(run.args, "--tools") || !slices.Contains(run.args, "--dangerously-skip-permissions") {
		t.Fatalf("normal Claude run changed: %q", run.args)
	}
}

// TestTurnsPassTheEffortToEveryCLI covers ADR-0072: a normal turn, new or
// resumed, takes the effort and keeps the tools a summary run loses.
func TestTurnsPassTheEffortToEveryCLI(t *testing.T) {
	proxy := httptest.NewServer(http.NotFoundHandler())
	defer proxy.Close()
	const session = "0199c0de-0000-7000-8000-000000000001"
	for _, tt := range []struct {
		cli, model, flag, value, tools string
	}{
		{"claude", "claude-opus-5-5", "--effort", "max", "--dangerously-skip-permissions"},
		{"codex", "gpt-5", "-c", `model_reasoning_effort="max"`, "--dangerously-bypass-approvals-and-sandbox"},
		{"pi", "anthropic/claude-opus-5-5", "--thinking", "max", "builtin:mcp"},
		{"agy", "gemini-flash", "--effort", "max", "--dangerously-skip-permissions"},
	} {
		for _, resume := range []string{"", session} {
			t.Run(tt.cli+"/"+resume, func(t *testing.T) {
				t.Setenv("HTTP_PROXY", "")
				if tt.cli == "pi" {
					t.Setenv("HTTP_PROXY", proxy.URL)
				}
				req := &agentv1.RunCLIRequest{Cli: tt.cli, Prompt: "hello", Model: tt.model, SessionId: resume, Effort: "max"}
				run := runSummaryFixture(t, tt.cli, req)
				if !hasPair(run.args, tt.flag, tt.value) || !slices.Contains(run.args, tt.tools) {
					t.Errorf("arguments %q miss %s %s or %s", run.args, tt.flag, tt.value, tt.tools)
				}
				req.Effort = ""
				run = runSummaryFixture(t, tt.cli, req)
				for _, arg := range run.args {
					if arg == "--effort" || arg == "--thinking" || strings.HasPrefix(arg, "model_reasoning_effort") {
						t.Errorf("default effort passes %s: %q", arg, run.args)
					}
				}
			})
		}
	}
}

func TestSummaryRunValidation(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: t.TempDir()})
	for name, req := range map[string]*agentv1.RunCLIRequest{
		"resumes a session":           {Cli: "claude", Prompt: "p", Summary: true, SessionId: "saved"},
		"unknown effort":              {Cli: "claude", Prompt: "p", Summary: true, Effort: "max"},
		"oversized rules":             {Cli: "claude", Prompt: "p", Summary: true, SystemPrompt: strings.Repeat("r", 16<<10+1)},
		"null byte in rules":          {Cli: "claude", Prompt: "p", Summary: true, SystemPrompt: "a\x00b"},
		"unknown turn effort":         {Cli: "claude", Prompt: "p", Effort: "minimal"},
		"config in a turn effort":     {Cli: "codex", Prompt: "p", Effort: `low" -c x="y`},
		"turn effort for an endpoint": {Cli: "pi", Prompt: "p", Model: "qwen2.5:7b", PiProvider: "openai-compatible", Effort: "low"},
		"rules outside summary":       {Cli: "claude", Prompt: "p", SystemPrompt: "rules"},
		"effort for an LLM endpoint":  {Cli: "pi", Prompt: "p", Model: "qwen2.5:7b", PiProvider: "openai-compatible", Summary: true, Effort: "low"},
	} {
		stream := &fakeCLIStream{ctx: t.Context()}
		if err := server.RunCLI(req, stream); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: err=%v", name, err)
		}
		if len(stream.frames) != 0 {
			t.Errorf("%s: rejected run sent frames", name)
		}
	}
}
