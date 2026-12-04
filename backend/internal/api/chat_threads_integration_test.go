// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestGroupMessageThreads(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-thread")
	nova := createPiBot(t, h, base, owner.AccessToken, "Atlas", "nova-thread")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Shared", lead: nova.Id, turnLimit: 10,
		members: []any{groupBot(atlas.Id, ""), groupBot(nova.Id, ""), groupUser(member.User.Id, ""), groupUser(viewer.User.Id, "")},
	})
	other := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Other", lead: nova.Id, turnLimit: 10, members: []any{groupBot(nova.Id, "")},
	})
	var otherWorkspace apigen.WorkspaceSummary
	h.request(http.MethodPost, "/api/workspaces", map[string]string{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true).decode(t, &otherWorkspace)
	path := base + "/groups/" + group.Id.String() + "/messages"
	makeRoot := func(kind, sender string) uuid.UUID {
		t.Helper()
		params := db.CreateChatMessageParams{
			ID: pgUUID(uuid.New()), WorkspaceID: pgUUID(ws), ConversationID: pgUUID(group.Id),
			SenderType: sender, Kind: kind, Content: "Thread root", Metadata: []byte("{}"),
		}
		if sender == "bot" {
			params.SenderBotID = pgUUID(atlas.Id)
		} else {
			params.SenderUserID = pgUUID(owner.User.Id)
		}
		msg, err := h.queries.CreateChatMessage(t.Context(), params)
		if err != nil {
			t.Fatal(err)
		}
		return uuid.UUID(msg.ID.Bytes)
	}
	human, bot := makeRoot("text", "user"), makeRoot("text", "bot")
	id := uuid.New()
	body := func(replyID, root uuid.UUID, content string) map[string]any {
		return map[string]any{"id": replyID, "threadRootId": root, "content": content}
	}
	reply := body(id, human, "Human follow-up")
	for _, tc := range []struct {
		name, path, token string
		body              any
		status            int
	}{
		{"unauthenticated", path, "", reply, 401},
		{"viewer", path, viewer.AccessToken, reply, 403},
		{"workspace", "/api/workspaces/" + otherWorkspace.Id.String() + "/groups/" + group.Id.String() + "/messages", owner.AccessToken, reply, 404},
		{"nonmember", base + "/groups/" + other.Id.String() + "/messages", member.AccessToken, reply, 404},
		{"other conversation root", base + "/groups/" + other.Id.String() + "/messages", owner.AccessToken, reply, 404},
		{"nil root", path, owner.AccessToken, body(id, uuid.Nil, "Reply"), 400},
		{"wrong root type", path, owner.AccessToken, map[string]any{"id": id, "threadRootId": 2, "content": "Reply"}, 400},
		{"missing content", path, owner.AccessToken, map[string]any{"id": id, "threadRootId": human}, 400},
		{"oversize", path, owner.AccessToken, body(id, human, strings.Repeat("x", 8193)), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if resp := h.request(http.MethodPost, tc.path, tc.body, tc.token, nil, true); resp.status != tc.status {
				t.Fatalf("reply status %d, want %d", resp.status, tc.status)
			}
		})
	}
	for i := 0; i < 2; i++ {
		if resp := h.request(http.MethodPost, path, reply, member.AccessToken, nil, true); resp.status != 202 {
			t.Fatalf("reply status %d, want 202", resp.status)
		}
	}
	if len(queue.jobs) != 0 {
		t.Fatal("human thread queued a bot")
	}
	if resp := h.request(http.MethodPost, path, body(id, bot, "Human follow-up"), member.AccessToken, nil, true); resp.status != 409 {
		t.Fatalf("reused reply on another root: %d", resp.status)
	}
	if resp := h.request(http.MethodPost, path, body(uuid.New(), id, "Nested"), member.AccessToken, nil, true); resp.status != 404 {
		t.Fatalf("nested reply status %d, want 404", resp.status)
	}
	if resp := h.request(http.MethodPost, path, body(uuid.New(), bot, "Bot follow-up"), member.AccessToken, nil, true); resp.status != 202 {
		t.Fatalf("bot thread reply status %d, want 202", resp.status)
	}
	if len(queue.jobs) != 1 || queue.jobs[0].BotID != atlas.Id {
		t.Fatalf("expected one turn for the author bot, got %+v", queue.jobs)
	}

	var raw map[string]any
	h.request(http.MethodGet, path, nil, owner.AccessToken, nil, true).decode(t, &raw)
	messages := raw["messages"].([]any)
	if len(messages) != 2 || messages[0].(map[string]any)["replyCount"] != float64(1) || len(raw["turns"].([]any)) != 0 {
		t.Fatalf("main history = %+v", raw)
	}
	var thread apigen.ChatHistory
	h.request(http.MethodGet, path+"?thread="+human.String(), nil, viewer.AccessToken, nil, true).decode(t, &thread)
	if len(thread.Messages) != 1 || thread.Messages[0].Id != id || len(thread.Turns) != 0 {
		t.Fatalf("human thread = %+v", thread)
	}

	botPath := path + "?thread=" + bot.String()
	for _, tc := range []struct {
		path, token string
		want        int
	}{
		{botPath, "", 401},
		{path + "?thread=wrong-format", owner.AccessToken, 400},
		{path + "?thread=" + id.String(), owner.AccessToken, 404},
		{base + "/groups/" + other.Id.String() + "/messages?thread=" + bot.String(), owner.AccessToken, 404},
	} {
		if got := h.request(http.MethodGet, tc.path, nil, tc.token, nil, true).status; got != tc.want {
			t.Errorf("GET %s = %d, want %d", tc.path, got, tc.want)
		}
	}
	// The second reply can arrive before the first bot turn finishes.
	if resp := h.request(http.MethodPost, path, body(uuid.New(), bot, "Second follow-up"), member.AccessToken, nil, true); resp.status != 202 {
		t.Fatalf("second bot thread reply status %d, want 202", resp.status)
	}
	if len(queue.jobs) != 2 || queue.jobs[1].BotID != atlas.Id {
		t.Fatalf("second reply must also queue the author bot, got %+v", queue.jobs)
	}
	var calls int
	worker := &engine.Worker{
		Pool: h.pool,
		Now:  h.clock.Now,
		Execute: func(_ context.Context, session engine.Session, emit func(engine.Event) error) error {
			calls++
			want := []string{"Bot follow-up", "Thread root"}
			if calls == 2 {
				want = []string{"Second follow-up", "Bot replied in thread", "Bot follow-up", "Thread root"}
			}
			if session.ThreadRootID != bot || session.BotID != atlas.Id || len(session.Messages) != len(want) {
				t.Errorf("unexpected bot thread context: %+v", session.Messages)
				return errors.New("unexpected bot thread context")
			}
			for i, content := range want {
				if session.Messages[i].Content != content {
					t.Errorf("context[%d] = %q, want %q", i, session.Messages[i].Content, content)
				}
			}
			return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Bot replied in thread"})
		},
		Publish: func(_ context.Context, _ engine.Session, event engine.Event) error {
			if event.ThreadRootID != bot.String() {
				t.Errorf("live event missed thread scope: %+v", event)
			}
			return nil
		},
	}
	for i := 0; i < 2; i++ {
		if err := worker.Process(t.Context(), queue.jobs[0]); err != nil {
			t.Fatal(err)
		}
	}
	if err := worker.Process(t.Context(), queue.jobs[1]); err != nil {
		t.Fatal(err)
	}
	thread = apigen.ChatHistory{}
	h.request(http.MethodGet, botPath, nil, owner.AccessToken, nil, true).decode(t, &thread)
	if calls != 2 || len(thread.Messages) != 4 || thread.Messages[3].Content != "Bot replied in thread" ||
		len(thread.Turns) != 2 || thread.Turns[0].Status != apigen.ChatTurnStatusCompleted ||
		thread.ThreadBotId == nil || *thread.ThreadBotId != atlas.Id {
		t.Fatalf("bot thread = %+v after %d bot calls", thread, calls)
	}
	groupChat := groupHistory(t, h, base, owner.AccessToken, group.Id)
	if len(groupChat.Messages) != 2 || len(groupChat.Turns) != 0 {
		t.Fatalf("bot reply or turn escaped the thread: %+v", groupChat)
	}

}

func TestDirectMessageThreadQueueFailureAndRetry(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	bot := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-dm-thread")
	var dm apigen.ChatConversation
	h.request(http.MethodPost, base+"/bots/"+bot.Id.String()+"/dm", nil, owner.AccessToken, nil, true).decode(t, &dm)
	parent, err := h.queries.CreateChatMessage(t.Context(), db.CreateChatMessageParams{
		ID: pgUUID(uuid.New()), WorkspaceID: pgUUID(ws), ConversationID: pgUUID(dm.Id),
		SenderUserID: pgUUID(owner.User.Id), SenderType: "user", Kind: "text", Content: "Parent", Metadata: []byte("{}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	path := base + "/conversations/" + dm.Id.String() + "/messages"
	root := uuid.UUID(parent.ID.Bytes)
	body := map[string]any{"id": uuid.New(), "threadRootId": root, "content": "Reply"}
	if resp := h.request(http.MethodPost, path, body, member.AccessToken, nil, true); resp.status != 404 {
		t.Fatalf("another user's DM reply status %d, want 404", resp.status)
	}
	if resp := h.request(http.MethodGet, path+"?thread="+root.String(), nil, member.AccessToken, nil, true); resp.status != 404 {
		t.Fatalf("another user's DM history status %d, want 404", resp.status)
	}
	queue.err = errors.New("queue unavailable")
	if resp := h.request(http.MethodPost, path, body, owner.AccessToken, nil, true); resp.status != 503 {
		t.Fatalf("queue failure status %d, want 503", resp.status)
	}
	var thread apigen.ChatHistory
	h.request(http.MethodGet, path+"?thread="+root.String(), nil, owner.AccessToken, nil, true).decode(t, &thread)
	if len(thread.Messages) != 0 || len(thread.Turns) != 0 {
		t.Fatalf("queue failure must roll back message and turn: %+v", thread)
	}
	queue.err = nil
	for i := 0; i < 2; i++ {
		if resp := h.request(http.MethodPost, path, body, owner.AccessToken, nil, true); resp.status != 202 {
			t.Fatalf("reply attempt %d status %d, want 202", i, resp.status)
		}
	}
	if len(queue.jobs) != 1 || queue.jobs[0].BotID != bot.Id {
		t.Fatalf("retry expected one turn for DM bot, got %+v", queue.jobs)
	}
}

func TestThreadSummariesInHistory(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-summary")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova-summary")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Summaries", lead: nova.Id, turnLimit: 10,
		members: []any{groupBot(atlas.Id, ""), groupBot(nova.Id, ""), groupUser(member.User.Id, ""), groupUser(viewer.User.Id, "")},
	})
	other := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Elsewhere", lead: nova.Id, turnLimit: 10, members: []any{groupBot(nova.Id, "")},
	})
	insert := func(conversation uuid.UUID, root *uuid.UUID, senderType string, sender uuid.UUID, kind string) db.Message {
		t.Helper()
		params := db.CreateChatMessageParams{
			ID: pgUUID(uuid.New()), WorkspaceID: pgUUID(ws), ConversationID: pgUUID(conversation),
			SenderType: senderType, Kind: kind, Content: "Summary " + kind, Metadata: []byte("{}"),
		}
		if root != nil {
			params.ThreadRootID = pgUUID(*root)
		}
		if senderType == "bot" {
			params.SenderBotID = pgUUID(sender)
		} else {
			params.SenderUserID = pgUUID(sender)
		}
		msg, err := h.queries.CreateChatMessage(t.Context(), params)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	rootID := func(m db.Message) uuid.UUID { return uuid.UUID(m.ID.Bytes) }

	root := insert(group.Id, nil, "user", owner.User.Id, "text")
	quiet := insert(group.Id, nil, "user", owner.User.Id, "text")
	id := rootID(root)
	var last db.Message
	// Member writes twice, so only the three most recent distinct senders remain.
	for _, sender := range []struct {
		kind string
		id   uuid.UUID
	}{{"user", owner.User.Id}, {"user", member.User.Id}, {"bot", atlas.Id}, {"bot", nova.Id}, {"user", member.User.Id}} {
		last = insert(group.Id, &id, sender.kind, sender.id, "text")
	}
	// Non-text rows in a thread neither count nor change the summary. Atlas
	// would move to the newest sender if the tool row were counted.
	insert(group.Id, &id, "bot", atlas.Id, "tool")
	otherRoot := insert(other.Id, nil, "user", owner.User.Id, "text")
	otherID := rootID(otherRoot)
	insert(other.Id, &otherID, "user", owner.User.Id, "text")

	findMessage := func(history apigen.ChatHistory, id uuid.UUID) apigen.ChatMessage {
		t.Helper()
		for _, message := range history.Messages {
			if message.Id == id {
				return message
			}
		}
		t.Fatalf("message %s missing from %+v", id, history.Messages)
		return apigen.ChatMessage{}
	}
	wantSenders := []apigen.ThreadReplySender{
		{SenderType: apigen.ThreadReplySenderSenderTypeBot, SenderBotId: &atlas.Id},
		{SenderType: apigen.ThreadReplySenderSenderTypeBot, SenderBotId: &nova.Id},
		{SenderType: apigen.ThreadReplySenderSenderTypeUser, SenderUserId: &member.User.Id},
	}
	checkSummary := func(name string, message apigen.ChatMessage) {
		t.Helper()
		if message.ReplyCount == nil || *message.ReplyCount != 5 {
			t.Errorf("%s: reply count = %v, want 5", name, message.ReplyCount)
		}
		if message.LastReplyAt == nil || !message.LastReplyAt.Equal(last.CreatedAt.Time) {
			t.Errorf("%s: last reply = %v, want %v", name, message.LastReplyAt, last.CreatedAt.Time)
		}
		if message.ReplySenders == nil || len(*message.ReplySenders) != len(wantSenders) {
			t.Fatalf("%s: reply senders = %+v", name, message.ReplySenders)
		}
		for i, got := range *message.ReplySenders {
			want := wantSenders[i]
			if got.SenderType != want.SenderType || !sameUUID(got.SenderBotId, want.SenderBotId) || !sameUUID(got.SenderUserId, want.SenderUserId) {
				t.Errorf("%s: sender %d = %+v, want %+v", name, i, got, want)
			}
		}
		if message.ThreadActivity != nil {
			t.Errorf("%s: human thread has activity %+v", name, message.ThreadActivity)
		}
	}

	// Viewers can read the conversation, so they see the same summary.
	history := groupHistory(t, h, base, viewer.AccessToken, group.Id)
	checkSummary("main history", findMessage(history, id))
	if plain := findMessage(history, rootID(quiet)); plain.ReplyCount != nil || plain.LastReplyAt != nil || plain.ReplySenders != nil || plain.ThreadActivity != nil {
		t.Errorf("message without replies got a summary: %+v", plain)
	}
	var thread apigen.ChatHistory
	h.request(http.MethodGet, base+"/groups/"+group.Id.String()+"/messages?thread="+id.String(), nil, viewer.AccessToken, nil, true).decode(t, &thread)
	if thread.ThreadRoot == nil {
		t.Fatal("thread view lost its root")
	}
	checkSummary("thread root", *thread.ThreadRoot)

	// Replies in another group stay in that group.
	elsewhere := findMessage(groupHistory(t, h, base, owner.AccessToken, other.Id), otherID)
	if elsewhere.ReplyCount == nil || *elsewhere.ReplyCount != 1 || elsewhere.ReplySenders == nil || len(*elsewhere.ReplySenders) != 1 {
		t.Errorf("other group summary = %+v", elsewhere)
	}

	// The summary carries ids only, never the repliers' account details.
	raw := h.request(http.MethodGet, base+"/groups/"+group.Id.String()+"/messages", nil, owner.AccessToken, nil, true)
	if strings.Contains(string(raw.body), "member@example.com") {
		t.Error("history leaked a replier's email address")
	}

	// A human reply to a bot message queues a turn that the main transcript shows.
	botRoot := insert(group.Id, nil, "bot", atlas.Id, "text")
	botID := rootID(botRoot)
	path := base + "/groups/" + group.Id.String() + "/messages"
	if resp := h.request(http.MethodPost, path, map[string]any{"id": uuid.New(), "threadRootId": botID, "content": "Can you batch it?"}, member.AccessToken, nil, true); resp.status != 202 {
		t.Fatalf("reply status %d, want 202", resp.status)
	}
	activity := findMessage(groupHistory(t, h, base, owner.AccessToken, group.Id), botID).ThreadActivity
	if activity == nil || activity.BotId != atlas.Id || activity.Status != apigen.ThreadActivityStatusQueued {
		t.Fatalf("queued thread activity = %+v", activity)
	}
	if len(groupHistory(t, h, base, owner.AccessToken, group.Id).Turns) != 0 {
		t.Fatal("thread turn leaked into the main turn list")
	}
	worker := &engine.Worker{
		Pool: h.pool,
		Now:  h.clock.Now,
		Execute: func(ctx context.Context, _ engine.Session, emit func(engine.Event) error) error {
			running, err := h.queries.ListActiveThreadTurns(ctx, db.ListActiveThreadTurnsParams{
				WorkspaceID: pgUUID(ws), ConversationID: pgUUID(group.Id), RootIds: []pgtype.UUID{pgUUID(botID)},
			})
			if err != nil || len(running) != 1 || running[0].Status != "running" || running[0].BotID != pgUUID(atlas.Id) {
				t.Errorf("running thread activity = %+v, %v", running, err)
			}
			return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Batched."})
		},
		Publish: func(context.Context, engine.Session, engine.Event) error { return nil },
	}
	if err := worker.Process(t.Context(), queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	done := findMessage(groupHistory(t, h, base, owner.AccessToken, group.Id), botID)
	if done.ThreadActivity != nil {
		t.Errorf("finished turn still shows activity %+v", done.ThreadActivity)
	}
	if done.ReplySenders == nil || len(*done.ReplySenders) != 2 || (*done.ReplySenders)[1].SenderBotId == nil || *(*done.ReplySenders)[1].SenderBotId != atlas.Id {
		t.Errorf("bot reply missing from senders: %+v", done.ReplySenders)
	}
}

func sameUUID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
