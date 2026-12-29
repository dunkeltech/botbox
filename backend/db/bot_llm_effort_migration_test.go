// SPDX-License-Identifier: AGPL-3.0-only

package migrations_test

import (
	"testing"

	migrations "github.com/dunkeltech/botbox/backend/db"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
)

func TestBotLlmEffortMigration(t *testing.T) {
	pool := pgtest.OpenAt(t, 64)
	ctx := t.Context()
	_, _, bot := seedWorkspace(t, ctx, pool, "effort")
	if err := migrations.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("upgrade populated database: %v", err)
	}
	var effort *string
	if err := pool.QueryRow(ctx, `SELECT llm_effort FROM bots WHERE id = $1`, bot).Scan(&effort); err != nil || effort != nil {
		t.Fatalf("existing bot effort = %v %v, want none", effort, err)
	}
	const update = `UPDATE bots SET llm_effort = $2 WHERE id = $1`
	for _, level := range []string{"low", "medium", "high", "xhigh", "max"} {
		if _, err := pool.Exec(ctx, update, bot, level); err != nil {
			t.Errorf("%s: %v", level, err)
		}
	}
	// The API stores the default as NULL, never as a word.
	for _, level := range []string{"", "default", "HIGH", "minimal"} {
		if _, err := pool.Exec(ctx, update, bot, level); err == nil {
			t.Errorf("%q: want a constraint error", level)
		}
	}
}
