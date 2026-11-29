// SPDX-License-Identifier: AGPL-3.0-only

package engine_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/engine/enginetest"
)

// turnRecordBudget mirrors the engine's per-turn budget for kept record bytes.
const turnRecordBudget = 8 << 20

// Claude Code writes each image Read as one 1.28 MB record. Eight reads are
// about 10 MB, more than the old 8 MiB output cap that cut such turns off.
// The dropped image bytes do not count against the record budget.
func TestClaudeTurnWithManyImageReads(t *testing.T) {
	t.Parallel()
	const reads = 8
	input, err := enginetest.ClaudeImageReads(readGzipFixture(t, "claude_resume_image.jsonl.gz"), reads)
	if err != nil {
		t.Fatal(err)
	}
	if len(input) <= turnRecordBudget {
		t.Fatalf("turn has %d bytes, want more than the old 8 MiB cap", len(input))
	}
	events, err := parseClaudeBothWays(t, input)
	if err != nil {
		t.Fatalf("parse image turn: %v", err)
	}
	results := map[string]bool{}
	for _, ev := range events {
		if strings.Contains(ev.Text, pngBase64Magic) || bytes.Contains(ev.ToolInput, []byte(pngBase64Magic)) {
			t.Fatalf("image payload leaked into event %+v", ev)
		}
		if ev.Kind == engine.EventKindToolResult && strings.HasPrefix(ev.ToolID, "toolu_fixture_05_") {
			results[ev.ToolID] = true
		}
	}
	if len(results) != reads || events[len(events)-1].Status != "idle" {
		t.Fatalf("image results = %v, last event = %+v", results, events[len(events)-1])
	}
}

// claudeText returns an assistant text record of exactly size bytes.
func claudeText(t *testing.T, size int) string {
	t.Helper()
	const prefix, suffix = `{"type":"assistant","message":{"content":[{"type":"text","text":"`, `"}]}}`
	if size < len(prefix)+len(suffix) {
		t.Fatalf("record size %d too small", size)
	}
	return prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix
}

// Text, tool input and tool results stay in memory or in the database, so
// the bytes the decoder reads keep the earlier 8 MiB bound per turn.
func TestClaudeTurnRecordBudget(t *testing.T) {
	t.Parallel()
	record := claudeText(t, turnRecordBudget/16)
	atBudget := strings.Repeat(record+"\n", 16)
	for _, tc := range []struct {
		name     string
		input    string
		wantCode string
	}{
		{"exactly the budget", atBudget, ""},
		{"one record over the budget", atBudget + `{"type":"result"}` + "\n", engine.FailureOutputLimit},
		{"replies far over the budget", strings.Repeat(record+"\n", 40), engine.FailureOutputLimit},
		// 9 MiB of tool_use_result payload is dropped, so only the record
		// skeletons and the reply count.
		{"dropped payloads do not count", strings.Repeat(`{"type":"user","tool_use_result":{"file":{"base64":"`+strings.Repeat("A", 1<<20)+`"}},"message":{"content":[]}}`+"\n", 9) + record + "\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseClaudeBothWays(t, []byte(tc.input))
			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("parse: %v", err)
				}
				return
			}
			if engine.TurnFailureCode(err) != tc.wantCode || !errors.Is(err, engine.ErrOutputLimit) {
				t.Fatalf("err = %v (code %q), want %s", err, engine.TurnFailureCode(err), tc.wantCode)
			}
		})
	}
}

// Codex, agy and Pi drop nothing, so every stdout byte counts.
func TestCodexTurnRecordBudget(t *testing.T) {
	t.Parallel()
	pad := `{"type":"fixture_padding","pad":"` + strings.Repeat("a", 1<<19) + `"}` + "\n"
	input := strings.Repeat(pad, 17)
	if _, err := engine.ParseCodexStream(context.Background(), strings.NewReader(input)); engine.TurnFailureCode(err) != engine.FailureOutputLimit {
		t.Fatalf("batch err = %v", err)
	}
	err := engine.Stream(context.Background(), "codex", io.NopCloser(strings.NewReader(input)), nil, func(engine.Event) error { return nil })
	if engine.TurnFailureCode(err) != engine.FailureOutputLimit {
		t.Fatalf("live err = %v", err)
	}
}

// Stderr is only drained. The raw stderr cap at the agent and worker bounds it.
func TestStderrDoesNotCountAgainstRecordBudget(t *testing.T) {
	t.Parallel()
	stderr := strings.Repeat(strings.Repeat("w", 1023)+"\n", 9<<10)
	stdout := `{"type":"system","subtype":"init","session_id":"s"}` + "\n"
	err := engine.Stream(context.Background(), "claude", io.NopCloser(strings.NewReader(stdout)), io.NopCloser(strings.NewReader(stderr)), func(engine.Event) error { return nil })
	if err != nil {
		t.Fatalf("stream with large stderr: %v", err)
	}
}
