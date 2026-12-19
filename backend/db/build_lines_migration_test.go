// SPDX-License-Identifier: AGPL-3.0-only

package migrations_test

import (
	"strings"
	"testing"

	migrations "github.com/dunkeltech/botbox/backend/db"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
)

func TestBuildLinesMigration(t *testing.T) {
	pool := pgtest.OpenAt(t, 60)
	ctx := t.Context()
	ws, _, bot := seedWorkspace(t, ctx, pool, "lines")
	other, _, foreignBot := seedWorkspace(t, ctx, pool, "lines-other")
	if err := migrations.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("upgrade populated database: %v", err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	group := func(workspace uuid.UUID) uuid.UUID {
		id := uuid.New()
		exec(`INSERT INTO conversations (id, workspace_id, type, name) VALUES ($1, $2, 'group', 'line')`, id, workspace)
		return id
	}
	const insert = `INSERT INTO build_lines (id, workspace_id, conversation_id, name, git_origin, project_path, definition, run_time_limit_minutes, max_parallel_runs)
		VALUES ($1, $2, $3, $4, 'https://gitlab.com:443', 'odoo/addons', $5, $6, $7)`
	line, chat, foreignChat := uuid.New(), group(ws), group(other)
	exec(insert, line, ws, chat, "Feature delivery", `{}`, 480, 2)
	exec(`INSERT INTO build_line_bots (workspace_id, line_id, bot_id, role_key, position) VALUES ($1, $2, $3, 'dev', 0)`, ws, line, bot)

	for name, tc := range map[string]struct {
		sql  string
		args []any
	}{
		"same name in other case":      {insert, []any{uuid.New(), ws, group(ws), "FEATURE delivery", `{}`, 480, 2}},
		"blank name":                   {insert, []any{uuid.New(), ws, group(ws), " ", `{}`, 480, 2}},
		"long name":                    {insert, []any{uuid.New(), ws, group(ws), strings.Repeat("n", 81), `{}`, 480, 2}},
		"definition not an object":     {insert, []any{uuid.New(), ws, group(ws), "B", `[]`, 480, 2}},
		"short time limit":             {insert, []any{uuid.New(), ws, group(ws), "B", `{}`, 9, 2}},
		"no parallel runs":             {insert, []any{uuid.New(), ws, group(ws), "B", `{}`, 480, 0}},
		"second line in one chat":      {insert, []any{uuid.New(), ws, chat, "B", `{}`, 480, 2}},
		"chat of another workspace":    {insert, []any{uuid.New(), ws, foreignChat, "B", `{}`, 480, 2}},
		"bot of another workspace":     {`INSERT INTO build_line_bots (workspace_id, line_id, bot_id, role_key, position) VALUES ($1, $2, $3, 'dev', 1)`, []any{ws, line, foreignBot}},
		"blank label":                  {`UPDATE build_lines SET auto_label = ' ' WHERE id = $1`, []any{line}},
		"long label":                   {`UPDATE build_lines SET auto_label = $2 WHERE id = $1`, []any{line, strings.Repeat("l", 101)}},
		"chat deleted while line uses": {`DELETE FROM conversations WHERE id = $1`, []any{chat}},
	} {
		if _, err := pool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Errorf("%s: want a constraint error", name)
		}
	}

	// A deleted bot leaves the line, and the workspace stays deletable.
	exec(`DELETE FROM bots WHERE id = $1`, bot)
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM build_line_bots WHERE line_id = $1`, line).Scan(&left); err != nil || left != 0 {
		t.Fatalf("bots of the line after delete = %d %v, want 0", left, err)
	}
	exec(`DELETE FROM workspaces WHERE id = $1`, ws)
}
