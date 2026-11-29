// SPDX-License-Identifier: AGPL-3.0-only

package engine_test

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/engine"
)

const codexRequestTool = "mcp__botbox_desktop__request_secret"

func parseCodexBothWays(t *testing.T, input func() io.Reader) []engine.Event {
	t.Helper()
	batch, err := engine.ParseCodexStream(context.Background(), input())
	if err != nil {
		t.Fatalf("ParseCodexStream: %v", err)
	}
	var live []engine.Event
	err = engine.Stream(context.Background(), "codex", io.NopCloser(input()), nil, func(ev engine.Event) error {
		live = append(live, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if !reflect.DeepEqual(batch, live) {
		t.Fatalf("live events differ from batch events:\nlive=%+v\nbatch=%+v", live, batch)
	}
	return batch
}

func secretCalls(events []engine.Event) []engine.Event {
	var calls []engine.Event
	for _, ev := range events {
		if ev.Kind == engine.EventKindToolCall && engine.IsRequestSecretTool(ev.ToolName) {
			calls = append(calls, ev)
		}
	}
	return calls
}

// Codex 0.170 runs MCP tools inside its `exec` code-mode tool. The JSON
// stream never shows the wrapper, only one mcp_tool_call item per nested
// call. Both fixtures were recorded from the pinned binary against a fake
// Responses API; images/sandbox/tests/codex_exec_mcp_contract.py re-checks
// the shape whenever the CLI is bumped.
func TestCodexMCPToolCallFixtures(t *testing.T) {
	t.Parallel()
	wantInput := map[string]string{
		"kind": "cli_egress", "adapter_id": "gitea_api", "target_origin": "https://gitea.example.org",
		"env_placeholder_name": "GITEA_TOKEN", "reason": "Verify Gitea API access with gt api user.",
	}
	for _, tc := range []struct{ name, fixture, id string }{
		{"wrapped in exec", "codex_mcp_exec.jsonl", "item_1"},
		{"direct call", "codex_mcp_direct.jsonl", "item_1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			events := parseCodexBothWays(t, func() io.Reader { return openFixture(t, tc.fixture) })
			calls := secretCalls(events)
			if len(calls) != 1 {
				t.Fatalf("want exactly one request_secret tool call, got %d in %+v", len(calls), events)
			}
			call := calls[0]
			if call.ToolName != codexRequestTool || call.ToolID != tc.id || call.Status != "action" {
				t.Fatalf("unexpected tool call: %+v", call)
			}
			var got map[string]string
			if err := json.Unmarshal(call.ToolInput, &got); err != nil || !reflect.DeepEqual(got, wantInput) {
				t.Fatalf("tool input = %s (%v), want %v", call.ToolInput, err, wantInput)
			}
			var result *engine.Event
			for i, ev := range events {
				if ev.Kind == engine.EventKindToolResult && ev.ToolID == tc.id {
					result = &events[i]
				}
			}
			if result == nil || result.IsError || result.Text != "Secret request submitted to chat. Waiting for human input." {
				t.Fatalf("unexpected tool result: %+v", result)
			}
		})
	}

	t.Run("exec script that never runs the call", func(t *testing.T) {
		t.Parallel()
		// The script names request_secret and guards the call behind a false
		// condition. Only executed calls may open a card, so the engine must
		// not guess from script text.
		events := parseCodexBothWays(t, func() io.Reader { return openFixture(t, "codex_mcp_exec_no_call.jsonl") })
		if calls := secretCalls(events); len(calls) != 0 {
			t.Fatalf("unexecuted request_secret produced tool calls: %+v", calls)
		}
		var tools []string
		for _, ev := range events {
			if ev.Kind == engine.EventKindToolCall {
				tools = append(tools, ev.ToolName)
			}
		}
		if !reflect.DeepEqual(tools, []string{"shell"}) {
			t.Fatalf("tool calls = %v, want only the shell check", tools)
		}
	})

	t.Run("MCP server rejects the call", func(t *testing.T) {
		t.Parallel()
		events := parseCodexBothWays(t, func() io.Reader { return openFixture(t, "codex_mcp_exec_error.jsonl") })
		if calls := secretCalls(events); len(calls) != 1 || calls[0].ToolID != "item_0" {
			t.Fatalf("want the started call to be reported once, got %+v", calls)
		}
		var result *engine.Event
		for i, ev := range events {
			if ev.Kind == engine.EventKindToolResult && ev.ToolID == "item_0" {
				result = &events[i]
			}
		}
		if result == nil || !result.IsError || !strings.Contains(result.Text, "unsupported HTTPS credential adapter") {
			t.Fatalf("failed MCP call not reported as error: %+v", result)
		}
	})
}

func TestCodexMCPToolCallRecords(t *testing.T) {
	t.Parallel()
	started := func(item string) string { return `{"type":"item.started","item":` + item + `}` }
	completed := func(item string) string { return `{"type":"item.completed","item":` + item + `}` }
	const requestArgs = `{"kind":"cli_egress","adapter_id":"gitea_api","reason":"deploy","env_placeholder_name":"GITEA_TOKEN"}`
	secretItem := `{"id":"item_7","type":"mcp_tool_call","server":"botbox_desktop","tool":"request_secret","arguments":` + requestArgs + `,"result":null,"error":null,"status":"in_progress"}`
	doneItem := `{"id":"item_7","type":"mcp_tool_call","server":"botbox_desktop","tool":"request_secret","arguments":` + requestArgs + `,"result":{"content":[{"type":"text","text":"ok"}]},"error":null,"status":"completed"}`

	t.Run("started and completed report one call", func(t *testing.T) {
		t.Parallel()
		input := started(secretItem) + "\n" + completed(doneItem) + "\n"
		events := parseCodexBothWays(t, func() io.Reader { return strings.NewReader(input) })
		if kinds := collectKinds(events); !reflect.DeepEqual(kinds, []engine.EventKind{engine.EventKindToolCall, engine.EventKindToolResult}) {
			t.Fatalf("kinds = %v", kinds)
		}
	})

	t.Run("completion without start still reports the call first", func(t *testing.T) {
		t.Parallel()
		// A missed begin event must not hide a secret request.
		events := parseCodexBothWays(t, func() io.Reader { return strings.NewReader(completed(doneItem) + "\n") })
		if kinds := collectKinds(events); !reflect.DeepEqual(kinds, []engine.EventKind{engine.EventKindToolCall, engine.EventKindToolResult}) {
			t.Fatalf("kinds = %v", kinds)
		}
		if events[0].ToolName != codexRequestTool || string(events[0].ToolInput) != requestArgs {
			t.Fatalf("unexpected call: %+v", events[0])
		}
	})

	t.Run("repeated start is reported once", func(t *testing.T) {
		t.Parallel()
		input := started(secretItem) + "\n" + started(secretItem) + "\n"
		events := parseCodexBothWays(t, func() io.Reader { return strings.NewReader(input) })
		if len(secretCalls(events)) != 1 {
			t.Fatalf("duplicate start produced %+v", events)
		}
	})

	t.Run("string arguments are passed through undecoded", func(t *testing.T) {
		t.Parallel()
		// A JSON-encoded string is not an MCP argument object. Decoding it
		// would open a card for a call the MCP server rejected.
		nested := strings.Replace(secretItem, `"arguments":`+requestArgs, `"arguments":`+jsonString(t, requestArgs), 1)
		events := parseCodexBothWays(t, func() io.Reader { return strings.NewReader(started(nested) + "\n") })
		calls := secretCalls(events)
		if len(calls) != 1 || string(calls[0].ToolInput) != jsonString(t, requestArgs) {
			t.Fatalf("string arguments were rewritten: %+v", calls)
		}
	})

	t.Run("missing arguments", func(t *testing.T) {
		t.Parallel()
		item := `{"id":"item_8","type":"mcp_tool_call","server":"botbox_desktop","tool":"request_secret","status":"in_progress"}`
		events := parseCodexBothWays(t, func() io.Reader { return strings.NewReader(started(item) + "\n") })
		if calls := secretCalls(events); len(calls) != 1 || calls[0].ToolInput != nil {
			t.Fatalf("unexpected call: %+v", calls)
		}
	})

	t.Run("image results do not copy image bytes", func(t *testing.T) {
		t.Parallel()
		item := `{"id":"item_9","type":"mcp_tool_call","server":"botbox_desktop","tool":"screenshot","arguments":{},"result":{"content":[{"type":"image","data":"iVBORw0KGgoPRIVATE","mimeType":"image/png"},{"type":"text","text":"1280x800"}]},"error":null,"status":"completed"}`
		events := parseCodexBothWays(t, func() io.Reader { return strings.NewReader(completed(item) + "\n") })
		if len(events) != 2 || events[1].Text != "1280x800" || strings.Contains(events[1].Text, "PRIVATE") {
			t.Fatalf("unexpected events: %+v", events)
		}
	})

	t.Run("other tools are not secret requests", func(t *testing.T) {
		t.Parallel()
		input := strings.Join([]string{
			started(`{"id":"item_1","type":"command_execution","command":"echo request_secret"}`),
			started(`{"id":"item_2","type":"mcp_tool_call","server":"botbox_desktop","tool":"request_secret_status","arguments":{"reason":"x"}}`),
			started(`{"id":"item_3","type":"mcp_tool_call","server":"botbox_team","tool":"team_status","arguments":{"text":"request_secret"}}`),
		}, "\n") + "\n"
		events := parseCodexBothWays(t, func() io.Reader { return strings.NewReader(input) })
		if calls := secretCalls(events); len(calls) != 0 {
			t.Fatalf("non-secret tools detected as request_secret: %+v", calls)
		}
		if len(events) != 3 || events[2].ToolName != "mcp__botbox_team__team_status" {
			t.Fatalf("unexpected events: %+v", events)
		}
	})

	for _, tc := range []struct{ name, line string }{
		{"missing server", started(`{"id":"item_1","type":"mcp_tool_call","tool":"request_secret","arguments":{}}`)},
		{"blank tool", started(`{"id":"item_1","type":"mcp_tool_call","server":"botbox_desktop","tool":"  ","arguments":{}}`)},
		{"missing id", completed(`{"type":"mcp_tool_call","server":"botbox_desktop","tool":"request_secret","arguments":{}}`)},
		{"server is not a string", started(`{"id":"item_1","type":"mcp_tool_call","server":7,"tool":"request_secret","arguments":{}}`)},
		{"result content is not a list", completed(`{"id":"item_1","type":"mcp_tool_call","server":"botbox_desktop","tool":"request_secret","arguments":{},"result":{"content":"x"},"status":"completed"}`)},
	} {
		t.Run("invalid record: "+tc.name, func(t *testing.T) {
			t.Parallel()
			// Dropping an unreadable MCP record could silently lose a secret
			// request, so the turn fails with the stream-format category (ADR-0004).
			_, err := engine.ParseCodexStream(context.Background(), strings.NewReader(tc.line+"\n"))
			if engine.TurnFailureCode(err) != engine.FailureStreamFormat {
				t.Fatalf("err = %v, want stream format failure", err)
			}
			if strings.Contains(err.Error(), "request_secret") {
				t.Fatalf("public error leaks record content: %v", err)
			}
		})
	}
}

func jsonString(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
