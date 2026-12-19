-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- One knowledge base per workspace (ADR-0068). It has its own tables, so a
-- missed filter can never mix it with the private bot_memories of one bot.

ALTER TABLE workspaces
    ADD COLUMN knowledge_bot_policy TEXT NOT NULL DEFAULT 'suggest'
        CHECK (knowledge_bot_policy IN ('suggest', 'add_new'));

-- Author and approver IDs have no foreign key: history keeps them after a bot is
-- deleted or a person leaves (ADR-0044). A trigger checks them on write.
CREATE TABLE knowledge_entries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    title VARCHAR(160) NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 160),
    content TEXT NOT NULL CHECK (char_length(btrim(content)) BETWEEN 1 AND 4000),
    mode VARCHAR(16) NOT NULL DEFAULT 'on_demand' CHECK (mode IN ('always', 'on_demand')),
    tags TEXT[] NOT NULL DEFAULT '{}',
    version INT NOT NULL DEFAULT 1 CHECK (version >= 1),
    token_estimate INT NOT NULL CHECK (token_estimate >= 0),
    author_user_id UUID,
    author_bot_id UUID,
    approved_by_user_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    CHECK ((author_user_id IS NOT NULL) <> (author_bot_id IS NOT NULL))
);

CREATE INDEX knowledge_entries_mode_updated
    ON knowledge_entries (workspace_id, mode, updated_at DESC);
CREATE INDEX knowledge_entries_fts
    ON knowledge_entries USING GIN (to_tsvector('simple', title || ' ' || content));
CREATE INDEX knowledge_entries_tags
    ON knowledge_entries USING GIN (tags);

CREATE TABLE knowledge_suggestions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    -- The entry to change. NULL means a new entry.
    entry_id UUID,
    base_version INT,
    title VARCHAR(160) NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 160),
    content TEXT NOT NULL CHECK (char_length(btrim(content)) BETWEEN 1 AND 4000),
    tags TEXT[] NOT NULL DEFAULT '{}',
    reason TEXT NOT NULL CHECK (char_length(btrim(reason)) BETWEEN 1 AND 500),
    digest TEXT NOT NULL,
    bot_id UUID NOT NULL,
    conversation_id UUID NOT NULL,
    turn_id UUID NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'declined')),
    -- NULL on an approved row means the add_new policy published it.
    decided_by_user_id UUID,
    decided_at TIMESTAMPTZ,
    applied_entry_id UUID,
    applied_version INT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    CHECK ((entry_id IS NULL) = (base_version IS NULL)),
    CHECK ((applied_entry_id IS NULL) = (applied_version IS NULL)),
    CHECK ((status = 'approved') = (applied_entry_id IS NOT NULL)),
    CHECK ((status = 'pending') = (decided_at IS NULL)),
    FOREIGN KEY (workspace_id, entry_id) REFERENCES knowledge_entries (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, applied_entry_id) REFERENCES knowledge_entries (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, conversation_id) REFERENCES conversations (workspace_id, id) ON DELETE CASCADE
);

-- The chat is part of the key because it decides who can see the suggestion.
CREATE UNIQUE INDEX knowledge_suggestions_one_pending
    ON knowledge_suggestions (workspace_id, bot_id, conversation_id, digest)
    WHERE status = 'pending';
CREATE INDEX knowledge_suggestions_status
    ON knowledge_suggestions (workspace_id, status, created_at DESC);
CREATE INDEX knowledge_suggestions_turn
    ON knowledge_suggestions (workspace_id, turn_id);

CREATE TABLE knowledge_revisions (
    workspace_id UUID NOT NULL,
    entry_id UUID NOT NULL,
    version INT NOT NULL CHECK (version >= 1),
    action TEXT NOT NULL CHECK (action IN ('created', 'edited', 'restored')),
    title VARCHAR(160) NOT NULL,
    content TEXT NOT NULL,
    mode VARCHAR(16) NOT NULL CHECK (mode IN ('always', 'on_demand')),
    tags TEXT[] NOT NULL DEFAULT '{}',
    author_user_id UUID,
    author_bot_id UUID,
    approved_by_user_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, entry_id, version),
    CHECK ((author_user_id IS NOT NULL) <> (author_bot_id IS NOT NULL)),
    FOREIGN KEY (workspace_id, entry_id) REFERENCES knowledge_entries (workspace_id, id) ON DELETE CASCADE
);

CREATE TABLE knowledge_reads (
    workspace_id UUID NOT NULL,
    turn_id UUID NOT NULL,
    entry_id UUID NOT NULL,
    bot_id UUID NOT NULL,
    read_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, turn_id, entry_id),
    FOREIGN KEY (workspace_id, turn_id) REFERENCES bot_turns (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, entry_id) REFERENCES knowledge_entries (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX knowledge_reads_entry
    ON knowledge_reads (workspace_id, entry_id, read_at DESC);

-- +goose StatementBegin
CREATE FUNCTION check_knowledge_author() RETURNS trigger AS $$
BEGIN
    IF NEW.author_user_id IS NOT NULL THEN
        PERFORM 1 FROM workspace_members
        WHERE workspace_id = NEW.workspace_id AND user_id = NEW.author_user_id
        FOR KEY SHARE;
        IF NOT FOUND THEN
            RAISE foreign_key_violation USING MESSAGE = 'knowledge author is outside the workspace';
        END IF;
    END IF;
    IF NEW.author_bot_id IS NOT NULL THEN
        PERFORM 1 FROM bots
        WHERE workspace_id = NEW.workspace_id AND id = NEW.author_bot_id
        FOR KEY SHARE;
        IF NOT FOUND THEN
            RAISE foreign_key_violation USING MESSAGE = 'knowledge bot author is outside the workspace';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER knowledge_entries_check_author
    BEFORE INSERT OR UPDATE OF workspace_id, author_user_id, author_bot_id ON knowledge_entries
    FOR EACH ROW EXECUTE FUNCTION check_knowledge_author();
CREATE TRIGGER knowledge_revisions_check_author
    BEFORE INSERT OR UPDATE OF workspace_id, author_user_id, author_bot_id ON knowledge_revisions
    FOR EACH ROW EXECUTE FUNCTION check_knowledge_author();

ALTER TABLE messages DROP CONSTRAINT messages_kind_check;
ALTER TABLE messages ADD CONSTRAINT messages_kind_check
    CHECK (kind IN ('text', 'tool', 'system', 'card', 'approval', 'secret_request', 'progress', 'team_status', 'memory', 'guardrail', 'git_changes', 'knowledge_suggestion'));
