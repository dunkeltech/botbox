// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/contextsummary"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/groups"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type summaryFixture struct {
	t     *testing.T
	h     *testHarness
	queue *fakeTurnQueue
	token string
	base  string
	ws    uuid.UUID
	yoda  apigen.Bot
	nova  apigen.Bot
	group apigen.Group
}

func newSummaryFixture(t *testing.T, budget int64) *summaryFixture {
	t.Helper()
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	f := &summaryFixture{t: t, h: h, queue: queue, token: owner.AccessToken, ws: owner.ActiveWorkspace.Id}
	f.base = "/api/workspaces/" + f.ws.String()
	f.yoda = createPiBot(t, h, f.base, f.token, "Yoda", "yoda-seed")
	f.nova = createPiBot(t, h, f.base, f.token, "Nova", "nova-seed")
	r := h.request(http.MethodPatch, f.base+"/bots/"+f.yoda.Id.String(), map[string]any{"summaryModel": "anthropic/claude-haiku-5-5", "summaryEffort": "low"}, f.token, nil, true)
	if r.status != http.StatusOK {
		t.Fatalf("set summary model=%d %s", r.status, r.body)
	}
	f.group = createGroup(t, h, f.base, f.token, groupSettings{name: "Planning", lead: f.yoda.Id, turnLimit: 20, budget: budget, members: []any{groupBot(f.yoda.Id, "release lead"), groupBot(f.nova.Id, "reviewer")}})
	return f
}

func (f *summaryFixture) pg(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

func (f *summaryFixture) peerNotes(from, to int) {
	f.t.Helper()
	for i := from; i < to; i++ {
		if _, err := f.h.queries.CreateChatMessage(context.Background(), db.CreateChatMessageParams{ID: f.pg(uuid.New()), WorkspaceID: f.pg(f.ws), ConversationID: f.pg(f.group.Id), SenderType: "bot", SenderBotID: f.pg(f.nova.Id), Kind: "text", Content: fmt.Sprintf("note-%02d", i), Metadata: []byte("{}")}); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *summaryFixture) brief(cursor int64, bot db.Bot, summarize groups.Summarizer) groups.Brief {
	f.t.Helper()
	brief, err := groups.Preface(context.Background(), f.h.queries, groups.BriefRequest{
		WorkspaceID: f.pg(f.ws), ConversationID: f.pg(f.group.Id), BotID: bot.ID,
		Cursor: cursor, Now: f.h.clock.Now(), Bot: bot, Summarize: summarize,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return brief
}

func (f *summaryFixture) bot(id uuid.UUID) db.Bot {
	f.t.Helper()
	row, err := f.h.queries.GetBotByWorkspaceAndID(context.Background(), db.GetBotByWorkspaceAndIDParams{WorkspaceID: f.pg(f.ws), ID: f.pg(id)})
	if err != nil {
		f.t.Fatal(err)
	}
	return row
}

func (f *summaryFixture) stored() (db.BotConversationSummary, error) {
	return f.h.queries.GetBotConversationSummary(context.Background(), db.GetBotConversationSummaryParams{WorkspaceID: f.pg(f.ws), BotID: f.pg(f.yoda.Id), ConversationID: f.pg(f.group.Id)})
}

// TestFreshGroupSessionGetsModelSummary covers ADR-0062: a full brief
// replaces older messages with the bot's model summary and keeps only the
// newest messages verbatim.
func TestFreshGroupSessionGetsModelSummary(t *testing.T) {
	f := newSummaryFixture(t, 0)
	f.peerNotes(0, 30)
	var requests []contextsummary.Request
	reply := "SUMMARY-ONE"
	summarize := func(_ context.Context, req contextsummary.Request) (string, error) {
		requests = append(requests, req)
		return reply, nil
	}
	var seen engine.Session
	worker := &engine.Worker{Pool: f.h.pool, Now: f.h.clock.Now, Summarize: summarize, Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
		seen = s
		return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "on it"})
	}}
	postGroup(t, f.h, f.base, f.token, f.group.Id, "@Yoda status?")
	if err := worker.Process(context.Background(), f.queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 {
		t.Fatalf("summary calls=%d", len(requests))
	}
	req := requests[0]
	if req.Model != "anthropic/claude-haiku-5-5" || req.Effort != "low" || req.Bot.LlmProvider != "openrouter" || req.BotName != "Yoda" || req.WorkspaceID != f.ws || req.BotID != f.yoda.Id || req.ConversationID != f.group.Id {
		t.Fatalf("summary request=%+v", req)
	}
	if req.TurnID == uuid.Nil || req.TurnID != seen.TurnID {
		t.Fatalf("summary is not tied to the running turn: %s vs %s", req.TurnID, seen.TurnID)
	}
	if !strings.Contains(req.BotRole, "release lead") {
		t.Errorf("summary request lost the group role: %q", req.BotRole)
	}
	// 30 notes plus the human message: everything before the last 20.
	if len(req.Lines) != 11 || req.Lines[0].Body != "note-00" || req.Lines[0].Speaker != "Nova" || req.Previous != "" || req.Skipped != 0 {
		t.Fatalf("summary input lines=%d first=%+v", len(req.Lines), req.Lines)
	}
	for _, want := range []string{"Earlier summary:\nSUMMARY-ONE", "note-29", "@Yoda status?"} {
		if !strings.Contains(seen.Preface, want) {
			t.Errorf("brief lost %q", want)
		}
	}
	for _, old := range []string{"note-00", "note-10"} {
		if strings.Contains(seen.Preface, old) {
			t.Errorf("brief kept %q that the summary covers", old)
		}
	}
	if seen.PrefaceSizes.Summary == 0 {
		t.Error("summary size is not reported to the context usage view")
	}
	stored, err := f.stored()
	if err != nil || stored.Summary != "SUMMARY-ONE" || stored.Model != "anthropic/claude-haiku-5-5" {
		t.Fatalf("stored summary=%+v err=%v", stored, err)
	}

	// Yoda's reply pushed one more message out of the window: the next full
	// brief updates the summary with only that row.
	yoda := f.bot(f.yoda.Id)
	reply = "SUMMARY-TWO"
	updated := f.brief(0, yoda, summarize)
	if len(requests) != 2 || requests[1].Previous != "SUMMARY-ONE" || len(requests[1].Lines) != 1 {
		t.Fatalf("incremental update calls=%d last=%+v", len(requests), requests[len(requests)-1])
	}
	if !strings.Contains(updated.Text, "SUMMARY-TWO") {
		t.Fatal("brief did not use the updated summary")
	}
	// Nothing new fell out of the window, so the stored summary is reused.
	f.brief(0, yoda, summarize)
	if len(requests) != 2 {
		t.Fatalf("unchanged history called the model again: %d", len(requests))
	}
	// A resumed session gets a delta and never needs the summary.
	f.peerNotes(30, 40)
	if delta := f.brief(updated.Through, yoda, summarize); !delta.Delta || strings.Contains(delta.Text, "SUMMARY-TWO") || len(requests) != 2 {
		t.Fatalf("delta brief used the summary: calls=%d", len(requests))
	}
	// Bots without a summary model keep the copied summary.
	f.brief(0, f.bot(f.nova.Id), summarize)
	if len(requests) != 2 {
		t.Fatal("a bot without summary model called the model")
	}
	// Another workspace cannot read the summary.
	if _, err := f.h.queries.GetBotConversationSummary(context.Background(), db.GetBotConversationSummaryParams{WorkspaceID: f.pg(uuid.New()), BotID: f.pg(f.yoda.Id), ConversationID: f.pg(f.group.Id)}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cross-workspace summary read: %v", err)
	}
}

func TestFailedSummaryKeepsCopiedContext(t *testing.T) {
	for name, failure := range map[string]error{
		"provider unsupported": contextsummary.ErrUnsupported,
		"budget exhausted":     &contextsummary.Failure{Reason: "budget_exceeded"},
		"stale sandbox agent":  &contextsummary.Failure{Reason: "engine.cli_unavailable"},
		"timeout":              context.DeadlineExceeded,
		"empty answer":         contextsummary.ErrEmpty,
	} {
		t.Run(name, func(t *testing.T) {
			f := newSummaryFixture(t, 0)
			f.peerNotes(0, 60)
			calls := 0
			brief := f.brief(0, f.bot(f.yoda.Id), func(context.Context, contextsummary.Request) (string, error) {
				calls++
				return "", failure
			})
			if calls != 1 {
				t.Fatalf("summary calls=%d", calls)
			}
			// The 50-message window of ADR-0015 applies again.
			if !strings.Contains(brief.Text, "Recent messages:") || !strings.Contains(brief.Text, "note-10") || strings.Contains(brief.Text, "note-09") {
				t.Fatalf("fallback brief window changed: %q", brief.Text)
			}
			if _, err := f.stored(); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("failed summary was stored: %v", err)
			}
		})
	}
}

func TestShortGroupNeedsNoSummary(t *testing.T) {
	f := newSummaryFixture(t, 0)
	f.peerNotes(0, 20)
	calls := 0
	brief := f.brief(0, f.bot(f.yoda.Id), func(context.Context, contextsummary.Request) (string, error) {
		calls++
		return "unused", nil
	})
	if calls != 0 || !strings.Contains(brief.Text, "note-00") {
		t.Fatalf("short history called the model %d times", calls)
	}
}

func TestBudgetStoppedGroupDoesNotSummarize(t *testing.T) {
	f := newSummaryFixture(t, 100)
	f.peerNotes(0, 30)
	calls := 0
	worker := &engine.Worker{Pool: f.h.pool, Now: f.h.clock.Now, Enqueue: f.queue.Enqueue,
		Summarize: func(context.Context, contextsummary.Request) (string, error) {
			calls++
			return "summary", nil
		},
		Execute: func(ctx context.Context, s engine.Session, emit func(engine.Event) error) error {
			// The first turn spends the whole group budget.
			return recordMeteredFixture(ctx, f.h, s, 100, true)
		}}
	postGroup(t, f.h, f.base, f.token, f.group.Id, "@Yoda first")
	if err := worker.Process(context.Background(), f.queue.jobs[0]); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("first turn summary calls=%d", calls)
	}
	f.peerNotes(30, 40)
	postGroup(t, f.h, f.base, f.token, f.group.Id, "@Yoda second")
	if err := worker.Process(context.Background(), f.queue.jobs[len(f.queue.jobs)-1]); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("a group out of budget called the summary model: %d", calls)
	}
	if stopped := getGroup(t, f.h, f.base, f.token, f.group.Id); !stopped.Paused || stopped.PauseReason != "budget" {
		t.Fatalf("group not paused for budget: %s", mustJSON(stopped))
	}
}
