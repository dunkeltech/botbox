// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/engine/enginetest"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
)

func readEngineFixture(t *testing.T, name string) string {
	t.Helper()
	root, err := os.OpenRoot("../engine/testdata")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Codex 0.170 runs MCP tools inside its `exec` code-mode tool. Before the
// Codex parser read mcp_tool_call items, request_secret returned "submitted"
// to the bot but no card appeared and the turn kept running. The streams
// were recorded from the pinned CLI and replay through the production
// stream adapter.
func TestCodexSecretRequestCreatesCardAndPausesTurn(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 500})
	owner, _ := h.completeSetup("codex-secret-owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "codex-secret")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	const origin = "https://gitea.example.org"
	must := func(t *testing.T, method, path string, body any, status int) apiResponse {
		t.Helper()
		r := h.request(method, path, body, owner.AccessToken, nil, true)
		if r.status != status {
			t.Fatalf("%s %s: status %d want %d: %s", method, path, r.status, status, r.body)
		}
		return r
	}
	must(t, http.MethodPost, base+"/gitea-instances", map[string]any{"name": "Company Gitea", "origin": origin}, http.StatusCreated)

	execFixture := readEngineFixture(t, "codex_mcp_exec.jsonl")
	const recordedArgs = `"reason":"Verify Gitea API access with gt api user."`
	if !strings.Contains(execFixture, recordedArgs) {
		t.Fatal("recorded fixture changed; update the derived cases")
	}
	for i, tc := range []struct {
		name     string
		stdout   string
		wantCard bool
	}{
		{"call wrapped in exec", execFixture, true},
		{"direct call", readEngineFixture(t, "codex_mcp_direct.jsonl"), true},
		// The script names request_secret but never calls it.
		{"exec script without the call", readEngineFixture(t, "codex_mcp_exec_no_call.jsonl"), false},
		// A JSON-encoded string is not an argument object; the agent's MCP
		// server rejects it, so the engine must not open a card either.
		{"arguments nested in a string", strings.ReplaceAll(execFixture,
			`"arguments":{"kind":"cli_egress","adapter_id":"gitea_api","target_origin":"https://gitea.example.org","env_placeholder_name":"GITEA_TOKEN",`+recordedArgs+`}`,
			`"arguments":"{\"kind\":\"cli_egress\",\"adapter_id\":\"gitea_api\",\"target_origin\":\"https://gitea.example.org\",\"env_placeholder_name\":\"GITEA_TOKEN\",\"reason\":\"x\"}"`), false},
		{"missing reason", strings.ReplaceAll(execFixture, recordedArgs, `"reason":""`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "arguments nested in a string" && tc.stdout == execFixture {
				t.Fatal("string-argument case did not rewrite the fixture")
			}
			r := must(t, http.MethodPost, base+"/bots", map[string]any{
				"name": "Rex", "avatarSeed": fmt.Sprintf("rex-codex-%d", i), "llmMode": "cli", "llmProvider": "codex", "llmModel": "fixture",
			}, http.StatusCreated)
			var bot apigen.Bot
			r.decode(t, &bot)
			botPath := base + "/bots/" + bot.Id.String()
			must(t, http.MethodPatch, botPath+"/egress", map[string]any{"policy": "allowlist", "allowedHosts": []string{"gitea.example.org"}, "expectedRevision": 0}, http.StatusOK)
			must(t, http.MethodPut, botPath+"/gitea-instances", map[string]any{"origins": []string{origin}}, http.StatusOK)
			r = must(t, http.MethodPost, botPath+"/dm", nil, http.StatusOK)
			var conv apigen.ChatConversation
			r.decode(t, &conv)
			messages := base + "/conversations/" + conv.Id.String() + "/messages"
			must(t, http.MethodPost, messages, map[string]any{"id": uuid.New(), "content": "Check Gitea API access"}, http.StatusAccepted)

			worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: enginetest.CLI{Name: "codex", Stdout: tc.stdout}.Run}
			drainTurns(t, worker, queue, 1)

			r = must(t, http.MethodGet, messages, nil, http.StatusOK)
			var history apigen.ChatHistory
			r.decode(t, &history)
			var cards []apigen.SecretRequestSummary
			replied := false
			for _, message := range history.Messages {
				if message.Kind == apigen.ChatMessageKindSecretRequest && message.SecretRequest != nil {
					cards = append(cards, *message.SecretRequest)
				}
				if message.SenderType == apigen.ChatMessageSenderTypeBot && strings.Contains(message.Content, "Please submit the token") {
					replied = true
				}
			}
			turns, err := h.queries.ListConversationTurns(t.Context(), db.ListConversationTurnsParams{WorkspaceID: pgUUID(ws), ConversationID: pgUUID(conv.Id)})
			if err != nil || len(turns) != 1 {
				t.Fatalf("turns = %+v, err = %v", turns, err)
			}
			if !tc.wantCard {
				if len(cards) != 0 || turns[0].Status != "completed" || !replied {
					t.Fatalf("unexpected card or unfinished turn: cards=%+v status=%s replied=%v", cards, turns[0].Status, replied)
				}
				return
			}
			if len(cards) != 1 {
				t.Fatalf("want one secret request card, got %+v in %s", cards, r.body)
			}
			card := cards[0]
			if card.Status != "pending" || card.AdapterId != "gitea_api" || card.TargetOrigin != origin+":443" ||
				card.Reason != "Verify Gitea API access with gt api user." || card.PlaceholderValue == nil {
				t.Fatalf("unexpected card: %+v", card)
			}
			// The turn pauses at the call, so the bot's later message is not
			// posted until a human answers the card.
			if turns[0].Status != "waiting_secret" || replied {
				t.Fatalf("turn did not pause: status=%s replied=%v", turns[0].Status, replied)
			}
		})
	}
}
