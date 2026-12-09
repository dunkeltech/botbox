// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/computermcp"
	"github.com/dunkeltech/botbox/backend/internal/desk"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// summaryComputer records what a summary run hands to the bot's computer.
type summaryComputer struct {
	preflightComputer
	options       compute.CLIRunOptions
	prompt        string
	model         string
	resume        string
	acpTools      bool
	acpCalls      int
	endpointCalls int
}

func (d *summaryComputer) RunCLIOpenAICompatible(ctx context.Context, _ compute.EnvID, prompt, resume, model string, _ uint32, _ bool, emit func(engine.Event) error) error {
	d.endpointCalls++
	d.options, d.prompt, d.model, d.resume = compute.CLIRunOptionsFrom(ctx), prompt, model, resume
	// A CLI reports its session id; a summary run must not save it.
	if err := emit(engine.Event{Kind: engine.EventKindStatus, SessionID: "summary-session"}); err != nil {
		return err
	}
	return emit(engine.Event{Kind: engine.EventKindMessage, Text: "Ship on Friday."})
}

func (d *summaryComputer) RunAgyACP(ctx context.Context, _ compute.EnvID, prompt, session, model string, tools *computermcp.Session, emit func(engine.Event) error) error {
	d.acpCalls++
	d.options, d.prompt, d.model, d.resume, d.acpTools = compute.CLIRunOptionsFrom(ctx), prompt, model, session, tools != nil
	return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Ship on Friday."})
}

func (*summaryComputer) OpenTerminal(context.Context, compute.EnvID, computermcp.Command) (computermcp.Terminal, error) {
	return nil, errors.New("unexpected command")
}

func (*summaryComputer) DesktopAction(context.Context, compute.EnvID, string, []byte) (desk.Result, error) {
	return desk.Result{}, errors.New("unexpected desktop action")
}

func TestSummaryRunUsesTheBotsCLIWithoutSession(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := context.Background()
	ws, endpoint, endpointBot, acpBot, conversation := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO workspaces(id,name,slug) VALUES($1,'Summary','summary')", ws)
	exec("INSERT INTO llm_endpoints(id,workspace_id,name,base_url) VALUES($1,$2,'LM Studio','http://localhost:1234/v1')", endpoint, ws)
	exec(`INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model,llm_endpoint_id,summary_model)
		VALUES($1,$2,'Local','local','cli','openai-compatible','qwen2.5-coder:7b',$3,'qwen2.5:1.5b')`, endpointBot, ws, endpoint)
	exec("INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model) VALUES($1,$2,'Gem','gem','cli',$3,'gemini-3.8-flash')", acpBot, ws, bots.AgyACPProvider)
	exec("INSERT INTO environments(bot_id,driver,env_id,status) VALUES($1,'docker','oc-id','running'),($2,'docker','acp-id','running')", endpointBot, acpBot)
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{4}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	run := &engine.SummaryRun{SystemPrompt: "SUMMARY-RULES", Prompt: "GROUP-MESSAGES", Model: "qwen2.5:1.5b", Effort: ""}

	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(endpointBot)})
	if err != nil {
		t.Fatal(err)
	}
	computer := &summaryComputer{}
	var text strings.Builder
	session := engine.Session{WorkspaceID: ws, BotID: endpointBot, ConversationID: conversation, TurnID: uuid.New(), Bot: config, Summary: run}
	if err := runCLITurn(ctx, pool, q, ring, computer, session, func(ev engine.Event) error {
		text.WriteString(ev.Text)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if computer.endpointCalls != 1 || computer.model != "qwen2.5:1.5b" || computer.resume != "" {
		t.Fatalf("calls=%d model=%q resume=%q", computer.endpointCalls, computer.model, computer.resume)
	}
	if !computer.options.Summary || computer.options.SystemPrompt != "SUMMARY-RULES" || computer.prompt != "GROUP-MESSAGES" {
		t.Fatalf("options=%+v prompt=%q", computer.options, computer.prompt)
	}
	if strings.Contains(computer.prompt, "botbox-computer") || text.String() != "Ship on Friday." {
		t.Fatalf("summary run carried turn guidance or lost text: %q / %q", computer.prompt, text.String())
	}
	var sessions int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM bot_sessions WHERE bot_id=$1", endpointBot).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Fatal("summary run saved a CLI session")
	}
	// A summary run without input never reaches the computer.
	empty := session
	empty.Summary = &engine.SummaryRun{Model: "qwen2.5:1.5b"}
	if err := runCLITurn(ctx, pool, q, ring, computer, empty, func(engine.Event) error { return nil }); err == nil || computer.endpointCalls != 1 {
		t.Fatal("empty summary prompt reached the computer")
	}

	// agy over ACP has no system prompt option and gets no computer tools.
	acpConfig, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(acpBot)})
	if err != nil {
		t.Fatal(err)
	}
	computer = &summaryComputer{}
	acpRun := &engine.SummaryRun{SystemPrompt: "SUMMARY-RULES", Prompt: "GROUP-MESSAGES", Model: "gemini-3.8-flash-lite"}
	if err := runCLITurn(ctx, pool, q, nil, computer, engine.Session{WorkspaceID: ws, BotID: acpBot, ConversationID: conversation, TurnID: uuid.New(), Bot: acpConfig, Summary: acpRun}, func(engine.Event) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if computer.acpCalls != 1 || computer.acpTools || computer.resume != "" || computer.model != "gemini-3.8-flash-lite" {
		t.Fatalf("ACP calls=%d tools=%t resume=%q model=%q", computer.acpCalls, computer.acpTools, computer.resume, computer.model)
	}
	if !strings.HasPrefix(computer.prompt, "SUMMARY-RULES") || !strings.Contains(computer.prompt, "GROUP-MESSAGES") {
		t.Fatalf("ACP prompt=%q", computer.prompt)
	}
}
