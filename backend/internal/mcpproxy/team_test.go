// SPDX-License-Identifier: AGPL-3.0-only

package mcpproxy_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/buildruns"
	"github.com/dunkeltech/botbox/backend/internal/groups"
	"github.com/dunkeltech/botbox/backend/internal/mcpproxy"
	"github.com/google/uuid"
)

// largest returns the longest JSON a schema allows. Every character is an
// escaped surrogate pair, the longest form that a client can send.
func largest(t *testing.T, name string, schema map[string]any) string {
	t.Helper()
	switch {
	case name == "turn_id":
		return `"` + uuid.NewString() + `"`
	case name == "commit_sha":
		return `"` + strings.Repeat("a", 64) + `"`
	case schema["enum"] != nil:
		return `"` + schema["enum"].([]any)[0].(string) + `"`
	}
	switch schema["type"] {
	case "integer":
		return "1073741824"
	case "string":
		limit, ok := schema["maxLength"].(float64)
		if !ok {
			t.Fatalf("%s has no maxLength, so its calls have no largest size", name)
		}
		return `"` + strings.Repeat(`\ud83d\ude00`, int(limit)) + `"`
	case "array":
		limit, ok := schema["maxItems"].(float64)
		if !ok {
			t.Fatalf("%s has no maxItems, so its calls have no largest size", name)
		}
		item := largest(t, name+" item", schema["items"].(map[string]any))
		return "[" + strings.TrimSuffix(strings.Repeat(item+",", int(limit)), ",") + "]"
	case "object":
		var fields []string
		for key, value := range schema["properties"].(map[string]any) {
			fields = append(fields, fmt.Sprintf("%q:%s", key, largest(t, key, value.(map[string]any))))
		}
		return "{" + strings.Join(fields, ",") + "}"
	}
	t.Fatalf("%s has an unknown type %v", name, schema["type"])
	return ""
}

func callTeam(name, arguments string) *httptest.ResponseRecorder {
	// Without a database, a call that passes the argument check answers that
	// the tool is unavailable.
	handler := mcpproxy.TeamHandler(groups.TeamTools{}, buildruns.Tools{}, uuid.New(), uuid.New())
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, arguments)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/team-mcp", strings.NewReader(body)))
	return rec
}

func TestTeamHandlerAcceptsTheLargestBuildToolCalls(t *testing.T) {
	t.Parallel()
	for _, tool := range (buildruns.Tools{}).Definitions() {
		t.Run(tool.Name, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			var schema map[string]any
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			arguments := largest(t, tool.Name, schema)
			rec := callTeam(tool.Name, arguments)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), buildruns.ErrToolUnavailable.Error()) {
				t.Fatalf("call with %d bytes = %d %s", len(arguments), rec.Code, rec.Body)
			}
		})
	}
}

func TestTeamHandlerBoundsRequests(t *testing.T) {
	t.Parallel()
	rec := callTeam(buildruns.ToolSubmitResult, `{"summary":"`+strings.Repeat("a", 2<<20)+`"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid team request body") {
		t.Errorf("oversized body = %d %.200s", rec.Code, rec.Body)
	}
	// The larger body limit is for build tools. Team tools keep their own.
	rec = callTeam(groups.TeamProgressTool, `{"turn_id":"`+uuid.NewString()+`","text":"`+strings.Repeat("a", 10000)+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), groups.ErrTeamToolArguments.Error()) {
		t.Errorf("oversized team call = %d %.200s", rec.Code, rec.Body)
	}
}
