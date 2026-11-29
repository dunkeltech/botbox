-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Earlier workspace credentials had no per-bot grant, so they require a fresh
-- approval before the proxy can use them.
ALTER TABLE workspace_secrets
    ADD COLUMN gitea_bot_id UUID,
    ADD FOREIGN KEY (workspace_id, gitea_bot_id) REFERENCES bots(workspace_id, id) ON DELETE CASCADE,
    ADD CHECK (gitea_bot_id IS NULL OR adapter_id IN ('gitea_api', 'gitea_git'));

CREATE UNIQUE INDEX workspace_secrets_gitea_bot_origin_adapter
    ON workspace_secrets (workspace_id, gitea_bot_id, domain_match, adapter_id)
    WHERE gitea_bot_id IS NOT NULL;

DROP TABLE gitea_workspace_secret_blocks;
