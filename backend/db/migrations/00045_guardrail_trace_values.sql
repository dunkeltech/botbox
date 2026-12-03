-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
CREATE TABLE llm_guardrail_trace_values (
    workspace_id UUID NOT NULL,
    conversation_id UUID NOT NULL,
    bot_id UUID NOT NULL,
    fingerprint BYTEA NOT NULL CHECK (octet_length(fingerprint) = 32),
    PRIMARY KEY (workspace_id, conversation_id, bot_id, fingerprint),
    FOREIGN KEY (workspace_id, conversation_id) REFERENCES conversations (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots (workspace_id, id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE llm_guardrail_trace_values;
