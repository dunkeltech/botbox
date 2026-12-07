-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Persist bounded, secret-redacted per-turn Git snapshots so chat transcripts
-- retain what a bot changed even after later turns or sandbox stops (ADR-0056).
CREATE TABLE bot_turn_git_snapshots (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    bot_id UUID NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
    conversation_id UUID NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    turn_id UUID NOT NULL REFERENCES bot_turns(id) ON DELETE CASCADE,
    repo_path TEXT NOT NULL,
    repo_name TEXT NOT NULL,
    branch TEXT NOT NULL DEFAULT '',
    head_sha TEXT NOT NULL DEFAULT '',
    base_sha TEXT NOT NULL DEFAULT '',
    files_changed INT NOT NULL DEFAULT 0 CHECK (files_changed >= 0),
    additions INT NOT NULL DEFAULT 0 CHECK (additions >= 0),
    deletions INT NOT NULL DEFAULT 0 CHECK (deletions >= 0),
    files_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    untracked_files JSONB NOT NULL DEFAULT '[]'::jsonb,
    diff_text TEXT NOT NULL DEFAULT '',
    truncated BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX bot_turn_git_snapshots_ws_bot_id
    ON bot_turn_git_snapshots (workspace_id, bot_id, id);

CREATE INDEX bot_turn_git_snapshots_ws_conv_created
    ON bot_turn_git_snapshots (workspace_id, conversation_id, created_at DESC);

ALTER TABLE messages DROP CONSTRAINT messages_kind_check;
ALTER TABLE messages ADD CONSTRAINT messages_kind_check
    CHECK (kind IN ('text', 'tool', 'system', 'card', 'approval', 'secret_request', 'progress', 'team_status', 'memory', 'guardrail', 'git_changes'));

-- +goose Down
DELETE FROM messages WHERE kind = 'git_changes';

ALTER TABLE messages DROP CONSTRAINT messages_kind_check;
ALTER TABLE messages ADD CONSTRAINT messages_kind_check
    CHECK (kind IN ('text', 'tool', 'system', 'card', 'approval', 'secret_request', 'progress', 'team_status', 'memory', 'guardrail'));

DROP INDEX IF EXISTS bot_turn_git_snapshots_ws_conv_created;
DROP INDEX IF EXISTS bot_turn_git_snapshots_ws_bot_id;
DROP TABLE IF EXISTS bot_turn_git_snapshots;
