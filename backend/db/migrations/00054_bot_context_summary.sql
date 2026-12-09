-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Model summaries of older group messages (ADR-0062). A bot can name a
-- lighter model of its own provider for them, such as Haiku for a bot that
-- runs Opus. No summary model keeps the copied summary of ADR-0015.
ALTER TABLE bots
    ADD COLUMN summary_model VARCHAR(100)
        CHECK (summary_model IS NULL OR char_length(btrim(summary_model)) BETWEEN 1 AND 100),
    ADD COLUMN summary_effort TEXT
        CHECK (summary_effort IS NULL OR summary_effort IN ('low', 'medium', 'high')),
    ADD CONSTRAINT bots_summary_effort_model_check
        CHECK (summary_effort IS NULL OR summary_model IS NOT NULL);

-- One running summary per bot and group. It covers the group messages up to
-- through_position and survives a CLI session reset, which is when a fresh
-- session needs it. Only sizes and positions describe it outside this row.
CREATE TABLE bot_conversation_summaries (
    workspace_id UUID NOT NULL,
    bot_id UUID NOT NULL,
    conversation_id UUID NOT NULL,
    summary TEXT NOT NULL CHECK (octet_length(summary) BETWEEN 1 AND 8192),
    through_position BIGINT NOT NULL CHECK (through_position > 0),
    model VARCHAR(200) NOT NULL CHECK (char_length(model) BETWEEN 1 AND 200),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, bot_id, conversation_id),
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, conversation_id) REFERENCES conversations (workspace_id, id) ON DELETE CASCADE
);

CREATE TRIGGER bot_conversation_summaries_member_bot
    BEFORE INSERT OR UPDATE OF bot_id, conversation_id ON bot_conversation_summaries
    FOR EACH ROW EXECUTE FUNCTION enforce_turn_bot_membership();

-- Summary requests are metered on the turn that needed them, so group budgets
-- count them, but they are not part of the bot's own context.
ALTER TABLE usage_records
    ADD COLUMN purpose TEXT NOT NULL DEFAULT 'turn' CHECK (purpose IN ('turn', 'summary'));

-- Set only while the API runs a summary in the bot's computer. Admission then
-- meters requests for this model as summary usage and admits it where the
-- provider route otherwise pins the bot's own model. The sandbox cannot set it.
ALTER TABLE bot_turns
    ADD COLUMN summary_model VARCHAR(100)
        CHECK (summary_model IS NULL OR char_length(btrim(summary_model)) BETWEEN 1 AND 100);
