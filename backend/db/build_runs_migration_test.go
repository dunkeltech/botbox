// SPDX-License-Identifier: AGPL-3.0-only

package migrations_test

import (
	"testing"

	migrations "github.com/dunkeltech/botbox/backend/db"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
)

func TestBuildRunsMigration(t *testing.T) {
	pool := pgtest.OpenAt(t, 61)
	ctx := t.Context()
	ws, _, bot := seedWorkspace(t, ctx, pool, "runs")
	other, _, _ := seedWorkspace(t, ctx, pool, "runs-other")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	chat, line := uuid.New(), uuid.New()
	exec(`INSERT INTO conversations (id, workspace_id, type, name) VALUES ($1, $2, 'group', 'line')`, chat, ws)
	exec(`INSERT INTO build_lines (id, workspace_id, conversation_id, name, gitlab_origin, project_path, definition, run_time_limit_minutes, max_parallel_runs)
		VALUES ($1, $2, $3, 'Line', 'https://gitlab.com:443', 'a/b', '{}', 60, 1)`, line, ws, chat)
	if err := migrations.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("upgrade populated database: %v", err)
	}
	var origin, provider string
	if err := pool.QueryRow(ctx, `SELECT git_origin, git_provider FROM build_lines WHERE id = $1`, line).Scan(&origin, &provider); err != nil || origin != "https://gitlab.com:443" || provider != "gitlab" {
		t.Fatalf("existing line = %q %q %v", origin, provider, err)
	}
	const insert = `INSERT INTO build_runs (id, workspace_id, line_id, conversation_id, issue_number, issue_title, issue_url, definition, time_limit_minutes, status, wait_reason)
		VALUES ($1, $2, $3, $4, $5, 't', 'u', '{}', 60, $6, $7)`
	run := uuid.New()
	exec(insert, run, ws, line, chat, 1, "running", "")
	exec(insert, uuid.New(), ws, line, chat, 2, "succeeded", "")
	// A finished run does not block a new one for the same issue.
	exec(insert, uuid.New(), ws, line, chat, 2, "queued", "")
	exec(`INSERT INTO build_run_sessions (workspace_id, run_id, bot_id, runner, external_session_id) VALUES ($1, $2, $3, 'claude', 's')`, ws, run, bot)
	exec(`INSERT INTO build_run_subtasks (workspace_id, run_id, visit, position, title, instructions, branch, bot_id) VALUES ($1, $2, 1, 0, 'a', 'x', 'b', $3)`, ws, run, bot)
	foreignChat := uuid.New()
	exec(`INSERT INTO conversations (id, workspace_id, type, name) VALUES ($1, $2, 'group', 'x')`, foreignChat, other)
	for name, tc := range map[string]struct {
		sql  string
		args []any
	}{
		"second active run of an issue":   {insert, []any{uuid.New(), ws, line, chat, 1, "waiting", "question"}},
		"unknown status":                  {insert, []any{uuid.New(), ws, line, chat, 3, "paused", ""}},
		"unknown wait reason":             {insert, []any{uuid.New(), ws, line, chat, 4, "waiting", "lunch"}},
		"issue zero":                      {insert, []any{uuid.New(), ws, line, chat, 0, "queued", ""}},
		"chat of another workspace":       {insert, []any{uuid.New(), ws, line, foreignChat, 5, "queued", ""}},
		"line of another workspace":       {insert, []any{uuid.New(), other, line, foreignChat, 6, "queued", ""}},
		"unknown gate state":              {`INSERT INTO build_run_gates (workspace_id, run_id, visit, step_key, gate_type, status) VALUES ($1, $2, 1, 's', 'ci_jobs', 'maybe')`, []any{ws, run}},
		"question without text":           {`INSERT INTO build_run_questions (workspace_id, run_id, visit, bot_id, turn_id, question) VALUES ($1, $2, 1, $3, gen_random_uuid(), ' ')`, []any{ws, run, bot}},
		"answer without time":             {`INSERT INTO build_run_questions (workspace_id, run_id, visit, bot_id, turn_id, question, answer) VALUES ($1, $2, 1, $3, gen_random_uuid(), 'q', 'a')`, []any{ws, run, bot}},
		"token of another workspace":      {`UPDATE build_lines SET git_token_secret_id = gen_random_uuid() WHERE id = $1`, []any{line}},
		"unknown provider":                {`UPDATE build_lines SET git_provider = 'svn' WHERE id = $1`, []any{line}},
		"second pending approval":         {`INSERT INTO build_run_decisions (workspace_id, run_id, visit, sha) VALUES ($1, $2, 1, 'a'), ($1, $2, 1, 'b')`, []any{ws, run}},
		"part without title":              {`INSERT INTO build_run_subtasks (workspace_id, run_id, visit, position, title, instructions, branch) VALUES ($1, $2, 1, 1, ' ', 'x', 'b')`, []any{ws, run}},
		"two parts at one place":          {`INSERT INTO build_run_subtasks (workspace_id, run_id, visit, position, title, instructions, branch) VALUES ($1, $2, 1, 0, 'b', 'x', 'b')`, []any{ws, run}},
		"part of another workspace's run": {`INSERT INTO build_run_subtasks (workspace_id, run_id, visit, position, title, instructions, branch) VALUES ($1, $2, 1, 5, 'c', 'x', 'b')`, []any{other, run}},
		"result of an unknown part":       {`INSERT INTO build_run_results (workspace_id, run_id, visit, subtask_id, turn_id, bot_id, kind, payload) VALUES ($1, $2, 1, gen_random_uuid(), gen_random_uuid(), $3, 'result', '{}')`, []any{ws, run, bot}},
	} {
		if _, err := pool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Errorf("%s: want a constraint error", name)
		}
	}
	// The chat cannot be deleted while the line exists, but the workspace can.
	if _, err := pool.Exec(ctx, `DELETE FROM conversations WHERE id = $1`, chat); err == nil {
		t.Error("deleted the chat of a line with runs")
	}
	exec(`DELETE FROM workspaces WHERE id = $1`, ws)
}
