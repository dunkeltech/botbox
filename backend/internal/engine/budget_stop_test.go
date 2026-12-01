// SPDX-License-Identifier: AGPL-3.0-only

package engine_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/engine"
)

// TestBudgetStopStreamsAddNoChatText replays what the pinned CLIs print after
// the proxy's 429 budget_exceeded (images/sandbox/tests/budget_stop_contract.py).
// The worker ends these turns as budget_exceeded (ADR-0048). The streams must
// decode cleanly and must not add reply text or a trace message, so the chat
// shows only the bot.Box budget message.
func TestBudgetStopStreamsAddNoChatText(t *testing.T) {
	for _, tc := range []struct{ cli, fixture string }{
		{"claude", "budget_stop_claude.jsonl"},
		{"codex", "budget_stop_codex.jsonl"},
	} {
		t.Run(tc.cli, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", tc.fixture))
			if err != nil {
				t.Fatal(err)
			}
			var sessions int
			err = engine.Stream(context.Background(), tc.cli, io.NopCloser(strings.NewReader(string(data))), nil, func(ev engine.Event) error {
				if ev.Kind != engine.EventKindStatus || ev.Status != "thinking" {
					t.Errorf("budget stop output produced a chat event: %+v", ev)
				}
				if ev.SessionID != "" {
					sessions++
				}
				return nil
			})
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			// The session ID still reaches the worker, so the next turn resumes.
			if sessions == 0 {
				t.Fatal("session ID was not reported")
			}
		})
	}
}

// TestBudgetStopStreamsRejectBrokenRecords keeps the fixtures honest: a cut
// record is still a stream format failure, not a silent budget stop.
func TestBudgetStopStreamsRejectBrokenRecords(t *testing.T) {
	for _, tc := range []struct{ cli, fixture string }{
		{"claude", "budget_stop_claude.jsonl"},
		{"codex", "budget_stop_codex.jsonl"},
	} {
		t.Run(tc.cli, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", tc.fixture))
			if err != nil {
				t.Fatal(err)
			}
			cut := string(data[:len(data)/2]) + "\n"
			err = engine.Stream(context.Background(), tc.cli, io.NopCloser(strings.NewReader(cut)), nil, func(engine.Event) error { return nil })
			if engine.TurnFailureCode(err) != engine.FailureStreamFormat {
				t.Fatalf("cut record: %v", err)
			}
		})
	}
}
