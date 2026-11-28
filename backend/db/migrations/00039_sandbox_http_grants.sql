-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Explicit, one-way, port-specific HTTP grants between two bot sandboxes in the
-- same workspace, plus the sandbox_http approval kind for in-chat requests.

CREATE TABLE sandbox_http_grants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    source_bot_id UUID NOT NULL,
    destination_bot_id UUID NOT NULL,
    destination_port INT NOT NULL CHECK (
        destination_port BETWEEN 1 AND 65535
        AND destination_port NOT IN (5900, 6080, 9090, 9091, 9222)
    ),
    protocol VARCHAR(16) NOT NULL DEFAULT 'http' CHECK (protocol IN ('http')),
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    approval_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (source_bot_id <> destination_bot_id),
    UNIQUE (workspace_id, source_bot_id, destination_bot_id, destination_port, protocol),
    FOREIGN KEY (workspace_id, source_bot_id) REFERENCES bots(workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, destination_bot_id) REFERENCES bots(workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, approval_id) REFERENCES approvals(workspace_id, id) ON DELETE SET NULL (approval_id)
);

CREATE INDEX sandbox_http_grants_workspace_created_idx
    ON sandbox_http_grants (workspace_id, created_at DESC);

CREATE INDEX sandbox_http_grants_lookup_idx
    ON sandbox_http_grants (workspace_id, source_bot_id, destination_bot_id, destination_port, protocol);

ALTER TABLE approvals DROP CONSTRAINT approvals_kind_check;
ALTER TABLE approvals
    ADD CONSTRAINT approvals_kind_check CHECK (
        kind IN ('raise_budget', 'new_host', 'push_protected', 'custom', 'mcp_tool', 'sandbox_http')
    );

-- +goose Down
ALTER TABLE approvals DROP CONSTRAINT approvals_kind_check;
ALTER TABLE approvals
    ADD CONSTRAINT approvals_kind_check CHECK (
        kind IN ('raise_budget', 'new_host', 'push_protected', 'custom', 'mcp_tool')
    );

DROP TABLE IF EXISTS sandbox_http_grants;
