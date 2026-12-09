// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/groups"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestGroupMentionAnswersAfterLargePlanningHistory(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	var members []any
	var lead uuid.UUID
	for _, name := range []string{"Yoda", "Nova", "Atlas", "Mace"} {
		bot := createPiBot(t, h, base, owner.AccessToken, name, strings.ToLower(name)+"-seed")
		if lead == uuid.Nil {
			lead = bot.Id
		}
		members = append(members, groupBot(bot.Id, "reviewer"))
	}
	if _, err := h.pool.Exec(context.Background(), "UPDATE bots SET description=$2 WHERE workspace_id=$1", ws, strings.Repeat("role ", 700)); err != nil {
		t.Fatal(err)
	}
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{name: "Planning", lead: lead, turnLimit: 20, members: members})
	for range 4 {
		if _, err := h.queries.CreateChatMessage(context.Background(), db.CreateChatMessageParams{ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, WorkspaceID: pgtype.UUID{Bytes: ws, Valid: true}, ConversationID: pgtype.UUID{Bytes: group.Id, Valid: true}, SenderType: "bot", SenderBotID: pgtype.UUID{Bytes: lead, Valid: true}, Kind: "text", Content: strings.Repeat("Planning detail. ", 950) + "Which country should we use?", Metadata: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
	}
	const answer = "@Yoda use Germany for the plan."
	postGroup(t, h, base, owner.AccessToken, group.Id, answer)
	calls := 0
	worker := &engine.Worker{Pool: h.pool, Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
		calls++
		if len(s.Preface) > 48*1024 {
			t.Errorf("preface exceeds byte limit: %d", len(s.Preface))
		}
		if !strings.Contains(s.Preface, "Which country should we use?") {
			t.Error("lost the most recent question")
		}
		if len(s.Messages) == 0 || s.Messages[0].Content != answer {
			t.Error("lost the current human answer")
		}
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Thanks, I will use Germany."})
	}}
	if err := worker.Process(context.Background(), queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	history := groupHistory(t, h, base, owner.AccessToken, group.Id)
	if calls != 1 || !historyHas(history, "Thanks, I will use Germany.") {
		t.Fatal("group follow-up produced no reply")
	}
	if len(history.Turns) != 1 || history.Turns[0].Status != "completed" {
		t.Fatalf("turns=%+v", history.Turns)
	}
}

// TestResumedGroupSessionReceivesOnlyUnseenMessages covers ADR-0061: a
// resumed CLI session keeps every earlier brief, so later turns must not
// repeat messages it already received or the bot's own replies.
func TestResumedGroupSessionReceivesOnlyUnseenMessages(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	yoda := createPiBot(t, h, base, owner.AccessToken, "Yoda", "yoda-seed")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova-seed")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{name: "Planning", lead: yoda.Id, turnLimit: 20, members: []any{groupBot(yoda.Id, "lead"), groupBot(nova.Id, "reviewer")}})
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	sessionKey := db.GetBotSessionParams{WorkspaceID: pg(ws), BotID: pg(yoda.Id), ConversationID: pg(group.Id)}

	var seen engine.Session
	reply := ""
	worker := &engine.Worker{Pool: h.pool, Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
		seen = s
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: reply})
	}}
	turn := func(content, answer string) engine.Session {
		t.Helper()
		reply = answer
		before := len(queue.jobs)
		postGroup(t, h, base, owner.AccessToken, group.Id, content)
		if len(queue.jobs) != before+1 {
			t.Fatalf("expected one queued turn for %q", content)
		}
		if err := worker.Process(context.Background(), queue.jobs[before]); err != nil {
			t.Fatal(err)
		}
		return seen
	}
	// The fake executor does not run a CLI, so save the session the way the
	// runner does when the CLI reports its session id.
	saveSession := func(runner string, s engine.Session) {
		t.Helper()
		if err := h.queries.UpsertBotSession(context.Background(), db.UpsertBotSessionParams{
			WorkspaceID: pg(ws), BotID: pg(yoda.Id), ConversationID: pg(group.Id),
			Runner: runner, ExternalSessionID: "session-1", BriefPosition: s.BriefThrough,
		}); err != nil {
			t.Fatal(err)
		}
	}
	peer := func(content string) {
		t.Helper()
		if _, err := h.queries.CreateChatMessage(context.Background(), db.CreateChatMessageParams{ID: pg(uuid.New()), WorkspaceID: pg(ws), ConversationID: pg(group.Id), SenderType: "bot", SenderBotID: pg(nova.Id), Kind: "text", Content: content, Metadata: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
	}

	first := turn("@Yoda first question", "first answer from yoda")
	if first.BriefDelta || !strings.Contains(first.Preface, "Recent messages:") || !strings.Contains(first.Preface, "first question") {
		t.Fatalf("a new session must get the full brief: %q", first.Preface)
	}
	if first.BriefThrough <= 0 {
		t.Fatalf("full brief reported no position: %d", first.BriefThrough)
	}
	saveSession("pi", first)

	peer("nova checked the budget")
	second := turn("@Yoda second question", "second answer from yoda")
	if !second.BriefDelta || !strings.Contains(second.Preface, "New messages since your last turn:") {
		t.Fatalf("a resumed session must get a delta brief: %q", second.Preface)
	}
	for _, want := range []string{"second question", "nova checked the budget", "Roster:"} {
		if !strings.Contains(second.Preface, want) {
			t.Errorf("delta lost %q", want)
		}
	}
	for _, repeated := range []string{"first question", "first answer from yoda"} {
		if strings.Contains(second.Preface, repeated) {
			t.Errorf("delta repeated %q the session already holds", repeated)
		}
	}
	if second.BriefThrough <= first.BriefThrough {
		t.Fatalf("cursor did not advance: %d then %d", first.BriefThrough, second.BriefThrough)
	}
	saveSession("pi", second)

	// Another workspace cannot read this cursor.
	other := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if cursor, err := groups.BriefCursor(context.Background(), h.queries, other, pg(yoda.Id), pg(group.Id), "openrouter"); err != nil || cursor != 0 {
		t.Fatalf("cross-workspace cursor=%d err=%v", cursor, err)
	}
	// A thread starts a fresh CLI session, so it never gets a delta.
	if thread, err := groups.Preface(context.Background(), h.queries, groups.BriefRequest{WorkspaceID: pg(ws), ConversationID: pg(group.Id), BotID: pg(yoda.Id), Thread: true, Cursor: second.BriefThrough, Now: time.Now()}); err != nil || thread.Delta {
		t.Fatalf("thread brief delta=%t err=%v", thread.Delta, err)
	}

	// A session of another runner is not resumed, so the brief is full again.
	saveSession("claude", second)
	switched := turn("@Yoda third question", "third answer")
	if switched.BriefDelta || !strings.Contains(switched.Preface, "second question") {
		t.Fatalf("runner change must send the full brief: %q", switched.Preface)
	}

	// A reset deletes the saved session and with it the cursor (ADR-0052).
	saveSession("pi", switched)
	if _, err := h.queries.DeleteBotSessionInConversation(context.Background(), db.DeleteBotSessionInConversationParams{WorkspaceID: pg(ws), BotID: pg(yoda.Id), ConversationID: pg(group.Id)}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.queries.GetBotSession(context.Background(), sessionKey); err == nil {
		t.Fatal("reset kept the session")
	}
	reset := turn("@Yoda fourth question", "fourth answer")
	if reset.BriefDelta || !strings.Contains(reset.Preface, "first question") {
		t.Fatalf("a reset session must get the full brief: %q", reset.Preface)
	}
}
