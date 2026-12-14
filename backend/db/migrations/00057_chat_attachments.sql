-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Chat image attachments belong to a workspace and conversation, stay
-- permanently as long as the conversation exists, and use insertion-time
-- triggers for uploader validation so deleting a bot or workspace member never
-- removes historical chat attachments.
CREATE TABLE chat_attachments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    conversation_id UUID NOT NULL,
    message_id UUID,
    turn_id UUID,
    uploaded_by_user_id UUID,
    uploaded_by_bot_id UUID,
    filename TEXT NOT NULL CHECK (char_length(filename) BETWEEN 1 AND 255),
    mime_type TEXT NOT NULL CHECK (mime_type IN ('image/png', 'image/jpeg', 'image/webp', 'image/gif')),
    size_bytes INTEGER NOT NULL CHECK (size_bytes BETWEEN 1 AND 5242880),
    width INTEGER NOT NULL CHECK (width BETWEEN 1 AND 16384),
    height INTEGER NOT NULL CHECK (height BETWEEN 1 AND 16384),
    sha256 BYTEA NOT NULL CHECK (octet_length(sha256) = 32),
    data BYTEA NOT NULL CHECK (octet_length(data) BETWEEN 1 AND 5242880),
    position SMALLINT NOT NULL DEFAULT 0 CHECK (position >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, conversation_id) REFERENCES conversations (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, conversation_id, message_id) REFERENCES messages (workspace_id, conversation_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, turn_id) REFERENCES bot_turns (workspace_id, id) ON DELETE CASCADE,
    CHECK ((uploaded_by_user_id IS NOT NULL) <> (uploaded_by_bot_id IS NOT NULL)),
    CHECK (turn_id IS NULL OR uploaded_by_bot_id IS NOT NULL)
);

-- +goose StatementBegin
CREATE FUNCTION check_chat_attachment_uploader() RETURNS trigger AS $$
BEGIN
    IF NEW.uploaded_by_user_id IS NOT NULL THEN
        PERFORM 1 FROM workspace_members
        WHERE workspace_id = NEW.workspace_id AND user_id = NEW.uploaded_by_user_id
        FOR KEY SHARE;
        IF NOT FOUND THEN
            RAISE foreign_key_violation USING MESSAGE = 'attachment user uploader is outside the workspace';
        END IF;
    END IF;
    IF NEW.uploaded_by_bot_id IS NOT NULL THEN
        PERFORM 1 FROM bots
        WHERE workspace_id = NEW.workspace_id AND id = NEW.uploaded_by_bot_id
        FOR KEY SHARE;
        IF NOT FOUND THEN
            RAISE foreign_key_violation USING MESSAGE = 'attachment bot uploader is outside the workspace';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER chat_attachments_check_uploader
    BEFORE INSERT OR UPDATE OF workspace_id, uploaded_by_user_id, uploaded_by_bot_id ON chat_attachments
    FOR EACH ROW EXECUTE FUNCTION check_chat_attachment_uploader();

CREATE INDEX chat_attachments_message_idx
    ON chat_attachments (workspace_id, conversation_id, message_id, position)
    WHERE message_id IS NOT NULL;

CREATE INDEX chat_attachments_turn_idx
    ON chat_attachments (workspace_id, turn_id, created_at)
    WHERE turn_id IS NOT NULL AND message_id IS NULL;

CREATE INDEX chat_attachments_orphan_drafts_idx
    ON chat_attachments (created_at)
    WHERE message_id IS NULL AND turn_id IS NULL;
