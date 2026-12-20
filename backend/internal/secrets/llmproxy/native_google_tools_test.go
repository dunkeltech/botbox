// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/computermcp"
	"github.com/dunkeltech/botbox/backend/internal/guardrails"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

func TestNativeGoogleAllowsOnlyItsWorkSandboxTools(t *testing.T) {
	const declarations = `{"model":"gemini","request":{"contents":[{}],"tools":[
		{"functionDeclarations":[{"name":"run_command"},{"name":"mcp_botbox-computer_write_file"},{"name":"mcp_botbox-computer_knowledge_suggest"},{"name":"mcp_botbox-computer_knowledge_approve"},{"name":"mcp_botbox-computer_submit_step_result"},{"name":"mcp_botbox-computer_approve_run"},{"name":"mcp_other_write_file"},{"name":"call_mcp_tool"}]},
		{"googleSearch":{}}
	]}}`
	const approved = `{"functionCall":{"id":"fixture","name":"mcp_botbox-computer_write_file","args":{"path":"fixture.txt","content":"fixture","toolSummary":"Update the fixture"}}}`
	const wrappedApproved = `{"functionCall":{"id":"fixture","name":"call_mcp_tool","args":{"ServerName":"botbox-computer","ToolName":"write_file","Arguments":{"path":"fixture.txt","content":"fixture"}}}}`
	const suggest = `{"functionCall":{"id":"fixture","name":"mcp_botbox-computer_knowledge_suggest","args":{"title":"Mail","content":"Wait 15 s.","reason":"It failed.","toolSummary":"Share it"}}}`
	const build = `{"functionCall":{"id":"fixture","name":"mcp_botbox-computer_submit_step_result","args":{"turn_id":"7b0c3c1e-6a53-4a52-9d0e-0d2f4f6f0a11","summary":"Built it.","toolSummary":"Report"}}}`
	for _, tc := range []struct {
		name   string
		part   string
		status int
	}{
		{"work tool", approved, 200},
		{"wrapped work tool", wrappedApproved, 200},
		{"wrapped wrong server", strings.Replace(wrappedApproved, `"botbox-computer"`, `"other"`, 1), 502},
		{"wrapped unknown tool", strings.Replace(wrappedApproved, `"write_file"`, `"exec_shell"`, 1), 502},
		{"wrapped extra key", strings.Replace(wrappedApproved, `"ToolName":"write_file"`, `"ToolName":"write_file","Extra":true`, 1), 502},
		{"wrapped non-object args", strings.Replace(wrappedApproved, `{"path":"fixture.txt","content":"fixture"}`, `"bad"`, 1), 502},
		{"wrapped blocked argument", strings.Replace(wrappedApproved, `"content":"fixture"`, `"content":"private fixture"`, 1), 403},
		{"local shell", strings.Replace(approved, "mcp_botbox-computer_write_file", "run_command", 1), 502},
		{"other server", strings.Replace(approved, "mcp_botbox-computer_write_file", "mcp_other_write_file", 1), 502},
		{"extra bot identity", strings.Replace(approved, `"path":"fixture.txt"`, `"path":"fixture.txt","bot_id":"other"`, 1), 502},
		{"knowledge tool", suggest, 200},
		{"wrapped knowledge tool", strings.NewReplacer("write_file", "knowledge_search", `{"path":"fixture.txt","content":"fixture"}`, `{"query":"mail"}`).Replace(wrappedApproved), 200},
		{"approval by a bot", strings.Replace(suggest, "knowledge_suggest", "knowledge_approve", 1), 502},
		{"knowledge mode set by a bot", strings.Replace(suggest, `"reason"`, `"mode":"always","reason"`, 1), 502},
		{"blocked knowledge text", strings.Replace(suggest, "Wait 15 s.", "private fixture", 1), 403},
		{"build tool", build, 200},
		{"wrapped build tool", strings.NewReplacer("write_file", "ask_people", `{"path":"fixture.txt","content":"fixture"}`, `{"question":"Comma?"}`).Replace(wrappedApproved), 200},
		{"build approval by a bot", strings.Replace(build, "submit_step_result", "approve_run", 1), 502},
		{"build result for another bot", strings.Replace(build, `"summary"`, `"bot_id":"other","summary"`, 1), 502},
		{"blocked build text", strings.Replace(build, "Built it.", "private fixture", 1), 403},
		{"blocked argument", strings.Replace(approved, `"content":"fixture"`, `"content":"private fixture"`, 1), 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := guardrails.CompilePolicy(guardrails.Policy{Enabled: true}, []guardrails.CustomRule{{
				Slug: "fixture", Enabled: true, Direction: guardrails.DirectionOutput, MatchMode: guardrails.MatchModeKeywords,
				Pattern: "private fixture", Action: guardrails.ActionBlock,
			}}, nil)
			proxy := llmproxy.NewNativeGoogleProxy("fixture-bot", llmproxy.Options{
				NativeComputerTools: computermcp.ModelTools(),
				Guardrails: &fakeGuardrailEnforcer{outputFn: func(_ context.Context, _, _, _ string, body []byte) (llmproxy.GuardrailOutputDecision, error) {
					result, next, err := policy.EvaluateJSON(guardrails.DirectionOutput, body)
					return llmproxy.GuardrailOutputDecision{Action: result.Action, Body: next}, err
				}},
				Admit: func(context.Context, string, string, string) (func(llmproxy.Usage) error, error) {
					return func(llmproxy.Usage) error { return nil }, nil
				},
			})
			req := httptest.NewRequest(http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", strings.NewReader(declarations))
			req.Header.Set("Authorization", "Bearer fixture-native-login")
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			upstream := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				forwarded, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				data := string(forwarded)
				if !strings.Contains(data, "mcp_botbox-computer_write_file") || !strings.Contains(data, "knowledge_suggest") || strings.Contains(data, "knowledge_approve") || !strings.Contains(data, "submit_step_result") || strings.Contains(data, "approve_run") || !strings.Contains(data, "call_mcp_tool") ||
					strings.Contains(data, "run_command") ||
					strings.Contains(data, "mcp_other_write_file") || strings.Contains(data, "googleSearch") {
					t.Fatalf("unexpected tool roster: %s", data)
				}
				response := `data: {"response":{"candidates":[{"content":{"parts":[` + tc.part + `]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}}` + "\r\n\r\n"
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response)),
					Header: http.Header{"Content-Type": {"text/event-stream"}}}, nil
			})
			proxy.ServeInspected(res, req, "cloudcode-pa.googleapis.com", upstream)
			if res.Code != tc.status {
				t.Fatalf("tool response status = %d, want %d (%s)", res.Code, tc.status, res.Body.String())
			}
			if strings.Contains(res.Body.String(), "private fixture") || (tc.status >= 400 && strings.Contains(res.Body.String(), "functionCall")) {
				t.Fatal("denied tool response reached the CLI")
			}
		})
	}
}
