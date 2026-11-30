-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
ALTER TABLE bot_mcp_assignments
    ADD COLUMN kek_id VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN wrapped_dek BYTEA,
    ADD COLUMN encrypted_value BYTEA,
    ADD CONSTRAINT bot_mcp_assignment_credential_envelope CHECK (
        (kek_id = '' AND wrapped_dek IS NULL AND encrypted_value IS NULL)
        OR (kek_id <> '' AND wrapped_dek IS NOT NULL AND encrypted_value IS NOT NULL)
    );
