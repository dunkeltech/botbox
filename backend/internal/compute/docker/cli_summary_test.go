// SPDX-License-Identifier: AGPL-3.0-only

package docker_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/agent"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/compute/docker"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	agentv1 "github.com/dunkeltech/botbox/backend/internal/gen/proto/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestSummaryRunReachesTheAgentInSummaryMode(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	home := t.TempDir()
	binary := filepath.Join(home, "fake-claude")
	script := "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$@\" > \"$HOME/args\"\n" +
		`printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"Ship on Friday."}]}}'` + "\n"
	//nolint:gosec // executable fixture owned only by the current test user
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	drv := cliTestDriver(t, agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"claude": binary}}))
	ctx := compute.WithCLIRunOptions(t.Context(), compute.CLIRunOptions{Summary: true, SystemPrompt: "RULES", Effort: "low"})
	var text strings.Builder
	if err := drv.RunCLI(ctx, "cid", "claude", "messages", "", "claude-haiku-5-5", func(ev engine.Event) error {
		if ev.Kind == engine.EventKindMessage || ev.Kind == engine.EventKindTextDelta {
			text.WriteString(ev.Text)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if text.String() != "Ship on Friday." {
		t.Fatalf("summary text=%q", text.String())
	}
	args, err := os.ReadFile(filepath.Join(home, "args")) // #nosec G304 -- written by the fixture in t.TempDir
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "--no-session-persistence") || !strings.Contains(string(args), "RULES") {
		t.Fatalf("summary options did not reach the CLI: %q", args)
	}
}

// staleAgent predates summary runs: it ignores the summary fields and would
// run the request as a normal turn with tools.
type staleAgent struct {
	agentv1.UnimplementedAgentServiceServer
	sawSummary bool
}

func (s *staleAgent) RunCLI(req *agentv1.RunCLIRequest, stream grpc.ServerStreamingServer[agentv1.RunCLIResponse]) error {
	s.sawSummary = req.Summary
	if err := stream.Send(&agentv1.RunCLIResponse{Data: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"tool output"}]}}` + "\n")}); err != nil {
		return err
	}
	return stream.Send(&agentv1.RunCLIResponse{Exited: true})
}

func TestSummaryRunStopsAnAgentWithoutSummaryMode(t *testing.T) {
	svc := &staleAgent{}
	drv := cliTestDriver(t, svc)
	ctx := compute.WithCLIRunOptions(t.Context(), compute.CLIRunOptions{Summary: true, SystemPrompt: "RULES"})
	events := 0
	err := drv.RunCLI(ctx, "cid", "claude", "messages", "", "claude-haiku-5-5", func(engine.Event) error {
		events++
		return nil
	})
	if !errors.Is(err, docker.ErrSummaryUnsupported) || engine.TurnFailureCode(err) != engine.FailureCLIUnavailable {
		t.Fatalf("err=%v code=%q", err, engine.TurnFailureCode(err))
	}
	if !svc.sawSummary || events != 0 {
		t.Fatalf("summary flag sent=%t, events read=%d", svc.sawSummary, events)
	}
	// A normal turn needs no acknowledgement.
	if err := drv.RunCLI(t.Context(), "cid", "claude", "messages", "", "", func(engine.Event) error { return nil }); err != nil {
		t.Fatalf("normal run: %v", err)
	}
}

// refusingAgent records the effort and refuses the run.
type refusingAgent struct {
	agentv1.UnimplementedAgentServiceServer
	message string
	effort  string
}

func (s *refusingAgent) RunCLI(req *agentv1.RunCLIRequest, _ grpc.ServerStreamingServer[agentv1.RunCLIResponse]) error {
	s.effort = req.Effort
	return status.Error(codes.InvalidArgument, s.message)
}

// An agent older than ADR-0072 refuses an effort for normal turns. People must
// learn that the image is outdated instead of reading a provider failure.
func TestTurnEffortNamesAnOutdatedAgent(t *testing.T) {
	svc := &refusingAgent{message: "system prompt and effort require summary mode"}
	drv := cliTestDriver(t, svc)
	ctx := compute.WithCLIRunOptions(t.Context(), compute.CLIRunOptions{Effort: "high"})
	run := func() error {
		return drv.RunCLI(ctx, "cid", "claude", "hi", "", "claude-opus-5-5", func(engine.Event) error { return nil })
	}
	if err := run(); !errors.Is(err, docker.ErrEffortUnsupported) || engine.TurnFailureCode(err) != engine.FailureSandboxOutdated {
		t.Fatalf("err=%v code=%q", err, engine.TurnFailureCode(err))
	}
	if svc.effort != "high" {
		t.Fatalf("effort sent=%q", svc.effort)
	}
	svc.message = "invalid CLI turn"
	if err := run(); err == nil || errors.Is(err, docker.ErrEffortUnsupported) {
		t.Fatalf("other refusal err=%v", err)
	}
}
