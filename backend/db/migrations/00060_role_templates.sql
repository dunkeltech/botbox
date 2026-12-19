-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Reusable role texts (ADR-0069). bots.description stays the complete role that
-- prompts read, so no reader can forget to resolve a template.

CREATE TABLE role_templates (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    name VARCHAR(80) NOT NULL CHECK (char_length(btrim(name)) BETWEEN 1 AND 80),
    content TEXT NOT NULL CHECK (char_length(btrim(content)) BETWEEN 1 AND 4000),
    version INT NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_by_user_id UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id)
);

-- People pick a template by its name, so two equal names would be ambiguous.
CREATE UNIQUE INDEX role_templates_name ON role_templates (workspace_id, lower(name));

ALTER TABLE bots
    ADD COLUMN role_template_id UUID,
    ADD COLUMN role_addition TEXT NOT NULL DEFAULT '' CHECK (char_length(role_addition) <= 4000),
    ADD CONSTRAINT bots_role_template_fk FOREIGN KEY (workspace_id, role_template_id)
        REFERENCES role_templates (workspace_id, id),
    ADD CONSTRAINT bots_role_addition_needs_template
        CHECK (role_template_id IS NOT NULL OR role_addition = '');

CREATE INDEX bots_role_template_idx ON bots (workspace_id, role_template_id) WHERE role_template_id IS NOT NULL;
