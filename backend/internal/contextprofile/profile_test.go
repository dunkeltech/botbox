// SPDX-License-Identifier: AGPL-3.0-only

package contextprofile

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
)

func pngBase64(t *testing.T, width, height int) string {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return base64.StdEncoding.EncodeToString(out.Bytes())
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return body
}

type object = map[string]any
type list = []any

func TestAnalyzeAnthropicMessages(t *testing.T) {
	screenshot := pngBase64(t, 1000, 500)
	body := mustJSON(t, object{
		"model":  "claude-sonnet-4-5",
		"system": list{object{"type": "text", "text": "system-prompt", "cache_control": object{"type": "ephemeral"}}},
		"tools": list{
			object{"name": "Bash", "description": "run", "input_schema": object{"type": "object"}},
			object{"name": "mcp__botbox-computer__screenshot", "description": "a much longer description", "input_schema": object{"type": "object"}},
		},
		"messages": list{
			object{"role": "user", "content": "hello"},
			object{"role": "assistant", "content": list{
				object{"type": "thinking", "thinking": "think", "signature": "c2lnbmF0dXJl"},
				object{"type": "text", "text": "ok"},
				object{"type": "tool_use", "id": "toolu_1", "name": "mcp__botbox-computer__screenshot", "input": object{"a": 1}},
			}},
			object{"role": "user", "content": list{
				object{"type": "tool_result", "tool_use_id": "toolu_1", "content": list{
					object{"type": "text", "text": "done"},
					object{"type": "image", "source": object{"type": "base64", "media_type": "image/png", "data": screenshot}},
				}},
				object{"type": "tool_result", "tool_use_id": "toolu_missing", "content": "orphan"},
			}},
			object{"role": "assistant", "content": list{object{"type": "redacted_thinking", "data": "abcd"}}},
		},
	})
	p := Analyze("/v1/messages", body)

	if p.Protocol != ProtocolAnthropicMessages || p.MessageCount != 4 || p.ToolCount != 2 {
		t.Fatalf("protocol/messages/tools = %s/%d/%d", p.Protocol, p.MessageCount, p.ToolCount)
	}
	want := map[string]int64{
		CategorySystem:            int64(len("system-prompt")),
		CategoryUserMessages:      int64(len("hello")),
		CategoryAssistantMessages: int64(len("ok")),
		CategoryReasoning:         int64(len("think") + len("abcd")),
		CategoryToolCalls:         int64(len("mcp__botbox-computer__screenshot") + len(`{"a":1}`)),
		CategoryToolResults:       int64(len("done") + len("orphan")),
		CategoryImages:            int64(len(screenshot)),
	}
	for category, size := range want {
		if got := p.Categories[category]; got != size {
			t.Errorf("%s = %d, want %d", category, got, size)
		}
	}
	if p.Categories[CategoryToolDefinitions] <= 0 {
		t.Errorf("tool definitions not counted")
	}
	if p.Tools[0].Name != "mcp__botbox-computer__screenshot" || p.Tools[1].Name != "Bash" {
		t.Errorf("tools not sorted by size: %+v", p.Tools)
	}
	// 1000x500 fits Anthropic's limits: ceil(500000/750) = 667.
	if p.Images.Count != 1 || p.Images.EstimatedTokens != 667 || p.Images.Unestimated != 0 {
		t.Errorf("images = %+v", p.Images)
	}
	if len(p.ToolResults) != 2 {
		t.Fatalf("tool results = %+v", p.ToolResults)
	}
	screenshotResult := p.ToolResults[0]
	if screenshotResult.Name != "mcp__botbox-computer__screenshot" || screenshotResult.Count != 1 ||
		screenshotResult.Bytes != 4 || screenshotResult.Images != 1 || screenshotResult.ImageTokens != 667 {
		t.Errorf("screenshot result = %+v", screenshotResult)
	}
	if orphan := p.ToolResults[1]; orphan.Name != "" || orphan.Bytes != int64(len("orphan")) {
		t.Errorf("orphan result = %+v", orphan)
	}
}

func TestAnalyzeOpenAIChat(t *testing.T) {
	small := pngBase64(t, 64, 64)
	body := mustJSON(t, object{
		"model": "qwen3",
		"tools": list{object{"type": "function", "function": object{"name": "read", "parameters": object{"type": "object"}}}},
		"messages": list{
			object{"role": "system", "content": "sys"},
			object{"role": "developer", "content": list{object{"type": "text", "text": "dev"}}},
			object{"role": "user", "content": list{
				object{"type": "text", "text": "look"},
				object{"type": "image_url", "image_url": object{"url": "data:image/png;base64," + small, "detail": "low"}},
				object{"type": "image_url", "image_url": object{"url": "https://example.com/a.png"}},
			}},
			object{"role": "assistant", "content": nil, "reasoning_content": "why", "tool_calls": list{
				object{"id": "call_1", "type": "function", "function": object{"name": "read", "arguments": `{"path":"a"}`}},
			}},
			object{"role": "tool", "tool_call_id": "call_1", "content": "file"},
			object{"role": "assistant", "content": "answer"},
		},
	})
	p := Analyze("/v1/chat/completions", body)

	if p.Protocol != ProtocolOpenAIChat || p.MessageCount != 6 || p.ToolCount != 1 {
		t.Fatalf("protocol/messages/tools = %s/%d/%d", p.Protocol, p.MessageCount, p.ToolCount)
	}
	want := map[string]int64{
		CategorySystem:            6,
		CategoryUserMessages:      4,
		CategoryAssistantMessages: 6,
		CategoryReasoning:         3,
		CategoryToolCalls:         int64(len("read") + len(`{"path":"a"}`)),
		CategoryToolResults:       4,
	}
	for category, size := range want {
		if got := p.Categories[category]; got != size {
			t.Errorf("%s = %d, want %d", category, got, size)
		}
	}
	// Low detail costs the base of 85; the remote URL cannot be estimated.
	if p.Images.Count != 2 || p.Images.EstimatedTokens != 85 || p.Images.Unestimated != 1 {
		t.Errorf("images = %+v", p.Images)
	}
	if len(p.ToolResults) != 1 || p.ToolResults[0].Name != "read" {
		t.Errorf("tool results = %+v", p.ToolResults)
	}
}

func TestAnalyzeOpenAIResponses(t *testing.T) {
	body := mustJSON(t, object{
		"model":                "gpt-5-codex",
		"instructions":         "instr",
		"previous_response_id": "resp_1",
		"tools": list{
			object{"type": "function", "name": "shell", "parameters": object{"type": "object"}},
			object{"type": "web_search"},
		},
		"input": list{
			object{"type": "message", "role": "developer", "content": list{object{"type": "input_text", "text": "dev"}}},
			object{"role": "user", "content": "task"},
			object{"type": "reasoning", "summary": list{object{"type": "summary_text", "text": "sum"}}, "encrypted_content": "enc"},
			object{"type": "function_call", "call_id": "c1", "name": "shell", "arguments": `["ls"]`},
			object{"type": "function_call_output", "call_id": "c1", "output": "listing"},
			object{"type": "custom_tool_call", "call_id": "c2", "name": "apply_patch", "input": "patch"},
			object{"type": "custom_tool_call_output", "call_id": "c2", "output": "applied"},
			object{"type": "local_shell_call", "call_id": "c3", "action": object{"cmd": list{"pwd"}}},
			object{"type": "local_shell_call_output", "call_id": "c3", "output": "/"},
			object{"type": "message", "role": "assistant", "content": list{object{"type": "output_text", "text": "done"}}},
		},
	})
	p := Analyze("/v1/responses", body)

	if p.Protocol != ProtocolOpenAIResponses || p.MessageCount != 10 || p.ToolCount != 2 || !p.ProviderState {
		t.Fatalf("profile = %+v", p)
	}
	want := map[string]int64{
		CategorySystem:            int64(len("instr") + len("dev")),
		CategoryUserMessages:      4,
		CategoryAssistantMessages: 4,
		CategoryReasoning:         int64(len("sum") + len("enc")),
		CategoryToolCalls:         int64(len("shell") + len(`["ls"]`) + len("apply_patch") + len("patch") + len(`{"cmd":["pwd"]}`)),
		CategoryToolResults:       int64(len("listing") + len("applied") + len("/")),
	}
	for category, size := range want {
		if got := p.Categories[category]; got != size {
			t.Errorf("%s = %d, want %d", category, got, size)
		}
	}
	names := map[string]bool{}
	for _, result := range p.ToolResults {
		names[result.Name] = true
	}
	for _, name := range []string{"shell", "apply_patch", "local_shell"} {
		if !names[name] {
			t.Errorf("missing tool result %q in %+v", name, p.ToolResults)
		}
	}
	if p.Tools[1].Name != "web_search" && p.Tools[0].Name != "web_search" {
		t.Errorf("built-in tool not named by type: %+v", p.Tools)
	}
}

func TestAnalyzeGeminiAndCloudCode(t *testing.T) {
	screenshot := pngBase64(t, 1000, 1000)
	request := object{
		"cachedContent":     "cachedContents/1",
		"systemInstruction": object{"parts": list{object{"text": "sys"}}},
		"tools": list{
			object{"functionDeclarations": list{object{"name": "click", "parameters": object{"type": "object"}}}},
			object{"googleSearch": object{}},
		},
		"contents": list{
			object{"role": "user", "parts": list{object{"text": "hi"}, object{"inlineData": object{"mimeType": "image/png", "data": screenshot}}}},
			object{"role": "model", "parts": list{
				object{"text": "plan", "thought": true},
				object{"functionCall": object{"name": "click", "args": object{"x": 1}}, "thoughtSignature": "sig"},
			}},
			object{"role": "user", "parts": list{object{"functionResponse": object{"name": "click", "response": object{"ok": true}}}}},
			object{"role": "model", "parts": list{object{"text": "done"}, object{"thoughtSignature": "sig"}}},
		},
	}
	for _, tc := range []struct {
		path     string
		body     any
		protocol string
	}{
		{"/v1beta/models/gemini-2.5-pro:streamGenerateContent", request, ProtocolGemini},
		{"/v1internal:streamGenerateContent", object{"model": "gemini-2.5-pro", "project": "p", "request": request}, ProtocolCloudCode},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			p := Analyze(tc.path, mustJSON(t, tc.body))
			if p.Protocol != tc.protocol || p.MessageCount != 4 || p.ToolCount != 2 || !p.ProviderState {
				t.Fatalf("profile = %+v", p)
			}
			want := map[string]int64{
				CategorySystem:            3,
				CategoryUserMessages:      2,
				CategoryAssistantMessages: 4,
				CategoryReasoning:         4,
				CategoryToolCalls:         int64(len("click") + len(`{"x":1}`)),
				CategoryToolResults:       int64(len(`{"ok":true}`)),
			}
			for category, size := range want {
				if got := p.Categories[category]; got != size {
					t.Errorf("%s = %d, want %d", category, got, size)
				}
			}
			if p.Categories[CategoryOther] != 0 {
				t.Errorf("thought signature counted as other: %d", p.Categories[CategoryOther])
			}
			// 1000x1000 spans 2x2 tiles of 768 px at 258 tokens each.
			if p.Images.EstimatedTokens != 1032 {
				t.Errorf("image tokens = %d", p.Images.EstimatedTokens)
			}
			if len(p.ToolResults) != 1 || p.ToolResults[0].Name != "click" {
				t.Errorf("tool results = %+v", p.ToolResults)
			}
			names := []string{p.Tools[0].Name, p.Tools[1].Name}
			if !strings.Contains(strings.Join(names, ","), "google_search") {
				t.Errorf("built-in tool not named: %v", names)
			}
		})
	}
}

func TestAnalyzeRejectsUnusableBodies(t *testing.T) {
	deep := strings.Repeat("[", 20000) + strings.Repeat("]", 20000)
	for _, tc := range []struct {
		name string
		path string
		body string
	}{
		{"empty body", "/v1/messages", ""},
		{"invalid JSON", "/v1/messages", `{"messages":`},
		{"top-level array", "/v1/messages", `[]`},
		{"messages not an array", "/v1/messages", `{"messages":"x"}`},
		{"tools not an array", "/v1/messages", `{"messages":[],"tools":{}}`},
		{"chat without messages", "/v1/chat/completions", `{"model":"m"}`},
		{"responses with numeric input", "/v1/responses", `{"input":5}`},
		{"gemini without contents", "/v1beta/models/g:generateContent", `{"x":1}`},
		{"cloud code without request", "/v1internal:generateContent", `{"model":"g"}`},
		{"count_tokens is not a model call", "/v1/messages/count_tokens", `{"messages":[]}`},
		{"unknown path", "/v1/embeddings", `{"input":"x"}`},
		{"excessive nesting", "/v1/messages", `{"messages":` + deep + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Analyze(tc.path, []byte(tc.body))
			if p.Protocol != ProtocolUnknown || p.BodyBytes != int64(len(tc.body)) || len(p.Categories) != 0 || p.Version != Version {
				t.Fatalf("profile = %+v", p)
			}
		})
	}
}

func TestAnalyzeToleratesWrongElementTypes(t *testing.T) {
	body := `{"messages":[5,{"role":"user","content":7},{"role":"assistant","content":[3,{"type":"text","text":9}]},{"role":"robot","content":"x"}],"tools":[1]}`
	p := Analyze("/v1/messages", []byte(body))
	if p.Protocol != ProtocolAnthropicMessages || p.MessageCount != 4 || p.ToolCount != 1 {
		t.Fatalf("profile = %+v", p)
	}
	if p.Categories[CategoryOther] != 1 {
		t.Errorf("unknown role text not counted as other: %+v", p.Categories)
	}
}

// Profiles are stored and shown to chat members, so they must not carry
// prompt text, JSON keys or unvalidated names from the request.
func TestProfileContainsNoRequestText(t *testing.T) {
	// Spaces keep the canary from passing as a tool name.
	const canary = "CANARY sk-ant-api03 secret value"
	bodies := []struct {
		path string
		body any
	}{
		{"/v1/messages", object{
			"system":   canary,
			"metadata": object{"user_id": canary},
			"tools":    list{object{"name": canary + " with spaces", "description": canary, "input_schema": object{canary: object{}}}},
			"messages": list{
				object{"role": "user", "content": list{object{"type": "text", "text": canary}, object{"type": canary, "x": canary}}},
				object{"role": "assistant", "content": list{object{"type": "tool_use", "id": canary, "name": "bad name " + canary, "input": object{canary: canary}}}},
				object{"role": "user", "content": list{object{"type": "tool_result", "tool_use_id": canary, "content": canary}}},
			},
		}},
		{"/v1/chat/completions", object{
			"messages": list{
				object{"role": "user", "content": canary, "name": canary},
				object{"role": "assistant", "tool_calls": list{object{"id": canary, "function": object{"name": canary, "arguments": canary}}}},
				object{"role": "tool", "tool_call_id": canary, "content": canary},
			},
		}},
		{"/v1/responses", object{
			"instructions": canary,
			"input":        list{object{"type": "function_call_output", "call_id": canary, "output": canary}, object{"type": canary + "_call", "call_id": canary}},
		}},
		{"/v1beta/models/g:generateContent", object{
			"contents": list{object{"role": "user", "parts": list{object{"text": canary}, object{"functionResponse": object{"name": canary, "response": object{canary: canary}}}}}},
			"tools":    list{object{canary: object{}}},
		}},
	}
	for _, tc := range bodies {
		t.Run(tc.path, func(t *testing.T) {
			p := Analyze(tc.path, mustJSON(t, tc.body))
			if p.Protocol == ProtocolUnknown {
				t.Fatalf("fixture not parsed")
			}
			stored := mustJSON(t, p)
			if bytes.Contains(bytes.ToLower(stored), []byte("canary")) {
				t.Fatalf("profile leaks request text: %s", stored)
			}
		})
	}
}

func TestToolNameValidation(t *testing.T) {
	for name, want := range map[string]string{
		"Bash":                   "Bash",
		"mcp__srv__tool":         "mcp__srv__tool",
		"ns.tool:v1-beta":        "ns.tool:v1-beta",
		"":                       "",
		"has space":              "",
		"new\nline":              "",
		"ümlaut":                 "",
		strings.Repeat("a", 128): strings.Repeat("a", 128),
		strings.Repeat("a", 129): "",
		"quote\"":                "",
		"slash/name":             "",
	} {
		if got := toolName(name); got != want {
			t.Errorf("toolName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestToolListsAreCapped(t *testing.T) {
	tools := list{}
	messages := list{}
	calls := list{}
	results := list{}
	for i := range 100 {
		tools = append(tools, object{"name": fmt.Sprintf("tool_%03d", i), "input_schema": object{"type": "object"}})
	}
	for i := range 30 {
		id := fmt.Sprintf("call_%d", i)
		calls = append(calls, object{"type": "tool_use", "id": id, "name": fmt.Sprintf("tool_%03d", i), "input": object{}})
		results = append(results, object{"type": "tool_result", "tool_use_id": id, "content": strings.Repeat("x", i+1)})
	}
	messages = append(messages, object{"role": "assistant", "content": calls}, object{"role": "user", "content": results})
	p := Analyze("/v1/messages", mustJSON(t, object{"tools": tools, "messages": messages}))
	if p.ToolCount != 100 || len(p.Tools) != maxTools || p.ToolsOmitted != 36 {
		t.Errorf("tools = %d listed, %d omitted, %d total", len(p.Tools), p.ToolsOmitted, p.ToolCount)
	}
	if len(p.ToolResults) != maxToolResults || p.ToolResultsOmitted != 10 {
		t.Errorf("results = %d listed, %d omitted", len(p.ToolResults), p.ToolResultsOmitted)
	}
	if p.ToolResults[0].Name != "tool_029" {
		t.Errorf("largest result first, got %+v", p.ToolResults[0])
	}
}

func TestImageEstimates(t *testing.T) {
	for _, tc := range []struct {
		name   string
		got    int64
		expect int64
	}{
		{"anthropic within limits", anthropicImageTokens(1000, 500), 667},
		{"anthropic resized", anthropicImageTokens(3000, 2000), 1532},
		{"openai 1024 square", openAIImageTokens(1024, 1024, "high"), 765},
		{"openai tall", openAIImageTokens(2048, 4096, "auto"), 1105},
		{"openai low detail", openAIImageTokens(4000, 4000, "low"), 85},
		{"gemini small", geminiImageTokens(300, 384), 258},
		{"gemini tiled", geminiImageTokens(1000, 1000), 1032},
	} {
		if tc.got != tc.expect {
			t.Errorf("%s = %d, want %d", tc.name, tc.got, tc.expect)
		}
	}
}

func TestUnreadableImagesAreCountedWithoutEstimate(t *testing.T) {
	huge := pngBase64(t, maxImageEdge+1, 1)
	for name, data := range map[string]string{
		"not base64":      "!!!!",
		"not an image":    base64.StdEncoding.EncodeToString([]byte("plain text, not pixels")),
		"oversized edges": huge,
		"empty":           "",
	} {
		t.Run(name, func(t *testing.T) {
			body := mustJSON(t, object{"messages": list{object{"role": "user", "content": list{
				object{"type": "image", "source": object{"type": "base64", "media_type": "image/png", "data": data}},
			}}}})
			p := Analyze("/v1/messages", body)
			if p.Images.Count != 1 || p.Images.Unestimated != 1 || p.Images.EstimatedTokens != 0 {
				t.Fatalf("images = %+v", p.Images)
			}
		})
	}
}

func TestBreakdownMatchesReportedTotal(t *testing.T) {
	p := Profile{
		Categories: map[string]int64{CategorySystem: 4000, CategoryToolResults: 3000, CategoryUserMessages: 10, CategoryImages: 99999},
		Images:     Images{Count: 1, EstimatedTokens: 1000},
	}
	// Raw estimate: 1000 + 750 + 2.5 + 1000 image tokens = 2752.5.
	scale := NewScale(p, 5505, true)
	if !scale.Reported {
		t.Fatal("scale not reported")
	}
	rows := Breakdown(p, scale, 5505)
	var sum int64
	order := []string{}
	for _, row := range rows {
		sum += row.Tokens
		order = append(order, row.Category)
	}
	if sum != 5505 {
		t.Errorf("sum = %d, want 5505: %+v", sum, rows)
	}
	if strings.Join(order, ",") != "system,user_messages,tool_results,images" {
		t.Errorf("order = %v", order)
	}
	if rows[0].Tokens != 2000 || rows[3].Tokens != 2000 || rows[3].Bytes != 99999 {
		t.Errorf("rows = %+v", rows)
	}
	if got := scale.Bytes(400); got != 200 {
		t.Errorf("scaled bytes = %d", got)
	}
}

func TestBreakdownWithoutReportedUsage(t *testing.T) {
	p := Profile{Categories: map[string]int64{CategorySystem: 402}}
	for _, tc := range []struct {
		name     string
		reported int64
		known    bool
	}{
		{"unknown usage", 9000, false},
		{"zero report", 0, true},
		{"negative report", -5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scale := NewScale(p, tc.reported, tc.known)
			rows := Breakdown(p, scale, tc.reported)
			if scale.Reported || len(rows) != 1 || rows[0].Tokens != 101 {
				t.Fatalf("scale = %+v rows = %+v", scale, rows)
			}
		})
	}
	empty := Profile{Categories: map[string]int64{}}
	if scale := NewScale(empty, 500, true); scale.Reported || len(Breakdown(empty, scale, 500)) != 0 {
		t.Errorf("empty profile must not claim a reported breakdown")
	}
}

func TestContextWindow(t *testing.T) {
	for _, tc := range []struct {
		model    string
		extended bool
		tokens   int64
		ok       bool
	}{
		{"claude-sonnet-4-5-20250929", false, 200_000, true},
		{"claude-opus-4-1", true, 1_000_000, true},
		{"anthropic/claude-3.7-sonnet", false, 200_000, true},
		{"gpt-5-codex", false, 400_000, true},
		{"GPT-4o-mini", false, 128_000, true},
		{"gemini-2.5-pro", true, 1_048_576, true},
		{"qwen/qwen3-coder", false, 0, false},
		{"", false, 0, false},
	} {
		tokens, ok := ContextWindow(tc.model, tc.extended)
		if tokens != tc.tokens || ok != tc.ok {
			t.Errorf("ContextWindow(%q, %v) = %d, %v", tc.model, tc.extended, tokens, ok)
		}
	}
}
