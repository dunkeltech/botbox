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

func TestGitChangeSnapshotsMigrationUpAndConstraints(t *testing.T) {
	pool := pgtest.OpenAt(t, 47)
	ctx := t.Context()
	if err := migrations.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("MigrateUp to 48: %v", err)
	}

	ws, user, bot, chat, msgID, snapID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, fixture := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id,email,password_hash,display_name) VALUES ($1,'git@example.test','fixture','Human')`, []any{user}},
		{`INSERT INTO workspaces (id,name,slug) VALUES ($1,'Workspace','workspace')`, []any{ws}},
		{`INSERT INTO workspace_members (workspace_id,user_id,role) VALUES ($1,$2,'owner')`, []any{ws, user}},
		{`INSERT INTO bots (id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model)
		  VALUES ($1,$2,'Atlas','atlas','cli','openrouter','test/model')`, []any{bot, ws}},
		{`INSERT INTO conversations (id,workspace_id,user_id,bot_id) VALUES ($1,$2,$3,$4)`, []any{chat, ws, user, bot}},
		{`INSERT INTO messages (id,workspace_id,conversation_id,sender_type,sender_user_id,kind,content)
		  VALUES ($1,$2,$3,'user',$4,'text','Update fetchmail')`, []any{msgID, ws, chat, user}},
	} {
		if _, err := pool.Exec(ctx, fixture.sql, fixture.args...); err != nil {
			t.Fatalf("insert fixture: %v", err)
		}
	}

	pgID := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	q := db.New(pool)
	turn, err := q.CreateBotTurn(ctx, db.CreateBotTurnParams{
		WorkspaceID: pgID(ws), BotID: pgID(bot), ConversationID: pgID(chat), MessageID: pgID(msgID),
	})
	if err != nil {
		t.Fatalf("CreateBotTurn: %v", err)
	}

	snap, err := q.CreateBotTurnGitSnapshot(ctx, db.CreateBotTurnGitSnapshotParams{
		ID:             pgID(snapID),
		WorkspaceID:    pgID(ws),
		BotID:          pgID(bot),
		ConversationID: pgID(chat),
		TurnID:         turn.ID,
		RepoPath:       "/home/bot/dt_cron",
		RepoName:       "dt_cron",
		Branch:         "fix/imap-retry",
		HeadSha:        "a1b2c3d",
		BaseSha:        "0011223",
		FilesChanged:   1,
		Additions:      4,
		Deletions:      1,
		FilesJson:      []byte(`[{"path":"models/fetchmail.py","status":"modified","additions":4,"deletions":1}]`),
		UntrackedFiles: []byte(`[]`),
		DiffText:       "diff --git a/models/fetchmail.py b/models/fetchmail.py\n",
		Truncated:      false,
	})
	if err != nil || snap.ID != pgID(snapID) {
		t.Fatalf("CreateBotTurnGitSnapshot snap=%+v err=%v", snap, err)
	}

	cardMsg, err := q.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID:             pgID(uuid.New()),
		WorkspaceID:    pgID(ws),
		ConversationID: pgID(chat),
		SenderType:     "bot",
		SenderBotID:    pgID(bot),
		Kind:           "git_changes",
		Content:        "dt_cron: 1 files changed (+4 -1)",
		Metadata:       []byte(`{"snapshotId":"` + snapID.String() + `"}`),
	})
	if err != nil || cardMsg.Kind != "git_changes" {
		t.Fatalf("CreateChatMessage git_changes=%+v err=%v", cardMsg, err)
	}
}
