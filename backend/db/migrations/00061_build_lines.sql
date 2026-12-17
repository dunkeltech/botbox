-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Reusable setups that turn an issue into a merge request (ADR-0070).

CREATE TABLE build_lines (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    -- No cascade: the chat of a line must not disappear while bots work in it.
    conversation_id UUID NOT NULL,
    name VARCHAR(80) NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 80),
    gitlab_origin VARCHAR(512) NOT NULL,
    project_path VARCHAR(255) NOT NULL,
    -- One document, because a run copies roles, steps and gates as a whole.
    definition JSONB NOT NULL CHECK (jsonb_typeof(definition) = 'object'),
    run_budget_micros BIGINT CHECK (run_budget_micros > 0),
    run_time_limit_minutes INT NOT NULL CHECK (run_time_limit_minutes BETWEEN 10 AND 10080),
    max_parallel_runs INT NOT NULL CHECK (max_parallel_runs BETWEEN 1 AND 20),
    version INT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_by_user_id UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, conversation_id),
    FOREIGN KEY (workspace_id, conversation_id) REFERENCES conversations (workspace_id, id)
);

CREATE UNIQUE INDEX build_lines_name ON build_lines (workspace_id, lower(name));

-- Bots are rows and not part of the document, so a deleted bot leaves its lines.
CREATE TABLE build_line_bots (
    workspace_id UUID NOT NULL,
    line_id UUID NOT NULL,
    bot_id UUID NOT NULL,
    role_key VARCHAR(32) NOT NULL,
    position INT NOT NULL CHECK (position >= 0),
    PRIMARY KEY (workspace_id, line_id, bot_id),
    FOREIGN KEY (workspace_id, line_id) REFERENCES build_lines (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX build_line_bots_bot ON build_line_bots (workspace_id, bot_id);
