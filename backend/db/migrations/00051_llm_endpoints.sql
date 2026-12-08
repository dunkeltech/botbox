-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Workspace-registered OpenAI-compatible model servers, such as LM Studio or
-- Ollama, that Pi bots reach only through their egress worker (ADR-0059).
-- The optional API key is an envelope like mcp_servers and is never returned.
CREATE TABLE llm_endpoints (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name VARCHAR(100) NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 100),
    base_url VARCHAR(512) NOT NULL CHECK (base_url ~ '^https?://[^/?#@[:space:]]+(/[^?#[:space:]]*)?$'),
    kek_id VARCHAR(64) NOT NULL DEFAULT '',
    wrapped_dek BYTEA,
    encrypted_value BYTEA,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, name),
    CONSTRAINT llm_endpoints_api_key_envelope_check CHECK (
        (kek_id = '' AND wrapped_dek IS NULL AND encrypted_value IS NULL)
        OR (kek_id <> '' AND wrapped_dek IS NOT NULL AND encrypted_value IS NOT NULL)
    )
);

-- NO ACTION (not RESTRICT) defers the check to the end of the statement, so a
-- workspace delete can cascade to bots and endpoints together, while a direct
-- endpoint delete still fails while a bot uses it.
ALTER TABLE bots
    ADD COLUMN llm_endpoint_id UUID,
    ADD COLUMN llm_context_window INTEGER,
    ADD COLUMN llm_image_input BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT bots_llm_endpoint_fk FOREIGN KEY (workspace_id, llm_endpoint_id)
        REFERENCES llm_endpoints(workspace_id, id) ON DELETE NO ACTION,
    ADD CONSTRAINT bots_llm_endpoint_provider_check
        CHECK ((llm_provider = 'openai-compatible') = (llm_endpoint_id IS NOT NULL)),
    ADD CONSTRAINT bots_llm_context_window_check
        CHECK (llm_context_window IS NULL OR (llm_provider = 'openai-compatible' AND llm_context_window BETWEEN 2048 AND 2000000)),
    ADD CONSTRAINT bots_llm_image_input_check
        CHECK (NOT llm_image_input OR llm_provider = 'openai-compatible');

CREATE INDEX bots_llm_endpoint_idx ON bots (workspace_id, llm_endpoint_id) WHERE llm_endpoint_id IS NOT NULL;
