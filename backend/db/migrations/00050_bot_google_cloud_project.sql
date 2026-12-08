-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
ALTER TABLE bots
    ADD COLUMN google_cloud_project TEXT NOT NULL DEFAULT '',
    ADD CONSTRAINT bots_google_cloud_project_format_check
        CHECK (google_cloud_project = '' OR google_cloud_project ~ '^[a-z][a-z0-9-]{4,28}[a-z0-9]$'),
    ADD CONSTRAINT bots_google_cloud_project_provider_check
        CHECK ((llm_provider = 'google-cloud' AND google_cloud_project <> '') OR (llm_provider <> 'google-cloud' AND google_cloud_project = ''));

-- +goose StatementBegin
DO $$
DECLARE
    tbl TEXT;
    con TEXT;
BEGIN
    FOR tbl IN VALUES ('bot_secrets'), ('workspace_secrets') LOOP
        FOR con IN
            SELECT c.conname
            FROM pg_constraint c
            JOIN pg_class t ON t.oid = c.conrelid
            WHERE t.relname = tbl
              AND c.contype = 'c'
              AND pg_get_constraintdef(c.oid) LIKE '%auth_kind%'
        LOOP
            EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I', tbl, con);
        END LOOP;
    END LOOP;
END $$;
-- +goose StatementEnd

ALTER TABLE bot_secrets
    ADD CONSTRAINT bot_secrets_auth_kind_check
        CHECK (auth_kind IN ('', 'openai_plan', 'openai_plan_reconnect', 'google_cloud_sa'));

ALTER TABLE workspace_secrets
    ADD CONSTRAINT workspace_secrets_auth_kind_check
        CHECK (auth_kind IN ('', 'openai_plan', 'openai_plan_reconnect', 'google_cloud_sa'));
