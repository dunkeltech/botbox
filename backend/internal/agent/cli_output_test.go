// SPDX-License-Identifier: AGPL-3.0-only

package agent_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/agent"
	"github.com/dunkeltech/botbox/backend/internal/bots"
	agentv1 "github.com/dunkeltech/botbox/backend/internal/gen/proto/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// countingCLIStream counts bytes instead of keeping frames, so these tests do
// not hold 64 MiB of output.
type countingCLIStream struct {
	fakeCLIStream
	stdout, stderr int
	exited         bool
}

func (s *countingCLIStream) Send(frame *agentv1.RunCLIResponse) error {
	if frame.Stderr {
		s.stderr += len(frame.Data)
	} else {
		s.stdout += len(frame.Data)
	}
	s.exited = s.exited || frame.Exited
	return nil
}

func TestRunCLIOutputLimits(t *testing.T) {
	home := t.TempDir()
	// A CLI over the limit then waits on a FIFO that never gets a writer, so
	// only killing its process group lets RunCLI return.
	if err := syscall.Mkfifo(filepath.Join(home, "hold"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HTTP_PROXY", "")
	const hold = `; exec cat "$HOME/hold"`
	for _, tc := range []struct {
		name       string
		script     string
		wantCode   codes.Code
		wantStdout int // -1 when the cut-off point does not matter
		wantExited bool
	}{
		{"stdout at the limit", fmt.Sprintf("head -c %d /dev/zero", bots.MaxCLIStdoutBytes), codes.OK, bots.MaxCLIStdoutBytes, true},
		{"stdout over the limit", fmt.Sprintf("head -c %d /dev/zero%s", bots.MaxCLIStdoutBytes+1, hold), codes.ResourceExhausted, -1, false},
		{"stderr over the limit", fmt.Sprintf("head -c %d /dev/zero >&2%s", bots.MaxCLIStderrBytes+1, hold), codes.ResourceExhausted, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binary := filepath.Join(home, "fake-cli")
			//nolint:gosec // executable fixture owned only by the current test user
			if err := os.WriteFile(binary, []byte("#!/bin/sh\ncat >/dev/null\n"+tc.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			server := agent.NewServerWithOptions(agent.ServerOptions{HomeDir: home, CLIBinaries: map[string]string{"codex": binary}})
			stream := &countingCLIStream{fakeCLIStream: fakeCLIStream{ctx: context.Background()}}
			err := server.RunCLI(&agentv1.RunCLIRequest{Cli: "codex", Prompt: "fixture"}, stream)
			if status.Code(err) != tc.wantCode {
				t.Fatalf("err = %v, want %s", err, tc.wantCode)
			}
			// Bytes over the limit are never sent, so the worker can treat
			// more as a hostile agent.
			if stream.stdout > bots.MaxCLIStdoutBytes || stream.stderr > bots.MaxCLIStderrBytes {
				t.Fatalf("sent stdout=%d stderr=%d", stream.stdout, stream.stderr)
			}
			if tc.wantStdout >= 0 && stream.stdout != tc.wantStdout || stream.exited != tc.wantExited {
				t.Fatalf("stdout=%d exited=%v", stream.stdout, stream.exited)
			}
		})
	}
}
