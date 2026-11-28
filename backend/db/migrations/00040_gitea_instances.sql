-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Origins are immutable. Removing and re-adding an origin never restores old sessions.
CREATE TABLE gitea_instances (
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    origin VARCHAR(512) NOT NULL,
    name VARCHAR(100) NOT NULL,
    PRIMARY KEY (workspace_id, origin)
);

-- Workspace registration never grants every bot access implicitly.
CREATE TABLE bot_gitea_instances (
    workspace_id UUID NOT NULL,
    bot_id UUID NOT NULL,
    origin VARCHAR(512) NOT NULL,
    PRIMARY KEY (workspace_id, bot_id, origin),
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots(workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, origin) REFERENCES gitea_instances(workspace_id, origin) ON DELETE CASCADE
);

-- Per-bot exclusions preserve revocation of inherited credentials across reassignment.
CREATE TABLE gitea_workspace_secret_blocks (
    workspace_id UUID NOT NULL,
    bot_id UUID NOT NULL,
    secret_id UUID NOT NULL,
    PRIMARY KEY (workspace_id, bot_id, secret_id),
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots(workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, secret_id) REFERENCES workspace_secrets(workspace_id, id) ON DELETE CASCADE
);

-- Retain credential boundaries after an instance is removed, so legacy wildcard
-- secrets cannot reactivate access when its registration or assignment disappears.
CREATE TABLE gitea_known_origins (
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    origin VARCHAR(512) NOT NULL,
    PRIMARY KEY (workspace_id, origin)
);

-- +goose StatementBegin
CREATE FUNCTION remember_gitea_origin() RETURNS trigger AS $$
BEGIN
    INSERT INTO gitea_known_origins(workspace_id, origin) VALUES (NEW.workspace_id, NEW.origin)
    ON CONFLICT DO NOTHING;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER gitea_remember_origin AFTER INSERT ON gitea_instances
FOR EACH ROW EXECUTE FUNCTION remember_gitea_origin();

-- Gitea personal access tokens authenticate REST API requests with "Authorization: token <secret>".
ALTER TABLE bot_secrets DROP CONSTRAINT bot_secrets_auth_scheme_check;
ALTER TABLE bot_secrets
    ADD CONSTRAINT bot_secrets_auth_scheme_check CHECK (auth_scheme IN ('bearer', 'header', 'basic', 'token'));

ALTER TABLE workspace_secrets DROP CONSTRAINT workspace_secrets_auth_scheme_check;
ALTER TABLE workspace_secrets
    ADD CONSTRAINT workspace_secrets_auth_scheme_check CHECK (auth_scheme IN ('bearer', 'header', 'basic', 'token'));

ALTER TABLE secret_leases DROP CONSTRAINT secret_leases_auth_scheme_check;
ALTER TABLE secret_leases
    ADD CONSTRAINT secret_leases_auth_scheme_check CHECK (auth_scheme IN ('bearer', 'header', 'basic', 'token'));
