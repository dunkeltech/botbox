// SPDX-License-Identifier: AGPL-3.0-only

package engine_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/engine"
)

// pngBase64Magic starts every base64 PNG. No event may carry image bytes.
const pngBase64Magic = "iVBORw0KGgo"

func readGzipFixture(t *testing.T, name string) []byte {
	t.Helper()
	zr, err := gzip.NewReader(openFixture(t, name))
	if err != nil {
		t.Fatalf("open gzip fixture %s: %v", name, err)
	}
	data, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read gzip fixture %s: %v", name, err)
	}
	return data
}

func parseClaudeBothWays(t *testing.T, input []byte) ([]engine.Event, error) {
	t.Helper()
	batch, batchErr := engine.ParseClaudeStream(context.Background(), bytes.NewReader(input))
	var live []engine.Event
	liveErr := engine.Stream(context.Background(), "claude", io.NopCloser(bytes.NewReader(input)), nil, func(ev engine.Event) error {
		live = append(live, ev)
		return nil
	})
	if (batchErr == nil) != (liveErr == nil) || engine.TurnFailureCode(batchErr) != engine.TurnFailureCode(liveErr) {
		t.Fatalf("batch and live parsing disagree: batch=%v live=%v", batchErr, liveErr)
	}
	if batchErr == nil && !reflect.DeepEqual(batch, live) {
		t.Fatalf("live events differ from batch events:\nlive=%+v\nbatch=%+v", live, batch)
	}
	return batch, batchErr
}

// The screencast failure: after an approval, the resumed turn opened a
// downloaded photo with Read. Claude Code wrote the image twice into one
// 1.28 MB record, over the 1 MiB record cap, and the turn failed.
func TestClaudeResumedImageReadFixture(t *testing.T) {
	t.Parallel()
	input := readGzipFixture(t, "claude_resume_image.jsonl.gz")
	lines := bytes.Split(bytes.TrimSpace(input), []byte("\n"))
	if len(lines) != 12 || len(lines[9]) <= 1<<20 {
		t.Fatalf("fixture no longer has the oversized Read record: %d lines", len(lines))
	}

	events, err := parseClaudeBothWays(t, input)
	if err != nil {
		t.Fatalf("parse resumed turn: %v", err)
	}
	const session = "f80f51e6-c5ab-4c23-accb-01907a53b3dc"
	want := []engine.Event{
		{Kind: engine.EventKindStatus, Status: "thinking", SessionID: session},
		{Kind: engine.EventKindStatus, Status: "thinking", SessionID: session},
		{Kind: engine.EventKindToolCall, ToolID: "toolu_fixture_03_1", ToolName: "Bash", Status: "action"},
		{Kind: engine.EventKindToolResult, ToolID: "toolu_fixture_03_1", Text: "reachable"},
		{Kind: engine.EventKindMessage, Text: "The host is reachable now. Downloading."},
		{Kind: engine.EventKindToolCall, ToolID: "toolu_fixture_04_1", ToolName: "Bash", Status: "action"},
		{Kind: engine.EventKindToolResult, ToolID: "toolu_fixture_04_1", Text: "-rw-r--r-- 1 bot bot 480503 Nov 29 20:06 photo.png"},
		{Kind: engine.EventKindToolCall, ToolID: "toolu_fixture_05_0", ToolName: "Read", Status: "action"},
		{Kind: engine.EventKindToolResult, ToolID: "toolu_fixture_05_0"},
		{Kind: engine.EventKindMessage, Text: "Saved the photo as ~/downloads/hero/photo.png."},
		{Kind: engine.EventKindUsage, InputTokens: 40, OutputTokens: 12},
		{Kind: engine.EventKindStatus, Status: "idle"},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %+v, want %d events", events, len(want))
	}
	for i := range want {
		got := events[i]
		if got.Kind == engine.EventKindToolCall && len(got.ToolInput) == 0 {
			t.Fatalf("event %d lost its tool input: %+v", i, got)
		}
		got.ToolInput = nil
		if !reflect.DeepEqual(got, want[i]) {
			t.Fatalf("event %d = %+v, want %+v", i, got, want[i])
		}
	}
	if read := string(events[7].ToolInput); !strings.HasSuffix(read, `/downloads/hero/photo.png"}`) {
		t.Fatalf("Read input = %s", read)
	}
	for _, ev := range events {
		if strings.Contains(ev.Text, pngBase64Magic) || bytes.Contains(ev.ToolInput, []byte(pngBase64Magic)) {
			t.Fatalf("image payload leaked into event %+v", ev)
		}
	}
}

func claudeLine(t *testing.T, record any) string {
	t.Helper()
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestClaudeStreamDropsUnreadPayloads(t *testing.T) {
	t.Parallel()
	// Quotes, backslashes and escapes (json.Marshal writes "<" as <)
	// inside a dropped string must not end it early.
	big := strings.Repeat(`A"\\/<é`+"\t", (1<<20)/8) + `\`
	image := map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": big}}
	for _, tc := range []struct {
		name   string
		record any
		want   []engine.Event
	}{
		{
			// MCP screenshots arrive as text and image blocks; the text stays.
			name: "tool result image blocks",
			record: map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{
				"type": "tool_result", "content": []any{image, map[string]any{"type": "text", "text": "desktop"}, image},
				"tool_use_id": "toolu_shot", "is_error": true,
			}}}},
			want: []engine.Event{{Kind: engine.EventKindToolResult, ToolID: "toolu_shot", Text: "desktop", IsError: true}},
		},
		{
			name: "user image block",
			record: map[string]any{"type": "user", "message": map[string]any{"content": []any{
				image, map[string]any{"type": "tool_result", "tool_use_id": "toolu_after", "content": "ok"},
			}}},
			want: []engine.Event{{Kind: engine.EventKindToolResult, ToolID: "toolu_after", Text: "ok"}},
		},
		{
			// Claude Code copies every tool result, including file contents, here.
			name: "structured tool result copy",
			record: map[string]any{"tool_use_result": map[string]any{
				"file": map[string]any{"base64": big, "content": big, "nested": []any{big, 1, true, nil, map[string]any{big[:64]: big}}},
			}, "type": "user", "message": map[string]any{"content": []any{map[string]any{
				"type": "tool_result", "tool_use_id": "toolu_read", "content": "read",
			}}}},
			want: []engine.Event{{Kind: engine.EventKindToolResult, ToolID: "toolu_read", Text: "read"}},
		},
		{
			name:   "structured tool result as one string",
			record: map[string]any{"type": "user", "tool_use_result": big, "message": map[string]any{"content": "echo"}},
		},
		{
			// Deeper than the tracked path, the outer key still decides.
			name: "deeply nested structured tool result",
			record: map[string]any{"type": "user", "message": map[string]any{"content": "echo"},
				"tool_use_result": []any{[]any{[]any{[]any{[]any{[]any{[]any{[]any{[]any{map[string]any{"data": big}}}}}}}}}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			line := claudeLine(t, tc.record)
			if len(line) <= 1<<20 {
				t.Fatalf("test record has only %d bytes", len(line))
			}
			events, err := parseClaudeBothWays(t, []byte(line+"\n"))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if !reflect.DeepEqual(events, tc.want) {
				t.Fatalf("events = %+v, want %+v", events, tc.want)
			}
		})
	}
}

func TestClaudeStreamRejectsOversizedReadFields(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("A", (1<<20)+16)
	payload := map[string]any{"source": map[string]any{"data": big}}
	for name, record := range map[string]any{
		// Secret request cards and the chat trace read tool input, so it is never shortened.
		"tool input":       map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "t", "name": "Bash", "input": map[string]any{"command": big}}}}},
		"tool input image": map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "t", "name": "mcp__x__upload", "input": payload}}}},
		"assistant text":   map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": big}}}},
		"tool result text": map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t", "content": big}}}},
		"result block":     map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t", "content": []any{map[string]any{"type": "text", "text": big}}}}}},
		"other source":     map[string]any{"type": "user", "message": payload},
		"top-level data":   map[string]any{"type": "user", "source": map[string]any{"data": big}},
		"unknown record":   map[string]any{"type": "future_event", "blob": big},
		// Only strings are dropped; structure still counts against the cap.
		"structure": map[string]any{"type": "user", "tool_use_result": make([]int, (1<<20)/2)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseClaudeBothWays(t, []byte(claudeLine(t, record)+"\n"))
			if !errors.Is(err, engine.ErrLineTooLong) || engine.TurnFailureCode(err) != engine.FailureStreamFormat {
				t.Fatalf("err = %v, want ErrLineTooLong as stream format failure", err)
			}
		})
	}
}

func TestClaudeStreamRejectsTruncatedAndInvalidPayloads(t *testing.T) {
	t.Parallel()
	fixture := readGzipFixture(t, "claude_resume_image.jsonl.gz")
	lines := bytes.Split(bytes.TrimSpace(fixture), []byte("\n"))
	read := lines[9]
	dataAt := bytes.Index(read, []byte(`"data":"`)) + len(`"data":"`)
	copyAt := bytes.Index(read, []byte(`"base64":"`)) + len(`"base64":"`)
	head := bytes.Join(lines[:9], []byte("\n"))
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	big := strings.Repeat("A", (1<<20)+16)
	// Apart from the dropped string these records are valid, so only the
	// reader's own string checks can reject them.
	record := func(result string) []byte {
		return []byte(`{"type":"user","message":{"content":"echo"},"tool_use_result":` + result + `}`)
	}
	if _, err := parseClaudeBothWays(t, record(`{"file":["`+big+`é\"\\"]}`)); err != nil {
		t.Fatalf("valid record template: %v", err)
	}

	for name, input := range map[string][]byte{
		// The CLI died while writing the image: EOF inside the dropped string.
		"truncated in image data": join(head, []byte("\n"), read[:dataAt+300_000]),
		"truncated in copy":       join(head, []byte("\n"), read[:copyAt+100]),
		"truncated after escape":  []byte(`{"type":"user","message":{"content":"echo"},"tool_use_result":"` + big + `\`),
		"truncated in unicode":    []byte(`{"type":"user","message":{"content":"echo"},"tool_use_result":"` + big + `\u00`),
		// A raw newline ends the record inside the string.
		"split record":           join(head, []byte("\n"), read[:dataAt+50], []byte("\n"), read[dataAt+50:]),
		"truncated after string": join(head, []byte("\n"), read[:len(read)-2]),
		"invalid escape":         record(`"` + big + `\q"`),
		"invalid unicode escape": record(`"` + big + `\u12G4"`),
		"control character":      record(`"` + big + "\x01" + `"`),
		"raw tab":                record(`"` + big + "\t" + `"`),
		"bad structure":          record(`{"file" "` + big + `"}`),
		"unclosed container":     record(`["` + big + `"`),
		"garbage":                []byte(`not json "` + big + `"`),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseClaudeBothWays(t, input)
			if engine.TurnFailureCode(err) != engine.FailureStreamFormat {
				t.Fatalf("err = %v, want stream format failure", err)
			}
			if strings.Contains(err.Error(), pngBase64Magic) || strings.Contains(err.Error(), "AAAA") {
				t.Fatal("payload exposed in error")
			}
		})
	}
}

func TestClaudeStreamAcceptsUnknownSmallRecords(t *testing.T) {
	t.Parallel()
	input := strings.Join([]string{
		`{"type":"system","subtype":"thinking_tokens","estimated_tokens":6,"session_id":"s"}`,
		`{"type":"future_event","tool_use_result":{"file":{"base64":"` + pngBase64Magic + `"}},"payload":[1,{"a":null}]}`,
		`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"plan","signature":"c2ln"},{"type":"text","text":"after"}]}}`,
	}, "\n")
	events, err := parseClaudeBothWays(t, []byte(input))
	if err != nil {
		t.Fatal(err)
	}
	want := []engine.Event{
		{Kind: engine.EventKindStatus, Status: "thinking", SessionID: "s"},
		{Kind: engine.EventKindMessage, Text: "after"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %+v, want %+v", events, want)
	}
}

func TestOtherStreamsKeepFullRecords(t *testing.T) {
	t.Parallel()
	// Payload paths are Claude's. Other CLIs keep the plain record cap.
	line := `{"type":"item.completed","tool_use_result":"` + strings.Repeat("A", (1<<20)+16) + `"}`
	if _, err := engine.ParseCodexStream(context.Background(), strings.NewReader(line)); !errors.Is(err, engine.ErrLineTooLong) {
		t.Fatalf("err = %v, want ErrLineTooLong", err)
	}
}
