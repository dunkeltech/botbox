-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Structural profiles of model requests for the context usage view
-- (ADR-0060). The egress worker writes one per admitted request of a chat
-- turn. A profile holds sizes, counts and validated tool names only, never
-- prompt text. It lives as long as its usage record and turn.
CREATE TABLE model_request_contexts (
    workspace_id UUID NOT NULL,
    request_id UUID NOT NULL,
    bot_id UUID NOT NULL,
    turn_id UUID NOT NULL,
    protocol TEXT NOT NULL CHECK (protocol IN (
        'anthropic_messages', 'openai_chat', 'openai_responses', 'gemini', 'cloud_code', 'unknown'
    )),
    model TEXT NOT NULL CHECK (char_length(model) BETWEEN 1 AND 200),
    extended_context BOOLEAN NOT NULL DEFAULT false,
    message_count INTEGER NOT NULL CHECK (message_count >= 0),
    tool_count INTEGER NOT NULL CHECK (tool_count >= 0),
    -- Tool lists are capped, so a valid profile stays far below this bound.
    profile JSONB NOT NULL CHECK (jsonb_typeof(profile) = 'object' AND octet_length(profile::text) <= 65536),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, request_id),
    FOREIGN KEY (workspace_id, request_id)
        REFERENCES usage_records (workspace_id, request_id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, turn_id, bot_id)
        REFERENCES bot_turns (workspace_id, id, bot_id) ON DELETE CASCADE
);

CREATE INDEX model_request_contexts_turn
    ON model_request_contexts (workspace_id, turn_id, created_at DESC);

-- Anthropic reports cache writes apart from reads. Both stay part of
-- input_tokens; this column only lets the context view show them separately.
ALTER TABLE usage_records
    ADD COLUMN cache_write_tokens BIGINT NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0);

-- Byte sizes of the sections bot.Box adds to a turn's CLI prompt, such as the
-- identity, memory or group brief. Sizes only, like the request profiles.
ALTER TABLE bot_turns
    ADD COLUMN prompt_sections JSONB CHECK (
        prompt_sections IS NULL
        OR (jsonb_typeof(prompt_sections) = 'object' AND octet_length(prompt_sections::text) <= 4096)
    );
