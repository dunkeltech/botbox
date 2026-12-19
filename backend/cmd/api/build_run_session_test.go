// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

type sessionComputer struct {
	preflightComputer
	resumed []string
}

func (d *sessionComputer) RunCLIOpenAICompatible(_ context.Context, _ compute.EnvID, _, resume, _ string, _ uint32, _ bool, emit func(engine.Event) error) error {
	d.resumed = append(d.resumed, resume)
	return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "ok", SessionID: fmt.Sprintf("session-%d", len(d.resumed))})
}

// Each build run keeps its own CLI session per bot, apart from the chat's
// session, so issues of one chat never share context (ADR-0070).
func TestBuildRunTurnsKeepTheirOwnSession(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := context.Background()
	ws, bot, endpoint, chat, line := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	runs := []uuid.UUID{uuid.New(), uuid.New()}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("INSERT INTO workspaces(id,name,slug) VALUES($1,'s','s')", ws)
	exec("INSERT INTO llm_endpoints(id,workspace_id,name,base_url) VALUES($1,$2,'LM','http://localhost:1234/v1')", endpoint, ws)
	exec(`INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model,llm_endpoint_id) VALUES($1,$2,'Local','local','cli','openai-compatible','qwen',$3)`, bot, ws, endpoint)
	exec("INSERT INTO environments(bot_id,driver,env_id,status) VALUES($1,'docker','env','running')", bot)
	exec("INSERT INTO conversations(id,workspace_id,type,name) VALUES($1,$2,'group','line')", chat, ws)
	exec("INSERT INTO conversation_members(workspace_id,conversation_id,member_type,member_id) VALUES($1,$2,'bot',$3)", ws, chat, bot)
	exec(`INSERT INTO build_lines(id,workspace_id,conversation_id,name,git_origin,project_path,definition,run_time_limit_minutes,max_parallel_runs)
		VALUES($1,$2,$3,'Line','https://gitlab.com:443','a/b','{}',60,1)`, line, ws, chat)
	for i, run := range runs {
		exec(`INSERT INTO build_runs(id,workspace_id,line_id,conversation_id,issue_number,issue_title,issue_url,definition,time_limit_minutes)
			VALUES($1,$2,$3,$4,$5,'t','u','{}',60)`, run, ws, line, chat, i+1)
	}
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(bot)})
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{4}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	computer := &sessionComputer{}
	turn := func(run uuid.UUID) {
		t.Helper()
		session := engine.Session{WorkspaceID: ws, BotID: bot, ConversationID: chat, TurnID: uuid.New(), Bot: config, RunID: run,
			Messages: []db.Message{{Content: "go"}}, ContinuationPrompt: "Issue #1"}
		if err := runCLITurn(ctx, pool, q, ring, computer, session, func(engine.Event) error { return nil }); err != nil {
			t.Fatalf("%v: %v", err, errors.Unwrap(err))
		}
	}
	turn(runs[0])
	turn(runs[0])
	turn(uuid.Nil)
	turn(runs[1])
	want := []string{"", "session-1", "", ""}
	if fmt.Sprint(computer.resumed) != fmt.Sprint(want) {
		t.Fatalf("resumed sessions = %q, want %q", computer.resumed, want)
	}
	var chatSession string
	if err := pool.QueryRow(ctx, "SELECT external_session_id FROM bot_sessions WHERE bot_id = $1", bot).Scan(&chatSession); err != nil || chatSession != "session-3" {
		t.Errorf("chat session = %q %v, want session-3", chatSession, err)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM build_run_sessions WHERE bot_id = $1", bot).Scan(&n); err != nil || n != 2 {
		t.Errorf("run sessions = %d %v, want 2", n, err)
	}
}
