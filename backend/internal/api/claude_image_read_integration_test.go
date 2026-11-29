// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/engine/enginetest"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
)

// After a host approval, a Claude bot resumed, downloaded a photo and opened
// it with Read. Claude Code wrote the image twice into one 1.28 MB stream
// record, and the turn failed with engine.stream_format_invalid. The stream
// was recorded from the pinned CLI and replays through the production adapter.
// The agent's old 8 MiB output cap then stopped turns with about six reads.
func TestClaudeImageReadCompletesTurn(t *testing.T) {
	zr, err := gzip.NewReader(strings.NewReader(readEngineFixture(t, "claude_resume_image.jsonl.gz")))
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	const pngBase64Magic = "iVBORw0KGgo"
	if !bytes.Contains(fixture, []byte(pngBase64Magic)) {
		t.Fatal("recorded fixture no longer carries the image")
	}
	eightReads, err := enginetest.ClaudeImageReads(fixture, 8)
	if err != nil {
		t.Fatal(err)
	}
	// Records the decoder reads count against the 8 MiB turn budget. This
	// padding sits between the Read and the final reply.
	lines := bytes.SplitAfter(fixture, []byte("\n"))
	padding := strings.Repeat(`{"type":"fixture_padding","pad":"`+strings.Repeat("a", 64<<10)+`"}`+"\n", 130)
	overBudget := string(bytes.Join(lines[:10], nil)) + padding + string(bytes.Join(lines[10:], nil))

	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 500})
	owner, _ := h.completeSetup("claude-image-owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "claude-image")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	must := func(t *testing.T, method, path string, body any, status int) apiResponse {
		t.Helper()
		r := h.request(method, path, body, owner.AccessToken, nil, true)
		if r.status != status {
			t.Fatalf("%s %s: status %d want %d: %s", method, path, r.status, status, r.body)
		}
		return r
	}

	for i, tc := range []struct {
		name, stdout string
		wantStatus   string
		wantCode     string
	}{
		{"recorded image read", string(fixture), "completed", ""},
		// About 10 MB of stdout. Image bytes do not count against the budget.
		{"eight image reads", string(eightReads), "completed", ""},
		{"records over the turn budget", overBudget, "failed", engine.FailureOutputLimit},
		// A record cut off inside the image still fails closed.
		{"truncated image record", string(fixture[:bytes.Index(fixture, []byte(`"data":"`))+100_000]), "failed", engine.FailureStreamFormat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := must(t, http.MethodPost, base+"/bots", map[string]any{
				"name": "Nova", "avatarSeed": fmt.Sprintf("nova-image-%d", i), "llmMode": "cli", "llmProvider": "anthropic", "llmModel": "fixture",
			}, http.StatusCreated)
			var bot apigen.Bot
			r.decode(t, &bot)
			r = must(t, http.MethodPost, base+"/bots/"+bot.Id.String()+"/dm", nil, http.StatusOK)
			var conv apigen.ChatConversation
			r.decode(t, &conv)
			messages := base + "/conversations/" + conv.Id.String() + "/messages"
			must(t, http.MethodPost, messages, map[string]any{"id": uuid.New(), "content": "Save the header photo"}, http.StatusAccepted)

			worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: enginetest.CLI{Name: "claude", Stdout: tc.stdout}.Run}
			drainTurns(t, worker, queue, 1)

			turns, err := h.queries.ListConversationTurns(t.Context(), db.ListConversationTurnsParams{WorkspaceID: pgUUID(ws), ConversationID: pgUUID(conv.Id)})
			if err != nil || len(turns) != 1 {
				t.Fatalf("turns = %+v, err = %v", turns, err)
			}
			if turns[0].Status != tc.wantStatus || turns[0].ErrorCode != tc.wantCode {
				t.Fatalf("turn status=%s code=%q, want %s %q", turns[0].Status, turns[0].ErrorCode, tc.wantStatus, tc.wantCode)
			}

			r = must(t, http.MethodGet, messages, nil, http.StatusOK)
			if bytes.Contains(r.body, []byte(pngBase64Magic)) {
				t.Fatal("image bytes reached the chat history")
			}
			var history apigen.ChatHistory
			r.decode(t, &history)
			var read, replied bool
			for _, message := range history.Messages {
				read = read || message.Kind == apigen.ChatMessageKindTool && strings.HasPrefix(message.Content, "Read\n")
				replied = replied || message.SenderType == apigen.ChatMessageSenderTypeBot &&
					strings.Contains(message.Content, "Saved the photo as ~/downloads/hero/photo.png.")
			}
			if !read || replied != (tc.wantStatus == "completed") {
				t.Fatalf("read trace=%v final reply=%v in %s", read, replied, r.body)
			}
		})
	}
}
