// SPDX-License-Identifier: AGPL-3.0-only

package docker_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/agent"
	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/compute/docker"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/engine/enginetest"
	agentv1 "github.com/dunkeltech/botbox/backend/internal/gen/proto/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// pngBase64Magic starts every base64 PNG. No event may carry image bytes.
const pngBase64Magic = "iVBORw0KGgo"

// cliTestDriver connects a driver to svc over an in-memory gRPC connection.
func cliTestDriver(t *testing.T, svc agentv1.AgentServiceServer) *docker.Driver {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	agentv1.RegisterAgentServiceServer(grpcServer, svc)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(grpcServer.Stop)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.45/containers/cid/json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"Id":"cid","State":{"Running":true},"NetworkSettings":{"Ports":{},"Networks":{"botbox-net":{"IPAddress":"172.20.0.5"}}}}`))
	}))
	t.Cleanup(api.Close)
	drv, err := docker.NewDriver(docker.Options{
		BaseURL: api.URL,
		AgentDialer: func(context.Context, string) (*grpc.ClientConn, error) {
			return grpc.NewClient("passthrough:///agent", grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
					return listener.DialContext(ctx)
				}))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return drv
}

func claudeImageFixture(t *testing.T, reads int) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "engine", "testdata", "claude_resume_image.jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := enginetest.ClaudeImageReads(fixture, reads)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

// A recorded Claude turn runs through the real agent, gRPC and the worker's
// parser. The fake CLI only prints files and never calls a model.
func TestRunCLIOutputLimitsThroughAgent(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	home := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("images.jsonl", claudeImageFixture(t, 8))
	write("image.jsonl", claudeImageFixture(t, 1))
	write("text.jsonl", []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"`+strings.Repeat("a", 64<<10)+`"}]}}`+"\n"))
	const (
		completes = iota
		agentLimit
		recordBudget
	)
	for _, tc := range []struct {
		name, script string
		want         int
	}{
		// About 10 MB of stdout, over the old 8 MiB agent cap.
		{"eight image reads", `cat "$HOME/images.jsonl"`, completes},
		// The parser drops the image bytes, so the agent's raw limit stops
		// this runaway CLI.
		{"endless image reads", `while :; do cat "$HOME/image.jsonl"; done`, agentLimit},
		// Reply text is kept, so the worker's record budget stops it first.
		{"endless reply text", `while :; do cat "$HOME/text.jsonl"; done`, recordBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binary := filepath.Join(home, "fake-claude")
			//nolint:gosec // executable fixture owned only by the current test user
			if err := os.WriteFile(binary, []byte("#!/bin/sh\ncat >/dev/null\n"+tc.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			drv := cliTestDriver(t, agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"claude": binary}}))
			results := map[string]bool{}
			err := drv.RunCLI(t.Context(), "cid", "claude", "Open the photos", "", "", func(ev engine.Event) error {
				if strings.Contains(ev.Text, pngBase64Magic) || bytes.Contains(ev.ToolInput, []byte(pngBase64Magic)) {
					t.Errorf("image payload leaked into event %+v", ev)
				}
				if ev.Kind == engine.EventKindToolResult && strings.HasPrefix(ev.ToolID, "toolu_fixture_05_") {
					results[ev.ToolID] = true
				}
				return nil
			})
			if tc.want == completes {
				if err != nil || len(results) != 8 {
					t.Fatalf("err = %v, image results = %v", err, results)
				}
				return
			}
			stoppedBy := map[bool]int{status.Code(err) == codes.ResourceExhausted: agentLimit, errors.Is(err, engine.ErrOutputLimit): recordBudget}[true]
			if engine.TurnFailureCode(err) != engine.FailureOutputLimit || stoppedBy != tc.want {
				t.Fatalf("err = %v (code %q)", err, engine.TurnFailureCode(err))
			}
		})
	}
}

// hostileAgent ignores the agent's output limit. The bot user can replace
// the real agent, so the worker must enforce the limit itself.
type hostileAgent struct {
	agentv1.UnimplementedAgentServiceServer
	stderr   bool
	finished chan bool
}

func (h *hostileAgent) RunCLI(_ *agentv1.RunCLIRequest, stream grpc.ServerStreamingServer[agentv1.RunCLIResponse]) error {
	defer close(h.finished)
	chunk := bytes.Repeat([]byte("A"), 32<<10)
	limit := bots.MaxCLIStdoutBytes
	if h.stderr {
		chunk[len(chunk)-1] = '\n'
		limit = bots.MaxCLIStderrBytes
	} else if err := stream.Send(&agentv1.RunCLIResponse{Data: []byte(`{"type":"user","tool_use_result":{"file":{"base64":"`)}); err != nil {
		return err
	}
	// Flow control stops this loop long before the end once the worker stops
	// reading. Without the worker's limit, the stdout record would only end
	// as a format failure after 3 x 64 MiB.
	for sent := 0; sent < 3*limit; sent += len(chunk) {
		if err := stream.Send(&agentv1.RunCLIResponse{Data: chunk, Stderr: h.stderr}); err != nil {
			return err
		}
	}
	h.finished <- true
	return stream.Send(&agentv1.RunCLIResponse{Exited: true})
}

func TestRunCLIRejectsAgentOverOutputLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		stderr bool
	}{
		// One endless image payload: the parser drops it, so only the raw
		// limit bounds the bytes the worker reads.
		{"stdout payload", false},
		{"stderr lines", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := &hostileAgent{stderr: tc.stderr, finished: make(chan bool, 1)}
			drv := cliTestDriver(t, svc)
			err := drv.RunCLI(t.Context(), "cid", "claude", "hi", "", "", func(engine.Event) error { return nil })
			if engine.TurnFailureCode(err) != engine.FailureOutputLimit || !errors.Is(err, engine.ErrOutputLimit) {
				t.Fatalf("err = %v (code %q)", err, engine.TurnFailureCode(err))
			}
			// The worker cancels the call, so the hostile stream ends early.
			if <-svc.finished {
				t.Fatal("hostile agent sent its whole stream")
			}
		})
	}
}
