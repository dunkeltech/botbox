// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/budgets"
	"github.com/dunkeltech/botbox/backend/internal/contextprofile"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// contextCanary must never appear in a context usage response.
const contextCanary = "context-canary-prompt-text"

func contextFixtureBody(tools bool) string {
	body := map[string]any{
		"model":  "openrouter/fixture",
		"system": "system " + contextCanary,
		"messages": []any{
			map[string]any{"role": "user", "content": "question " + contextCanary},
			map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{"cmd": contextCanary}}}},
			map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "output " + contextCanary}}},
		},
	}
	if tools {
		body["tools"] = []any{map[string]any{"name": "Bash", "description": contextCanary, "input_schema": map[string]any{"type": "object"}}}
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

type contextSeed struct {
	h  *testHarness
	ws uuid.UUID
	at time.Time
}

// add stores a profiled request with settled usage, as the egress worker
// would. A nil known leaves the request in flight. Explicit timestamps keep
// the timeline order deterministic.
func (s *contextSeed) add(t *testing.T, bot, turn uuid.UUID, tools bool, input int64, known *bool) uuid.UUID {
	t.Helper()
	ctx := t.Context()
	request := uuid.New()
	s.at = s.at.Add(time.Second)
	if err := s.h.queries.RecordTurnUsage(ctx, db.RecordTurnUsageParams{
		WorkspaceID: pgUUID(s.ws), BotID: pgUUID(bot), TurnID: pgUUID(turn), RequestID: pgUUID(request),
		Source: "proxy_meter", Provider: "openrouter", Model: "openrouter/fixture", BillingKind: "metered",
		CreatedAt: pgtype.Timestamptz{Time: s.at, Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	if known != nil {
		if _, err := s.h.queries.SettleProxyUsage(ctx, db.SettleProxyUsageParams{
			WorkspaceID: pgUUID(s.ws), RequestID: pgUUID(request), InputTokens: input, OutputTokens: 7,
			CacheTokens: input / 2, CacheWriteTokens: input / 4, UsageKnown: pgtype.Bool{Bool: *known, Valid: true},
		}); err != nil {
			t.Fatal(err)
		}
	}
	profile := contextprofile.Analyze("/v1/messages", []byte(contextFixtureBody(tools)))
	raw, _ := json.Marshal(profile)
	if err := s.h.queries.InsertModelRequestContext(ctx, db.InsertModelRequestContextParams{
		WorkspaceID: pgUUID(s.ws), RequestID: pgUUID(request), BotID: pgUUID(bot), TurnID: pgUUID(turn),
		Protocol: profile.Protocol, Model: "openrouter/fixture", MessageCount: int32(profile.MessageCount), //nolint:gosec // fixture size
		ToolCount: int32(profile.ToolCount), Profile: raw, //nolint:gosec // fixture size
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.h.pool.Exec(ctx, "UPDATE model_request_contexts SET created_at=$3 WHERE workspace_id=$1 AND request_id=$2", s.ws, request, s.at); err != nil {
		t.Fatal(err)
	}
	return request
}

func contextPath(base string, chat, bot uuid.UUID) string {
	return base + "/conversations/" + chat.String() + "/bots/" + bot.String() + "/context-usage"
}

func TestContextUsageAccessAndBreakdown(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-context")
	nova := createPiBot(t, h, base, member.AccessToken, "Nova", "nova-context")
	otherBot := createPiBot(t, h, base, owner.AccessToken, "Other", "other-context")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Shared", lead: atlas.Id, turnLimit: 20,
		members: []any{groupBot(atlas.Id, "lead"), groupBot(nova.Id, "peer"), groupUser(admin.User.Id, ""), groupUser(member.User.Id, ""), groupUser(viewer.User.Id, "")},
	})
	otherGroup := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Private group", lead: atlas.Id, turnLimit: 20, members: []any{groupBot(atlas.Id, "lead")},
	})
	var otherWS apigen.WorkspaceSummary
	h.request(http.MethodPost, "/api/workspaces", map[string]string{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true).decode(t, &otherWS)
	var dm apigen.ChatConversation
	h.request(http.MethodPost, base+"/bots/"+atlas.Id.String()+"/dm", nil, owner.AccessToken, nil, true).decode(t, &dm)

	postGroup(t, h, base, owner.AccessToken, group.Id, "@Atlas first")
	postGroup(t, h, base, owner.AccessToken, group.Id, "@Atlas second")
	postGroup(t, h, base, owner.AccessToken, otherGroup.Id, "@Atlas elsewhere")
	if r := h.request(http.MethodPost, base+"/conversations/"+dm.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "dm"}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("dm post=%d", r.status)
	}
	if len(queue.jobs) != 4 {
		t.Fatalf("queued turns=%d", len(queue.jobs))
	}
	firstTurn, secondTurn, otherGroupTurn, dmTurn := queue.jobs[0].TurnID, queue.jobs[1].TurnID, queue.jobs[2].TurnID, queue.jobs[3].TurnID

	known, unknown := true, false
	seed := &contextSeed{h: h, ws: ws, at: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	seed.add(t, atlas.Id, firstTurn, true, 1000, &known)
	main := seed.add(t, atlas.Id, secondTurn, true, 4000, &known)
	sideCall := seed.add(t, atlas.Id, secondTurn, false, 300, &known)
	inFlight := seed.add(t, atlas.Id, secondTurn, false, 0, nil)
	failed := seed.add(t, atlas.Id, secondTurn, false, 0, &unknown)
	otherGroupRequest := seed.add(t, atlas.Id, otherGroupTurn, true, 10, &known)
	dmRequest := seed.add(t, atlas.Id, dmTurn, true, 20, &known)
	sections, _ := json.Marshal(contextprofile.PromptSections{Version: contextprofile.Version, Resumed: true, Sections: []contextprofile.SectionSize{
		{Key: contextprofile.SectionIdentity, Bytes: 400}, {Key: contextprofile.SectionGroupMessages, Bytes: 800},
		{Key: "unexpected_" + contextCanary, Bytes: 5}, {Key: contextprofile.SectionMessage, Bytes: -1},
	}})
	if err := h.queries.SetBotTurnPromptSections(t.Context(), db.SetBotTurnPromptSectionsParams{WorkspaceID: pgUUID(ws), ID: pgUUID(secondTurn), PromptSections: sections}); err != nil {
		t.Fatal(err)
	}

	// A thread reply starts a separate CLI session with its own timeline.
	history := groupHistory(t, h, base, owner.AccessToken, group.Id)
	root := history.Messages[0].Id
	var reply, threadTurn uuid.UUID
	if err := h.pool.QueryRow(t.Context(), `INSERT INTO messages(workspace_id, conversation_id, sender_type, sender_user_id, content, thread_root_id)
		VALUES ($1, $2, 'user', $3, 'thread reply', $4) RETURNING id`, ws, group.Id, owner.User.Id, root).Scan(&reply); err != nil {
		t.Fatal(err)
	}
	if err := h.pool.QueryRow(t.Context(), `INSERT INTO bot_turns(workspace_id, bot_id, conversation_id, message_id, status)
		VALUES ($1, $2, $3, $4, 'completed') RETURNING id`, ws, atlas.Id, group.Id, reply).Scan(&threadTurn); err != nil {
		t.Fatal(err)
	}
	threadRequest := seed.add(t, atlas.Id, threadTurn, true, 50, &known)
	var otherRoot uuid.UUID
	if err := h.pool.QueryRow(t.Context(), "SELECT id FROM messages WHERE conversation_id=$1 LIMIT 1", otherGroup.Id).Scan(&otherRoot); err != nil {
		t.Fatal(err)
	}

	groupPath := contextPath(base, group.Id, atlas.Id)
	for _, tc := range []struct {
		name, path, token string
		status            int
	}{
		{"unauthenticated", groupPath, "", http.StatusUnauthorized},
		{"viewer in group", groupPath, viewer.AccessToken, http.StatusOK},
		{"member sees a bot it does not own", groupPath, member.AccessToken, http.StatusOK},
		{"admin outside group", contextPath(base, otherGroup.Id, atlas.Id), admin.AccessToken, http.StatusNotFound},
		{"admin outside DM", contextPath(base, dm.Id, atlas.Id), admin.AccessToken, http.StatusNotFound},
		{"different workspace", "/api/workspaces/" + otherWS.Id.String() + "/conversations/" + group.Id.String() + "/bots/" + atlas.Id.String() + "/context-usage", owner.AccessToken, http.StatusNotFound},
		{"bot outside group", contextPath(base, group.Id, otherBot.Id), owner.AccessToken, http.StatusNotFound},
		{"wrong DM bot", contextPath(base, dm.Id, nova.Id), owner.AccessToken, http.StatusNotFound},
		{"unknown chat", contextPath(base, uuid.New(), atlas.Id), owner.AccessToken, http.StatusNotFound},
		{"invalid chat", base + "/conversations/invalid/bots/" + atlas.Id.String() + "/context-usage", owner.AccessToken, http.StatusBadRequest},
		{"invalid bot", base + "/conversations/" + group.Id.String() + "/bots/invalid/context-usage", owner.AccessToken, http.StatusBadRequest},
		{"invalid thread", groupPath + "?threadRootId=invalid", owner.AccessToken, http.StatusBadRequest},
		{"nil request", groupPath + "?requestId=" + uuid.Nil.String(), owner.AccessToken, http.StatusBadRequest},
		{"thread from another chat", groupPath + "?threadRootId=" + otherRoot.String(), owner.AccessToken, http.StatusNotFound},
		{"thread reply is not a root", groupPath + "?threadRootId=" + reply.String(), owner.AccessToken, http.StatusNotFound},
		{"request from another group", groupPath + "?requestId=" + otherGroupRequest.String(), owner.AccessToken, http.StatusNotFound},
		{"request from the DM", groupPath + "?requestId=" + dmRequest.String(), owner.AccessToken, http.StatusNotFound},
		{"thread request in main chat", groupPath + "?requestId=" + threadRequest.String(), owner.AccessToken, http.StatusNotFound},
		{"main request in thread", groupPath + "?threadRootId=" + root.String() + "&requestId=" + main.String(), owner.AccessToken, http.StatusNotFound},
		{"request of another bot", contextPath(base, group.Id, nova.Id) + "?requestId=" + main.String(), owner.AccessToken, http.StatusNotFound},
		{"DM participant", contextPath(base, dm.Id, atlas.Id), owner.AccessToken, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if r := h.request(http.MethodGet, tc.path, nil, tc.token, nil, false); r.status != tc.status {
				t.Errorf("status=%d, want %d: %s", r.status, tc.status, r.body)
			}
		})
	}

	r := h.request(http.MethodGet, groupPath, nil, viewer.AccessToken, nil, false)
	if strings.Contains(string(r.body), contextCanary) {
		t.Fatalf("response leaks prompt text: %s", r.body)
	}
	var usage apigen.ContextUsage
	r.decode(t, &usage)
	if len(usage.Timeline) != 5 || usage.Timeline[0].TurnId != firstTurn || usage.Timeline[4].RequestId != failed {
		t.Fatalf("timeline must hold the main chat's requests oldest first: %+v", usage.Timeline)
	}
	if usage.Timeline[2].RequestId != sideCall || usage.Timeline[2].Primary || !usage.Timeline[1].Primary {
		t.Errorf("primary flags wrong: %+v", usage.Timeline)
	}
	if usage.Timeline[3].RequestId != inFlight || usage.Timeline[3].UsageKnown || usage.Timeline[4].UsageKnown {
		t.Errorf("in-flight and failed requests must not report known usage")
	}
	// The latest turn's side calls have no tools; its main request is selected.
	selected := usage.Selected
	if selected == nil || selected.RequestId != main || selected.Estimated || !selected.UsageKnown {
		t.Fatalf("selected=%+v", selected)
	}
	var sum int64
	for _, category := range selected.Categories {
		sum += category.Tokens
	}
	if sum != 4000 || selected.CacheReadTokens != 2000 || selected.CacheWriteTokens != 1000 || selected.InputTokens != 4000 {
		t.Errorf("categories must add up to the reported prompt: sum=%d selected=%+v", sum, selected)
	}
	if len(selected.Tools) != 1 || selected.Tools[0].Name != "Bash" || len(selected.ToolResults) != 1 || selected.ToolResults[0].Name != "Bash" {
		t.Errorf("tools=%+v results=%+v", selected.Tools, selected.ToolResults)
	}
	if selected.Resumed == nil || !*selected.Resumed || len(selected.PromptSections) != 2 ||
		selected.PromptSections[0].Section != "identity" || selected.PromptSections[1].Section != "group_messages" {
		t.Errorf("prompt sections must keep only known keys and valid sizes: %+v", selected.PromptSections)
	}
	// Pi through OpenRouter has no context window in the model table.
	if usage.ContextWindow != nil || usage.Model != "openrouter/fixture" || usage.Provider != "openrouter" {
		t.Errorf("window=%v model=%s provider=%s", usage.ContextWindow, usage.Model, usage.Provider)
	}

	var pick apigen.ContextUsage
	h.request(http.MethodGet, groupPath+"?requestId="+failed.String(), nil, owner.AccessToken, nil, false).decode(t, &pick)
	if pick.Selected == nil || pick.Selected.RequestId != failed || !pick.Selected.Estimated || pick.Selected.UsageKnown || pick.Selected.Resumed == nil {
		t.Errorf("unknown usage must fall back to estimates: %+v", pick.Selected)
	}

	var thread apigen.ContextUsage
	h.request(http.MethodGet, groupPath+"?threadRootId="+root.String(), nil, member.AccessToken, nil, false).decode(t, &thread)
	if len(thread.Timeline) != 1 || thread.Selected == nil || thread.Selected.RequestId != threadRequest || thread.Selected.Resumed != nil {
		t.Errorf("thread timeline=%+v selected=%+v", thread.Timeline, thread.Selected)
	}

	var empty apigen.ContextUsage
	h.request(http.MethodGet, contextPath(base, group.Id, nova.Id), nil, member.AccessToken, nil, false).decode(t, &empty)
	if empty.Selected != nil || len(empty.Timeline) != 0 || empty.Model != "openrouter/fixture" {
		t.Errorf("bot without requests=%+v", empty)
	}

	// The timeline is bounded; newer requests push older ones out.
	for range 100 {
		seed.add(t, atlas.Id, secondTurn, true, 10, &known)
	}
	var bounded apigen.ContextUsage
	h.request(http.MethodGet, groupPath, nil, owner.AccessToken, nil, false).decode(t, &bounded)
	if len(bounded.Timeline) != 100 || bounded.Timeline[0].TurnId != secondTurn || bounded.Selected.RequestId != bounded.Timeline[99].RequestId {
		t.Errorf("bounded timeline=%d first turn=%s", len(bounded.Timeline), bounded.Timeline[0].TurnId)
	}
}

func TestContextUsageWindowFromBotSettingAndDeletion(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	bot := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-window")
	var dm apigen.ChatConversation
	h.request(http.MethodPost, base+"/bots/"+bot.Id.String()+"/dm", nil, owner.AccessToken, nil, true).decode(t, &dm)
	if r := h.request(http.MethodPost, base+"/conversations/"+dm.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "hi"}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("post=%d", r.status)
	}
	known := true
	seed := &contextSeed{h: h, ws: ws, at: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	request := seed.add(t, bot.Id, queue.jobs[0].TurnID, true, 100, &known)

	// A Claude model has a known window; the model table supplies it.
	if _, err := h.pool.Exec(t.Context(), "UPDATE model_request_contexts SET model='claude-sonnet-4-5', extended_context=true WHERE request_id=$1", request); err != nil {
		t.Fatal(err)
	}
	var usage apigen.ContextUsage
	h.request(http.MethodGet, contextPath(base, dm.Id, bot.Id), nil, owner.AccessToken, nil, false).decode(t, &usage)
	if usage.ContextWindow == nil || *usage.ContextWindow != 1_000_000 || usage.ContextWindowSource == nil || *usage.ContextWindowSource != "model_table" {
		t.Fatalf("window=%v source=%v", usage.ContextWindow, usage.ContextWindowSource)
	}

	// A workspace LLM endpoint bot declares its window; it wins over the table.
	var endpoint apigen.LLMEndpoint
	h.request(http.MethodPost, base+"/llm-endpoints", map[string]any{"name": "LM", "baseUrl": "http://localhost:1234/v1"}, owner.AccessToken, nil, true).decode(t, &endpoint)
	var local apigen.Bot
	if r := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Local", "avatarSeed": "local", "llmMode": "cli", "llmProvider": "openai-compatible",
		"llmModel": "claude-lookalike", "llmEndpointId": endpoint.Id.String(), "llmContextWindow": 32768,
	}, owner.AccessToken, nil, true); r.status != http.StatusCreated {
		t.Fatalf("create endpoint bot=%d %s", r.status, r.body)
	} else {
		r.decode(t, &local)
	}
	var localDM apigen.ChatConversation
	h.request(http.MethodPost, base+"/bots/"+local.Id.String()+"/dm", nil, owner.AccessToken, nil, true).decode(t, &localDM)
	var localUsage apigen.ContextUsage
	h.request(http.MethodGet, contextPath(base, localDM.Id, local.Id), nil, owner.AccessToken, nil, false).decode(t, &localUsage)
	if localUsage.ContextWindow == nil || *localUsage.ContextWindow != 32768 || *localUsage.ContextWindowSource != "bot_setting" || localUsage.Selected != nil {
		t.Fatalf("endpoint bot window=%v source=%v", localUsage.ContextWindow, localUsage.ContextWindowSource)
	}

	// A damaged or future profile still shows the reported totals.
	if _, err := h.pool.Exec(t.Context(), `UPDATE model_request_contexts SET profile='{"version":99,"categories":{"system":5}}' WHERE request_id=$1`, request); err != nil {
		t.Fatal(err)
	}
	h.request(http.MethodGet, contextPath(base, dm.Id, bot.Id), nil, owner.AccessToken, nil, false).decode(t, &usage)
	if usage.Selected == nil || len(usage.Selected.Categories) != 0 || usage.Selected.InputTokens != 100 {
		t.Fatalf("future profile=%+v", usage.Selected)
	}

	// Deleting the chat removes its turns and their profiles.
	if r := h.request(http.MethodDelete, base+"/bots/"+bot.Id.String(), nil, owner.AccessToken, nil, true); r.status != http.StatusNoContent {
		t.Fatalf("delete bot=%d %s", r.status, r.body)
	}
	var left int
	if err := h.pool.QueryRow(t.Context(), "SELECT count(*) FROM model_request_contexts WHERE workspace_id=$1", ws).Scan(&left); err != nil || left != 0 {
		t.Fatalf("profiles left after bot deletion: %d %v", left, err)
	}
}

// The egress worker profiles every admitted request of a chat turn. Storing
// the profile is diagnostic and must never block the model request.
func TestProxyAdmissionStoresContextProfiles(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	bot := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-proxy")
	var dm apigen.ChatConversation
	h.request(http.MethodPost, base+"/bots/"+bot.Id.String()+"/dm", nil, owner.AccessToken, nil, true).decode(t, &dm)
	if r := h.request(http.MethodPost, base+"/conversations/"+dm.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "Profile each request"}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("post=%d", r.status)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"type":"message","usage":{"input_tokens":200,"cache_read_input_tokens":600,"cache_creation_input_tokens":200,"output_tokens":5}}`)
	}))
	defer upstream.Close()
	proxy, err := llmproxy.NewScopedHandler(ws.String(), bot.Id.String(), func(context.Context, string, string) (*llmproxy.SecretConfig, error) {
		return &llmproxy.SecretConfig{UpstreamURL: upstream.URL, AuthKind: llmproxy.AuthKindBearer, SecretValue: "fixture-outside-key"}, nil
	}, &llmproxy.Options{Admit: budgets.ProxyAdmission(h.pool, ws, bot.Id, h.clock.Now), Client: upstream.Client()})
	if err != nil {
		t.Fatal(err)
	}
	send := func(ctx context.Context, body string) int {
		req := httptest.NewRequest(http.MethodPost, "/llm/openrouter/v1/messages", strings.NewReader(body)).WithContext(ctx)
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		return rec.Code
	}
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Execute: func(ctx context.Context, _ engine.Session, _ func(engine.Event) error) error {
		for _, tools := range []bool{false, true} {
			if code := send(ctx, contextFixtureBody(tools)); code != http.StatusOK {
				t.Errorf("request status=%d", code)
			}
		}
		// A failing profile insert, here a missing table, must not stop the request.
		if _, err := h.pool.Exec(ctx, "ALTER TABLE model_request_contexts RENAME TO model_request_contexts_off"); err != nil {
			return err
		}
		if code := send(ctx, contextFixtureBody(true)); code != http.StatusOK {
			t.Errorf("request with failing profile store status=%d", code)
		}
		_, err := h.pool.Exec(ctx, "ALTER TABLE model_request_contexts_off RENAME TO model_request_contexts")
		return err
	}}
	if err := worker.Process(context.Background(), queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	// A desktop CLI request outside a chat turn is metered but not profiled.
	if code := send(context.Background(), contextFixtureBody(true)); code != http.StatusOK {
		t.Fatalf("desktop request status=%d", code)
	}

	var records, profiles int
	if err := h.pool.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM usage_records WHERE workspace_id=$1), (SELECT count(*) FROM model_request_contexts WHERE workspace_id=$1)", ws).Scan(&records, &profiles); err != nil {
		t.Fatal(err)
	}
	if records != 4 || profiles != 2 {
		t.Fatalf("usage records=%d profiles=%d, want 4 and 2", records, profiles)
	}
	var stored []byte
	if err := h.pool.QueryRow(t.Context(), "SELECT profile FROM model_request_contexts WHERE workspace_id=$1 AND tool_count=1", ws).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), contextCanary) || strings.Contains(string(stored), "fixture-outside-key") {
		t.Fatalf("stored profile leaks request text: %s", stored)
	}

	var usage apigen.ContextUsage
	r := h.request(http.MethodGet, contextPath(base, dm.Id, bot.Id), nil, owner.AccessToken, nil, false)
	r.decode(t, &usage)
	if len(usage.Timeline) != 2 || usage.Selected == nil || usage.Selected.ToolCount != 1 {
		t.Fatalf("timeline=%+v selected=%+v", usage.Timeline, usage.Selected)
	}
	got := usage.Selected
	if got.InputTokens != 1000 || got.CacheReadTokens != 600 || got.CacheWriteTokens != 200 || got.Protocol != "anthropic_messages" {
		t.Errorf("usage=%+v", got)
	}
	if got.Resumed != nil {
		t.Errorf("worker without a CLI executor recorded prompt sections: %+v", got.PromptSections)
	}
}
