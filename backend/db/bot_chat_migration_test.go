// SPDX-License-Identifier: AGPL-3.0-only

package migrations_test

import (
	"testing"

	migrations "github.com/dunkeltech/botbox/backend/db"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestMultipleBotChatsMigrationPreservesLegacyDM(t *testing.T) {
	pool := pgtest.OpenAt(t, 46)
	ctx := t.Context()
	ws, user, bot, chat := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, fixture := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id,email,password_hash,display_name) VALUES ($1,'chat@example.test','fixture','Human')`, []any{user}},
		{`INSERT INTO workspaces (id,name,slug) VALUES ($1,'Workspace','workspace')`, []any{ws}},
		{`INSERT INTO workspace_members (workspace_id,user_id,role) VALUES ($1,$2,'owner')`, []any{ws, user}},
		{`INSERT INTO bots (id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model)
		  VALUES ($1,$2,'Atlas','atlas','cli','openrouter','test/model')`, []any{bot, ws}},
		{`INSERT INTO conversations (id,workspace_id,user_id,bot_id) VALUES ($1,$2,$3,$4)`, []any{chat, ws, user, bot}},
		{`INSERT INTO bot_sessions (workspace_id,bot_id,conversation_id,runner,external_session_id)
		  VALUES ($1,$2,$3,'pi','legacy-session')`, []any{ws, bot, chat}},
		{`INSERT INTO messages (workspace_id,conversation_id,sender_type,sender_user_id,kind,content)
		  VALUES ($1,$2,'user',$3,'text','Legacy message')`, []any{ws, chat, user}},
	} {
		if _, err := pool.Exec(ctx, fixture.sql, fixture.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrations.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}

	pgID := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	q := db.New(pool)
	scope := db.OpenDirectMessageParams{WorkspaceID: pgID(ws), UserID: pgID(user), BotID: pgID(bot)}
	opened, err := q.OpenDirectMessage(ctx, scope)
	if err != nil || opened.ID != pgID(chat) || !opened.IsDefaultDm {
		t.Fatalf("reopened=%+v err=%v", opened, err)
	}
	session, err := q.GetBotSession(ctx, db.GetBotSessionParams{WorkspaceID: pgID(ws), BotID: pgID(bot), ConversationID: opened.ID})
	if err != nil || session.ExternalSessionID != "legacy-session" {
		t.Fatalf("session=%+v err=%v", session, err)
	}
	msgs, err := q.ListChatMessages(ctx, db.ListChatMessagesParams{
		WorkspaceID: pgID(ws), ConversationID: opened.ID, BeforePosition: 10, PageLimit: 10,
	})
	if err != nil || len(msgs) != 1 || msgs[0].Content != "Legacy message" {
		t.Fatalf("messages=%+v err=%v", msgs, err)
	}
}
