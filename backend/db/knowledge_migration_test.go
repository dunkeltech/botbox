// SPDX-License-Identifier: AGPL-3.0-only

package migrations_test

import (
	"errors"
	"strings"
	"testing"

	migrations "github.com/dunkeltech/botbox/backend/db"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestWorkspaceKnowledgeMigration(t *testing.T) {
	pool := pgtest.OpenAt(t, 58)
	ctx := t.Context()
	ws, user, bot := seedWorkspace(t, ctx, pool, "knowledge")
	otherWS, otherUser, otherBot := seedWorkspace(t, ctx, pool, "knowledge-other")
	chat, message := uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO conversations (id, workspace_id, user_id, bot_id) VALUES ($1, $2, $3, $4)`, chat, ws, user, bot)
	exec(`INSERT INTO messages (id, workspace_id, conversation_id, sender_type, sender_user_id, kind, content)
		VALUES ($1, $2, $3, 'user', $4, 'text', 'Before the upgrade')`, message, ws, chat, user)
	if err := migrations.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("upgrade populated database: %v", err)
	}

	var policy string
	if err := pool.QueryRow(ctx, `SELECT knowledge_bot_policy FROM workspaces WHERE id = $1`, ws).Scan(&policy); err != nil || policy != "suggest" {
		t.Fatalf("policy of an existing workspace = %q %v, want suggest", policy, err)
	}

	turn, entry, byBot, suggestion := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO bot_turns (id, workspace_id, bot_id, conversation_id, message_id) VALUES ($1, $2, $3, $4, $5)`, turn, ws, bot, chat, message)
	insertEntry := `INSERT INTO knowledge_entries (id, workspace_id, title, content, token_estimate, author_user_id, author_bot_id) VALUES ($1, $2, $3, $4, 1, $5, $6)`
	exec(insertEntry, entry, ws, "Deploys", "On Tuesday.", user, nil)
	exec(insertEntry, byBot, ws, "Mail", "Wait.", nil, bot)
	exec(`INSERT INTO knowledge_revisions (workspace_id, entry_id, version, action, title, content, mode, author_bot_id) VALUES ($1, $2, 1, 'created', 'Mail', 'Wait.', 'on_demand', $3)`, ws, byBot, bot)
	insertSuggestion := `INSERT INTO knowledge_suggestions (id, workspace_id, entry_id, base_version, title, content, reason, digest, bot_id, conversation_id, turn_id)
		VALUES ($1, $2, $3, $4, 'Deploys', 'On Thursday.', 'Jan said so.', $5, $6, $7, $8)`
	exec(insertSuggestion, suggestion, ws, entry, 1, "a", bot, chat, turn)
	exec(`INSERT INTO knowledge_reads (workspace_id, turn_id, entry_id, bot_id) VALUES ($1, $2, $3, $4)`, ws, turn, entry, bot)
	exec(`INSERT INTO messages (workspace_id, conversation_id, sender_type, sender_bot_id, kind, content) VALUES ($1, $2, 'bot', $3, 'knowledge_suggestion', 'x')`, ws, chat, bot)

	for name, tc := range map[string]struct {
		sql  string
		args []any
	}{
		"blank title":              {insertEntry, []any{uuid.New(), ws, " ", "Text", user, nil}},
		"long title":               {insertEntry, []any{uuid.New(), ws, strings.Repeat("t", 161), "Text", user, nil}},
		"long content":             {insertEntry, []any{uuid.New(), ws, "Title", strings.Repeat("t", 4001), user, nil}},
		"no author":                {insertEntry, []any{uuid.New(), ws, "Title", "Text", nil, nil}},
		"two authors":              {insertEntry, []any{uuid.New(), ws, "Title", "Text", user, bot}},
		"author of another tenant": {insertEntry, []any{uuid.New(), ws, "Title", "Text", otherUser, nil}},
		"bot of another tenant":    {insertEntry, []any{uuid.New(), ws, "Title", "Text", nil, otherBot}},
		"unknown mode":             {`UPDATE knowledge_entries SET mode = 'sometimes' WHERE id = $1`, []any{entry}},
		"unknown policy":           {`UPDATE workspaces SET knowledge_bot_policy = 'anything' WHERE id = $1`, []any{ws}},
		"same pending suggestion":  {insertSuggestion, []any{uuid.New(), ws, entry, 1, "a", bot, chat, turn}},
		"entry of another tenant":  {insertSuggestion, []any{uuid.New(), otherWS, entry, 1, "b", otherBot, chat, turn}},
		"change without a version": {insertSuggestion, []any{uuid.New(), ws, entry, nil, "c", bot, chat, turn}},
		"approved without entry":   {`UPDATE knowledge_suggestions SET status = 'approved', decided_at = now() WHERE id = $1`, []any{suggestion}},
		"read of another tenant":   {`INSERT INTO knowledge_reads (workspace_id, turn_id, entry_id, bot_id) VALUES ($1, $2, $3, $4)`, []any{otherWS, turn, entry, otherBot}},
	} {
		t.Run(name, func(t *testing.T) {
			var pgErr *pgconn.PgError
			if _, err := pool.Exec(ctx, tc.sql, tc.args...); !errors.As(err, &pgErr) || pgErr.Code[:2] != "23" && pgErr.Code != "22001" {
				t.Fatalf("err = %v, want a constraint violation", err)
			}
		})
	}

	count := func(table string) int {
		t.Helper()
		var n int
		// #nosec G202 -- table names are constants of this test.
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE workspace_id = $1", ws).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Entries of a deleted bot stay and keep its ID. Its open suggestions go.
	exec(`DELETE FROM bots WHERE id = $1`, bot)
	var author uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT author_bot_id FROM knowledge_entries WHERE id = $1`, byBot).Scan(&author); err != nil || author != bot {
		t.Fatalf("author after bot deletion = %v %v", author, err)
	}
	if count("knowledge_suggestions") != 0 || count("knowledge_reads") != 0 || count("knowledge_revisions") != 1 {
		t.Fatal("bot deletion must remove its suggestions and reads, and keep revisions")
	}
	exec(`DELETE FROM knowledge_entries WHERE id = $1`, byBot)
	if count("knowledge_revisions") != 0 {
		t.Fatal("revisions survived their entry")
	}
	exec(`DELETE FROM workspaces WHERE id = $1`, ws)
	if count("knowledge_entries") != 0 {
		t.Fatal("entries survived their workspace")
	}
}
