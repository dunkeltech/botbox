// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/computermcp"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/knowledge"
	"github.com/dunkeltech/botbox/backend/internal/mcpproxy"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/google/uuid"
)

type knowledgeHarness struct {
	*testHarness
	ws                                   uuid.UUID
	base, kb                             string
	owner, admin, member, outsider, view string
	stranger                             string
	atlas                                apigen.Bot
	group                                uuid.UUID
}

func newKnowledgeHarness(t *testing.T, opts ...harnessOpts) *knowledgeHarness {
	t.Helper()
	opt := harnessOpts{turnQueue: &fakeTurnQueue{}}
	if len(opts) > 0 {
		opt = opts[0]
	}
	h := newTestHarness(t, nil, opt)
	const pw = "CorrectHorse123!" // #nosec G101 -- synthetic fixture value
	owner, _ := h.completeSetup("k-owner@example.com", pw, "Olga", "Knowledge", "knowledge")
	k := &knowledgeHarness{testHarness: h, ws: owner.ActiveWorkspace.Id, owner: owner.AccessToken}
	k.base = "/api/workspaces/" + k.ws.String()
	k.kb = k.base + "/knowledge"
	admin, _ := h.inviteAndAcceptNewUser(k.owner, k.ws, "k-admin@example.com", "admin", "Adam", pw)
	member, _ := h.inviteAndAcceptNewUser(k.owner, k.ws, "k-member@example.com", "member", "Mara", pw)
	outsider, _ := h.inviteAndAcceptNewUser(k.owner, k.ws, "k-outsider@example.com", "member", "Otto", pw)
	viewer, _ := h.inviteAndAcceptNewUser(k.owner, k.ws, "k-viewer@example.com", "viewer", "Vera", pw)
	k.admin, k.member, k.outsider, k.view = admin.AccessToken, member.AccessToken, outsider.AccessToken, viewer.AccessToken
	var other apigen.WorkspaceSummary
	h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "k-other"}, k.owner, nil, true).decode(t, &other)
	stranger, _ := h.inviteAndAcceptNewUser(k.owner, other.Id, "k-stranger@example.com", "owner", "Sven", pw)
	k.stranger = stranger.AccessToken
	k.atlas = createPiBot(t, h, k.base, k.owner, "Atlas", "atlas-k")
	k.group = uuid.New()
	r := h.request(http.MethodPost, k.base+"/groups", newGroupBody(k.group, "ops", k.atlas.Id, []any{
		groupBot(k.atlas.Id, "lead"),
		map[string]any{"type": "user", "id": member.User.Id},
		map[string]any{"type": "user", "id": viewer.User.Id},
	}), k.owner, nil, true)
	if r.status != http.StatusCreated {
		t.Fatalf("create group = %d %s", r.status, r.body)
	}
	return k
}

func (k *knowledgeHarness) call(status int, method, path string, body any, token string, out any) {
	k.t.Helper()
	r := k.request(method, path, body, token, nil, method != http.MethodGet)
	if r.status != status {
		k.t.Fatalf("%s %s = %d %s, want %d", method, path, r.status, r.body, status)
	}
	if out != nil {
		r.decode(k.t, out)
	}
}

func (k *knowledgeHarness) wantCode(status int, code, method, path string, body any, token string) {
	k.t.Helper()
	r := k.request(method, path, body, token, nil, method != http.MethodGet)
	if r.status != status || memErrCode(k.t, r.body) != code {
		k.t.Errorf("%s %s = %d %s, want %d %s", method, path, r.status, r.body, status, code)
	}
}

// suggest runs knowledge_suggest in a fresh running turn of the chat.
func (k *knowledgeHarness) suggest(messages, token, args string) uuid.UUID {
	k.t.Helper()
	ctx := context.Background()
	if _, err := k.pool.Exec(ctx, `UPDATE bot_turns SET status = 'completed' WHERE bot_id = $1`, k.atlas.Id); err != nil {
		k.t.Fatal(err)
	}
	k.call(http.StatusAccepted, http.MethodPost, messages, map[string]any{"id": uuid.New(), "content": "@Atlas please help"}, token, nil)
	var turn uuid.UUID
	if err := k.pool.QueryRow(ctx, `UPDATE bot_turns SET status = 'running' WHERE bot_id = $1 AND status = 'queued' RETURNING id`, k.atlas.Id).Scan(&turn); err != nil {
		k.t.Fatalf("start turn: %v", err)
	}
	raw, err := (knowledge.Service{Pool: k.pool, Ring: k.keyRing}).Call(ctx, memory.ToolScope{WorkspaceID: k.ws, BotID: k.atlas.Id, TurnID: turn}, knowledge.ToolSuggest, json.RawMessage(args))
	if err != nil {
		k.t.Fatalf("suggest: %v", err)
	}
	var out struct {
		ID uuid.UUID `json:"suggestion_id"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		k.t.Fatal(err)
	}
	return out.ID
}

func TestKnowledgeEntriesAPI(t *testing.T) {
	k := newKnowledgeHarness(t)
	valid := map[string]any{"title": "Deploys", "content": "On `Tuesday`.", "mode": "on_demand", "tags": []string{"Deploy"}}
	with := func(changes map[string]any) map[string]any {
		out := map[string]any{}
		for key, value := range valid {
			out[key] = value
		}
		for key, value := range changes {
			out[key] = value
		}
		return out
	}
	for name, bad := range map[string]any{
		"empty":         map[string]any{},
		"blank title":   with(map[string]any{"title": " "}),
		"long title":    with(map[string]any{"title": strings.Repeat("t", 161)}),
		"long content":  with(map[string]any{"content": strings.Repeat("t", 4001)}),
		"unknown mode":  with(map[string]any{"mode": "sometimes"}),
		"wrong type":    with(map[string]any{"title": 7}),
		"unknown field": with(map[string]any{"authorId": uuid.New()}),
		"bad tag":       with(map[string]any{"tags": []string{"two words"}}),
		"huge body":     with(map[string]any{"content": strings.Repeat("t", 3<<20)}),
		"not an object": []int{1},
	} {
		if r := k.request(http.MethodPost, k.kb, bad, k.owner, nil, true); r.status != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, r.status, r.body)
		}
	}
	k.wantCode(http.StatusBadRequest, "knowledge.secret_rejected", http.MethodPost, k.kb, with(map[string]any{"content": "glpat-abcdef1234567890"}), k.owner)
	k.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, k.kb, valid, k.view)
	k.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, k.kb, with(map[string]any{"mode": "always"}), k.member)

	var created apigen.KnowledgeEntryDetail
	k.call(http.StatusCreated, http.MethodPost, k.kb, valid, k.member, &created)
	if created.Entry.Author.Name == nil || *created.Entry.Author.Name != "Mara" || !created.CanEdit || !created.CanDelete || created.Entry.Tags[0] != "deploy" || len(created.History) != 1 {
		t.Fatalf("created = %+v", created)
	}
	path := k.kb + "/" + created.Entry.Id.String()

	for name, tc := range map[string]struct {
		token     string
		edit, del bool
	}{"owner": {k.owner, true, true}, "admin": {k.admin, true, true}, "other member": {k.outsider, true, false}, "viewer": {k.view, false, false}} {
		var got apigen.KnowledgeEntryDetail
		k.call(http.StatusOK, http.MethodGet, path, nil, tc.token, &got)
		if got.CanEdit != tc.edit || got.CanDelete != tc.del || got.Content != "On `Tuesday`." {
			t.Errorf("%s: %+v", name, got)
		}
	}
	k.wantCode(http.StatusNotFound, "workspace.not_found", http.MethodGet, path, nil, k.stranger)
	k.wantCode(http.StatusBadRequest, "validation_error", http.MethodGet, k.kb+"/not-an-id", nil, k.owner)
	k.wantCode(http.StatusNotFound, "knowledge.not_found", http.MethodGet, k.kb+"/"+uuid.NewString(), nil, k.owner)

	k.wantCode(http.StatusConflict, "knowledge.version_conflict", http.MethodPatch, path, map[string]any{"content": "x"}, k.member)
	k.wantCode(http.StatusBadRequest, "validation_error", http.MethodPatch, path, map[string]any{"version": 1}, k.member)
	k.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPatch, path, map[string]any{"version": 1, "content": "x"}, k.view)
	var updated apigen.KnowledgeEntryDetail
	k.call(http.StatusOK, http.MethodPatch, path, map[string]any{"version": 1, "content": "On Thursday.", "mode": "always"}, k.admin, &updated)
	if updated.Entry.Version != 2 || updated.History[0].ChangedFields[0] != "content" || updated.History[0].ChangedFields[1] != "mode" {
		t.Fatalf("updated = %+v", updated)
	}
	k.wantCode(http.StatusConflict, "knowledge.version_conflict", http.MethodPatch, path, map[string]any{"version": 1, "content": "Late."}, k.owner)
	k.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPatch, path, map[string]any{"version": 2, "content": "x"}, k.member)
	long := map[string]any{"title": "Long", "content": strings.Repeat("w", 4000), "mode": "always"}
	var filler apigen.KnowledgeEntryDetail
	k.call(http.StatusCreated, http.MethodPost, k.kb, long, k.owner, &filler)
	k.wantCode(http.StatusConflict, "knowledge.always_budget_exceeded", http.MethodPost, k.kb, long, k.owner)
	k.call(http.StatusNoContent, http.MethodDelete, k.kb+"/"+filler.Entry.Id.String(), nil, k.owner, nil)

	var old apigen.KnowledgeRevisionDetail
	k.call(http.StatusOK, http.MethodGet, path+"/revisions/1", nil, k.view, &old)
	if old.Content != "On `Tuesday`." {
		t.Fatalf("revision = %+v", old)
	}
	k.wantCode(http.StatusBadRequest, "validation_error", http.MethodGet, path+"/revisions/zero", nil, k.view)
	k.wantCode(http.StatusNotFound, "knowledge.not_found", http.MethodGet, path+"/revisions/9", nil, k.view)
	k.wantCode(http.StatusNotFound, "workspace.not_found", http.MethodGet, path+"/revisions/1", nil, k.stranger)
	k.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, path+"/restore", map[string]any{"version": 2, "restoreVersion": 1}, k.member)
	k.call(http.StatusOK, http.MethodPost, path+"/restore", map[string]any{"version": 2, "restoreVersion": 1}, k.owner, &updated)
	if updated.Content != "On `Tuesday`." || updated.History[0].Action != "restored" {
		t.Fatalf("restored = %+v", updated)
	}

	k.call(http.StatusCreated, http.MethodPost, k.kb, map[string]any{"title": "House rules", "content": "Be kind.", "mode": "always"}, k.owner, nil)
	var list apigen.KnowledgeList
	k.call(http.StatusOK, http.MethodGet, k.kb+"?limit=1", nil, k.view, &list)
	if list.Summary.TotalCount != 2 || list.FilteredCount != 2 || len(list.Entries) != 1 || list.Entries[0].Title != "House rules" || list.Summary.BotPolicy != "suggest" {
		t.Fatalf("list = %+v", list)
	}
	for query, want := range map[string]int{"?q=tuesday": 1, "?tag=deploy": 1, "?author=people": 2, "?author=bots": 0, "?q=%25": 0, "?offset=2": 0} {
		k.call(http.StatusOK, http.MethodGet, k.kb+query, nil, k.view, &list)
		if len(list.Entries) != want {
			t.Errorf("%s returned %d entries, want %d", query, len(list.Entries), want)
		}
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=x", "?offset=-1", "?author=robots", "?tag=two%20words", "?q=" + strings.Repeat("q", 201)} {
		k.wantCode(http.StatusBadRequest, "validation_error", http.MethodGet, k.kb+query, nil, k.owner)
	}

	for _, token := range []string{k.member, k.view} {
		k.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPut, k.kb+"/policy", map[string]any{"botPolicy": "add_new"}, token)
	}
	k.wantCode(http.StatusBadRequest, "validation_error", http.MethodPut, k.kb+"/policy", map[string]any{"botPolicy": "all"}, k.owner)
	k.call(http.StatusNoContent, http.MethodPut, k.kb+"/policy", map[string]any{"botPolicy": "add_new"}, k.admin, nil)

	k.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodDelete, path, nil, k.outsider)
	k.call(http.StatusNoContent, http.MethodDelete, path, nil, k.member, nil)
	k.wantCode(http.StatusNotFound, "knowledge.not_found", http.MethodDelete, path, nil, k.owner)
}

func TestKnowledgeSuggestionsAPI(t *testing.T) {
	k := newKnowledgeHarness(t)
	var dm apigen.ChatConversation
	k.call(http.StatusOK, http.MethodPost, k.base+"/bots/"+k.atlas.Id.String()+"/dm", nil, k.member, &dm)
	dmMessages := k.base + "/conversations/" + dm.Id.String() + "/messages"
	groupMessages := k.base + "/groups/" + k.group.String() + "/messages"

	private := k.suggest(dmMessages, k.member, `{"title":"Private","content":"From the direct message.","reason":"You said so."}`)
	shared := k.suggest(groupMessages, k.owner, `{"title":"Shared","content":"From the group.","reason":"It failed today."}`)
	titles := func(token, query string) string {
		t.Helper()
		var got apigen.KnowledgeSuggestionList
		k.call(http.StatusOK, http.MethodGet, k.kb+"/suggestions"+query, nil, token, &got)
		out := []string{}
		for _, item := range got.Suggestions {
			out = append(out, item.Title)
		}
		return strings.Join(out, ",")
	}
	for name, tc := range map[string]struct {
		token, want string
		open        int64
	}{
		"owner": {k.owner, "Shared", 1}, "admin": {k.admin, "Shared", 1}, "member": {k.member, "Shared,Private", 2},
		"viewer": {k.view, "Shared", 0}, "member outside": {k.outsider, "", 0},
	} {
		if got := titles(tc.token, ""); got != tc.want {
			t.Errorf("%s sees %q, want %q", name, got, tc.want)
		}
		var list apigen.KnowledgeList
		k.call(http.StatusOK, http.MethodGet, k.kb, nil, tc.token, &list)
		if list.Summary.OpenSuggestions != tc.open {
			t.Errorf("%s: %d open suggestions, want %d", name, list.Summary.OpenSuggestions, tc.open)
		}
	}
	k.wantCode(http.StatusBadRequest, "validation_error", http.MethodGet, k.kb+"/suggestions?status=open", nil, k.owner)
	k.wantCode(http.StatusNotFound, "workspace.not_found", http.MethodGet, k.kb+"/suggestions", nil, k.stranger)

	privatePath, sharedPath := k.kb+"/suggestions/"+private.String(), k.kb+"/suggestions/"+shared.String()
	for _, action := range []string{"/approve", "/decline", "/undo"} {
		k.wantCode(http.StatusNotFound, "knowledge.not_found", http.MethodPost, privatePath+action, nil, k.owner)
		k.wantCode(http.StatusNotFound, "knowledge.not_found", http.MethodPost, privatePath+action, nil, k.admin)
		k.wantCode(http.StatusNotFound, "knowledge.not_found", http.MethodPost, sharedPath+action, nil, k.outsider)
		k.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, sharedPath+action, nil, k.view)
		k.wantCode(http.StatusNotFound, "workspace.not_found", http.MethodPost, sharedPath+action, nil, k.stranger)
		k.wantCode(http.StatusBadRequest, "validation_error", http.MethodPost, k.kb+"/suggestions/x"+action, nil, k.owner)
	}
	k.wantCode(http.StatusBadRequest, "validation_error", http.MethodPost, sharedPath+"/approve", map[string]any{"mode": "always"}, k.owner)
	k.wantCode(http.StatusBadRequest, "validation_error", http.MethodPost, sharedPath+"/approve", map[string]any{"title": ""}, k.owner)

	var done apigen.KnowledgeSuggestion
	k.call(http.StatusOK, http.MethodPost, sharedPath+"/approve", map[string]any{"title": "Shared by all"}, k.member, &done)
	if done.Status != "approved" || done.Entry == nil || done.Entry.Title != "Shared by all" || done.DecidedBy == nil || *done.DecidedBy.Name != "Mara" || done.PublishedByPolicy || !done.IsNew {
		t.Fatalf("approved = %+v", done)
	}
	k.wantCode(http.StatusConflict, "knowledge.already_decided", http.MethodPost, sharedPath+"/decline", nil, k.owner)
	if titles(k.owner, "?status=approved") != "Shared by all" || titles(k.owner, "") != "" {
		t.Fatal("status filter")
	}
	var undone apigen.KnowledgeSuggestion
	k.call(http.StatusOK, http.MethodPost, sharedPath+"/undo", nil, k.owner, &undone)
	if undone.Status != "pending" || undone.Entry != nil || undone.DecidedBy != nil {
		t.Fatalf("undone = %+v", undone)
	}
	k.call(http.StatusOK, http.MethodPost, privatePath+"/decline", nil, k.member, nil)

	// Names come from the workspace. A deleted bot and its suggestions are gone,
	// but the entry keeps the ID of its author.
	k.call(http.StatusOK, http.MethodPost, sharedPath+"/approve", nil, k.owner, &done)
	k.call(http.StatusNoContent, http.MethodDelete, k.base+"/bots/"+k.atlas.Id.String(), nil, k.owner, nil)
	var detail apigen.KnowledgeEntryDetail
	k.call(http.StatusOK, http.MethodGet, k.kb+"/"+done.Entry.Id.String(), nil, k.view, &detail)
	if detail.Entry.Author.Id != k.atlas.Id || detail.Entry.Author.Name != nil || detail.Entry.Author.Type != "bot" {
		t.Fatalf("author of a deleted bot = %+v", detail.Entry.Author)
	}
	if strings.Contains(k.logs.String(), "From the direct message.") {
		t.Fatal("suggestion text in the logs")
	}
}

// nativeComputer stands in for the work sandbox. Knowledge tools never reach it.
type nativeComputer struct{ computermcp.Backend }

// A fact travels from one bot to another through the same MCP endpoint that the
// CLIs use, and only after a person has approved it.
func TestKnowledgeReachesOtherBotsAfterApproval(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("flow@example.com", "CorrectHorse123!", "Olga", "Flow", "flow")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-flow")
	mia := createPiBot(t, h, base, owner.AccessToken, "Mia", "mia-flow")
	group := uuid.New()
	if r := h.request(http.MethodPost, base+"/groups", newGroupBody(group, "ops", atlas.Id, []any{groupBot(atlas.Id, "lead"), groupBot(mia.Id, "ops")}), owner.AccessToken, nil, true); r.status != http.StatusCreated {
		t.Fatalf("create group = %d %s", r.status, r.body)
	}
	messages := base + "/groups/" + group.String() + "/messages"

	// tool calls one knowledge tool like a CLI does, as the bot of the session.
	tool := func(session engine.Session, name string, args map[string]any) (string, bool) {
		t.Helper()
		args["turn_id"] = session.TurnID
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		mcpproxy.MemoryHandler(memory.Service{Pool: h.pool, Ring: h.keyRing}, knowledge.Service{Pool: h.pool, Ring: h.keyRing}, ws, session.BotID).
			ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/memory-mcp", bytes.NewReader(body)))
		var resp struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Result.Content) != 1 {
			t.Fatalf("tool response %s: %v", rec.Body, err)
		}
		return resp.Result.Content[0].Text, resp.Result.IsError
	}
	run := func(text, reply string, act func(engine.Session)) engine.Session {
		t.Helper()
		var seen engine.Session
		worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Execute: func(_ context.Context, session engine.Session, emit func(engine.Event) error) error {
			seen = session
			act(session)
			return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: reply})
		}}
		if r := h.request(http.MethodPost, messages, map[string]any{"id": uuid.New(), "content": text}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
			t.Fatalf("send = %d %s", r.status, r.body)
		}
		if err := worker.Process(t.Context(), queue.jobs[len(queue.jobs)-1]); err != nil {
			t.Fatal(err)
		}
		return seen
	}
	history := func() []apigen.ChatMessage {
		t.Helper()
		var out apigen.ChatHistory
		h.request(http.MethodGet, messages, nil, owner.AccessToken, nil, false).decode(t, &out)
		return out.Messages
	}
	card := func() *apigen.ChatMessage {
		t.Helper()
		for _, m := range history() {
			if m.Kind == apigen.ChatMessageKindKnowledgeSuggestion {
				return &m
			}
		}
		t.Fatal("no suggestion card in the chat")
		return nil
	}
	search := func(session engine.Session) string {
		t.Helper()
		out, failed := tool(session, "knowledge_search", map[string]any{"query": "throttle"})
		if failed {
			t.Fatalf("search failed: %s", out)
		}
		return out
	}

	session := run("@Atlas what did you learn?", "I suggested it.", func(s engine.Session) {
		out, failed := tool(s, "mcp__botbox-memory__knowledge_suggest", map[string]any{"title": "Mail servers that throttle us", "content": "Wait quinze seconds.", "reason": "The job failed."})
		if failed || !strings.Contains(out, `"status":"pending"`) {
			t.Fatalf("suggest = %s", out)
		}
		if out, failed = tool(s, "knowledge_approve", map[string]any{}); !failed {
			t.Fatalf("a bot approved its own suggestion: %s", out)
		}
	})
	if !strings.Contains(session.KnowledgePrompt, "knowledge_suggest") || !strings.Contains(session.KnowledgePrompt, session.TurnID.String()) {
		t.Fatalf("knowledge prompt = %q", session.KnowledgePrompt)
	}

	pending := card()
	if pending.KnowledgeSuggestion == nil || pending.KnowledgeSuggestion.Status != "pending" || !pending.KnowledgeSuggestion.CanDecide || *pending.SenderBotId != atlas.Id {
		t.Fatalf("card = %+v", pending)
	}
	session = run("@Mia do you know why mail fails?", "No idea.", func(s engine.Session) {
		if out := search(s); strings.Contains(out, "throttle") {
			t.Fatalf("pending suggestion found: %s", out)
		}
	})
	if brief := session.Preface + session.KnowledgePrompt; strings.Contains(brief, "quinze") || strings.Contains(brief, "Mail servers") {
		t.Fatal("pending suggestion reached another bot through its prompt")
	}

	path := base + "/knowledge/suggestions/" + pending.KnowledgeSuggestion.Id.String()
	if r := h.request(http.MethodPost, path+"/approve", nil, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("approve = %d %s", r.status, r.body)
	}
	approved := card().KnowledgeSuggestion
	if approved.Status != "approved" || approved.Entry == nil {
		t.Fatalf("card after approval = %+v", approved)
	}
	run("@Mia and now?", "Wait 15 seconds.", func(s engine.Session) {
		out := search(s)
		var found struct {
			Entries []struct {
				ID string `json:"entry_id"`
			} `json:"entries"`
		}
		if err := json.Unmarshal([]byte(out), &found); err != nil || len(found.Entries) != 1 {
			t.Fatalf("approved entry not found: %s", out)
		}
		if text, failed := tool(s, "knowledge_read", map[string]any{"entry_id": found.Entries[0].ID}); failed || !strings.Contains(text, "quinze") {
			t.Fatalf("read = %s", text)
		}
	})
	all := history()
	last := all[len(all)-1]
	if last.KnowledgeReads == nil || len(*last.KnowledgeReads) != 1 || (*last.KnowledgeReads)[0].Title != "Mail servers that throttle us" {
		t.Fatalf("reply does not name what the bot has read: %+v", last)
	}
	for _, m := range all[:len(all)-1] {
		if m.KnowledgeReads != nil {
			t.Fatalf("reads shown on a foreign message: %+v", m)
		}
	}

	// Without the entry, the chat keeps neither its title nor its text.
	if r := h.request(http.MethodDelete, base+"/knowledge/"+approved.Entry.Id.String(), nil, owner.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d %s", r.status, r.body)
	}
	if card().KnowledgeSuggestion != nil {
		t.Fatal("card still shows a deleted entry")
	}
	if r := h.request(http.MethodGet, messages, nil, owner.AccessToken, nil, false); strings.Contains(string(r.body), "Mail servers") || strings.Contains(string(r.body), "quinze") {
		t.Fatal("chat history still contains the deleted text")
	}

	// agy with Google sign-in has no egress MCP endpoint. Its session with the
	// work computer carries the same tools and is bound to the running turn.
	if r := h.request(http.MethodPost, base+"/knowledge", map[string]any{"title": "House rules", "content": "Be kind.", "mode": "always"}, owner.AccessToken, nil, true); r.status != http.StatusCreated {
		t.Fatalf("create = %d %s", r.status, r.body)
	}
	if _, err := h.pool.Exec(t.Context(), `UPDATE bots SET llm_provider = $2 WHERE id = $1`, mia.Id, bots.AgyACPProvider); err != nil {
		t.Fatal(err)
	}
	native := func(s engine.Session, name, args string) (string, bool) {
		t.Helper()
		computer := computermcp.NewSession(nativeComputer{}, "work-sandbox", func(context.Context) error { return nil })
		computer.SetKnowledgeTool(s.KnowledgeTool)
		result, err := computer.Call(t.Context(), name, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw), computermcp.Failed(result)
	}
	session = run("@Mia remember this for everyone", "Suggested.", func(s engine.Session) {
		if out, failed := native(s, "knowledge_suggest", `{"title":"Parking","content":"Use the back yard."}`); !failed {
			t.Fatalf("suggestion without a reason = %s", out)
		}
		if out, failed := native(s, "knowledge_suggest", `{"title":"Parking","content":"Use the back yard.","reason":"Olga said so."}`); failed || !strings.Contains(out, "pending") {
			t.Fatalf("native suggestion = %s", out)
		}
		if out, failed := native(s, "knowledge_search", `{"query":"kind"}`); failed || !strings.Contains(out, "House rules") {
			t.Fatalf("native search = %s", out)
		}
		if out, failed := native(s, "knowledge_search", `{"turn_id":"`+uuid.NewString()+`"}`); !failed {
			t.Fatalf("call for another turn = %s", out)
		}
	})
	if !strings.Contains(session.KnowledgePrompt, "Be kind.") || !strings.Contains(session.KnowledgePrompt, "server botbox-computer") || strings.Contains(session.KnowledgePrompt, session.TurnID.String()) {
		t.Fatalf("native ACP prompt = %q", session.KnowledgePrompt)
	}
	if out, failed := native(session, "knowledge_search", `{}`); !failed || !strings.Contains(out, "active bot turn") {
		t.Fatalf("call after the turn has ended = %s", out)
	}
	if list := history(); list[len(list)-2].KnowledgeSuggestion == nil || list[len(list)-2].KnowledgeSuggestion.Title != "Parking" {
		t.Fatalf("native suggestion has no card: %+v", list[len(list)-2])
	}
}
