-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Runs take one issue through a build line (ADR-0070).

-- Lines name a Git host by provider, and bot.Box reads checks and merges with a
-- workspace secret of its own, never with a bot credential.
ALTER TABLE build_lines RENAME COLUMN gitlab_origin TO git_origin;
ALTER TABLE build_lines
    ADD COLUMN git_provider VARCHAR(16) NOT NULL DEFAULT 'gitlab' CHECK (git_provider IN ('gitlab', 'github', 'gitea')),
    ADD COLUMN git_token_secret_id UUID,
    ADD CONSTRAINT build_lines_git_token_fk FOREIGN KEY (workspace_id, git_token_secret_id)
        REFERENCES workspace_secrets (workspace_id, id) ON DELETE SET NULL (git_token_secret_id);

CREATE TABLE build_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    line_id UUID NOT NULL,
    conversation_id UUID NOT NULL,
    issue_number INT NOT NULL CHECK (issue_number > 0),
    issue_title VARCHAR(255) NOT NULL,
    issue_url VARCHAR(1024) NOT NULL,
    issue_body TEXT NOT NULL DEFAULT '' CHECK (char_length(issue_body) <= 16000),
    -- A copy, so a later edit of the line never changes a run in progress.
    definition JSONB NOT NULL CHECK (jsonb_typeof(definition) = 'object'),
    status VARCHAR(16) NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'running', 'waiting', 'succeeded', 'failed', 'cancelled')),
    wait_reason VARCHAR(32) NOT NULL DEFAULT ''
        CHECK (wait_reason IN ('', 'question', 'approval', 'attempts', 'budget', 'time', 'turn_failed', 'no_bot', 'git_host')),
    phase VARCHAR(16) NOT NULL DEFAULT 'work' CHECK (phase IN ('work', 'check', 'split', 'integrate')),
    step_key VARCHAR(32) NOT NULL DEFAULT '',
    -- Each start of a step is a new visit. Results, gates and questions belong
    -- to one visit, so an old result never passes a later check.
    visit INT NOT NULL DEFAULT 0 CHECK (visit >= 0),
    attempts JSONB NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(attempts) = 'object'),
    nudged BOOLEAN NOT NULL DEFAULT false,
    feedback TEXT NOT NULL DEFAULT '' CHECK (char_length(feedback) <= 8000),
    merge_request INT CHECK (merge_request > 0),
    branch VARCHAR(255) NOT NULL DEFAULT '',
    head_sha VARCHAR(64) NOT NULL DEFAULT '',
    budget_micros BIGINT CHECK (budget_micros > 0),
    time_limit_minutes INT NOT NULL CHECK (time_limit_minutes BETWEEN 10 AND 10080),
    deadline_at TIMESTAMPTZ,
    -- Waiting for a person does not count toward the time limit.
    waiting_since TIMESTAMPTZ,
    error_code VARCHAR(64) NOT NULL DEFAULT '',
    started_by_user_id UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, line_id) REFERENCES build_lines (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, conversation_id) REFERENCES conversations (workspace_id, id)
);

-- One issue is worked on by one run of a line at a time.
CREATE UNIQUE INDEX build_runs_active_issue ON build_runs (workspace_id, line_id, issue_number)
    WHERE status IN ('queued', 'running', 'waiting');
CREATE INDEX build_runs_active ON build_runs (status) WHERE status IN ('queued', 'running', 'waiting');
CREATE INDEX build_runs_line ON build_runs (workspace_id, line_id, created_at DESC);

CREATE TABLE build_run_turns (
    workspace_id UUID NOT NULL,
    turn_id UUID NOT NULL,
    run_id UUID NOT NULL,
    visit INT NOT NULL,
    step_key VARCHAR(32) NOT NULL,
    bot_id UUID NOT NULL,
    purpose VARCHAR(16) NOT NULL CHECK (purpose IN ('step', 'nudge', 'answer', 'split', 'subtask', 'integrate')),
    subtask_id UUID,
    PRIMARY KEY (workspace_id, turn_id),
    FOREIGN KEY (workspace_id, run_id) REFERENCES build_runs (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, turn_id) REFERENCES bot_turns (workspace_id, id) ON DELETE CASCADE
);
CREATE INDEX build_run_turns_run ON build_run_turns (workspace_id, run_id, visit);

CREATE TABLE build_run_results (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    run_id UUID NOT NULL,
    visit INT NOT NULL,
    subtask_id UUID,
    turn_id UUID NOT NULL,
    bot_id UUID NOT NULL,
    kind VARCHAR(16) NOT NULL CHECK (kind IN ('result', 'review')),
    payload JSONB NOT NULL CHECK (jsonb_typeof(payload) = 'object' AND octet_length(payload::text) <= 65536),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id, run_id) REFERENCES build_runs (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots (workspace_id, id) ON DELETE CASCADE
);
CREATE INDEX build_run_results_visit ON build_run_results (workspace_id, run_id, visit, created_at DESC);

CREATE TABLE build_run_gates (
    workspace_id UUID NOT NULL,
    run_id UUID NOT NULL,
    visit INT NOT NULL,
    step_key VARCHAR(32) NOT NULL,
    gate_type VARCHAR(32) NOT NULL,
    status VARCHAR(16) NOT NULL CHECK (status IN ('pending', 'passed', 'failed', 'error')),
    detail TEXT NOT NULL DEFAULT '' CHECK (char_length(detail) <= 2000),
    sha VARCHAR(64) NOT NULL DEFAULT '',
    checked_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, run_id, visit, gate_type),
    FOREIGN KEY (workspace_id, run_id) REFERENCES build_runs (workspace_id, id) ON DELETE CASCADE
);

CREATE TABLE build_run_events (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id UUID NOT NULL,
    run_id UUID NOT NULL,
    actor VARCHAR(100) NOT NULL,
    text VARCHAR(1000) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id, run_id) REFERENCES build_runs (workspace_id, id) ON DELETE CASCADE
);
CREATE INDEX build_run_events_run ON build_run_events (workspace_id, run_id, id DESC);

CREATE TABLE build_run_questions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    run_id UUID NOT NULL,
    visit INT NOT NULL,
    bot_id UUID NOT NULL,
    turn_id UUID NOT NULL,
    message_id UUID,
    question VARCHAR(1000) NOT NULL CHECK (char_length(btrim(question)) > 0),
    options JSONB NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(options) = 'array'),
    answer VARCHAR(2000),
    answered_by_user_id UUID REFERENCES users (id) ON DELETE SET NULL,
    answered_at TIMESTAMPTZ,
    delivered BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    CHECK ((answer IS NULL) = (answered_at IS NULL)),
    FOREIGN KEY (workspace_id, run_id) REFERENCES build_runs (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots (workspace_id, id) ON DELETE CASCADE
);
CREATE INDEX build_run_questions_run ON build_run_questions (workspace_id, run_id, visit);

-- A human_approval gate. The decision holds for one commit only.
CREATE TABLE build_run_decisions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    run_id UUID NOT NULL,
    visit INT NOT NULL,
    sha VARCHAR(64) NOT NULL DEFAULT '',
    message_id UUID,
    status VARCHAR(16) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'expired')),
    comment VARCHAR(2000) NOT NULL DEFAULT '',
    decided_by_user_id UUID REFERENCES users (id) ON DELETE SET NULL,
    decided_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, run_id) REFERENCES build_runs (workspace_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX build_run_decisions_pending ON build_run_decisions (workspace_id, run_id, visit) WHERE status = 'pending';

-- A CLI session for each run and bot, so issues of one chat never share context.
CREATE TABLE build_run_sessions (
    workspace_id UUID NOT NULL,
    run_id UUID NOT NULL,
    bot_id UUID NOT NULL,
    runner TEXT NOT NULL,
    external_session_id TEXT NOT NULL,
    PRIMARY KEY (workspace_id, run_id, bot_id),
    FOREIGN KEY (workspace_id, run_id) REFERENCES build_runs (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots (workspace_id, id) ON DELETE CASCADE
);

ALTER TABLE messages DROP CONSTRAINT messages_kind_check;
ALTER TABLE messages ADD CONSTRAINT messages_kind_check
    CHECK (kind IN ('text', 'tool', 'system', 'card', 'approval', 'secret_request', 'progress', 'team_status', 'memory', 'guardrail', 'git_changes', 'knowledge_suggestion', 'build_card'));
