// SPDX-License-Identifier: AGPL-3.0-only

package migrations_test

import (
	"strings"
	"testing"

	migrations "github.com/dunkeltech/botbox/backend/db"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
)

func TestRoleTemplatesMigration(t *testing.T) {
	pool := pgtest.OpenAt(t, 59)
	ctx := t.Context()
	ws, _, bot := seedWorkspace(t, ctx, pool, "roles")
	other, _, _ := seedWorkspace(t, ctx, pool, "roles-other")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`UPDATE bots SET description = 'Kept' WHERE id = $1`, bot)
	if err := migrations.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("upgrade populated database: %v", err)
	}
	var description, addition string
	var template *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT description, role_addition, role_template_id FROM bots WHERE id = $1`, bot).Scan(&description, &addition, &template); err != nil || description != "Kept" || addition != "" || template != nil {
		t.Fatalf("existing bot = %q %q %v %v, want its own role without a template", description, addition, template, err)
	}

	const insert = `INSERT INTO role_templates (id, workspace_id, name, content) VALUES ($1, $2, $3, $4)`
	mine, foreign := uuid.New(), uuid.New()
	exec(insert, mine, ws, "Odoo developer", "Build modules.")
	// Names are unique in one workspace only.
	exec(insert, foreign, other, "Odoo developer", "Build modules.")
	exec(`UPDATE bots SET role_template_id = $2, role_addition = 'IMAP' WHERE id = $1`, bot, mine)

	for name, tc := range map[string]struct {
		sql  string
		args []any
	}{
		"blank name":                    {insert, []any{uuid.New(), ws, "  ", "Text"}},
		"long name":                     {insert, []any{uuid.New(), ws, strings.Repeat("n", 81), "Text"}},
		"same name in other case":       {insert, []any{uuid.New(), ws, "ODOO developer", "Text"}},
		"blank content":                 {insert, []any{uuid.New(), ws, "Ops", " "}},
		"long content":                  {insert, []any{uuid.New(), ws, "Ops", strings.Repeat("t", 4001)}},
		"template of another workspace": {`UPDATE bots SET role_template_id = $2 WHERE id = $1`, []any{bot, foreign}},
		"addition without template":     {`UPDATE bots SET role_template_id = NULL WHERE id = $1`, []any{bot}},
		"long addition":                 {`UPDATE bots SET role_addition = $2 WHERE id = $1`, []any{bot, strings.Repeat("t", 4001)}},
		"delete used template":          {`DELETE FROM role_templates WHERE id = $1`, []any{mine}},
	} {
		if _, err := pool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Errorf("%s: want a constraint error", name)
		}
	}
	// A workspace with linked bots must stay deletable.
	exec(`DELETE FROM workspaces WHERE id = $1`, ws)
}
