-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Replies inherit the conversation's membership and cannot reference a
-- message in another conversation or workspace.
ALTER TABLE messages
    ADD COLUMN thread_root_id UUID,
    ADD CONSTRAINT messages_thread_root_fk
        FOREIGN KEY (workspace_id, conversation_id, thread_root_id)
        REFERENCES messages (workspace_id, conversation_id, id) ON DELETE CASCADE,
    ADD CONSTRAINT messages_thread_root_not_self CHECK (id <> thread_root_id);

CREATE INDEX messages_thread_position
    ON messages (workspace_id, conversation_id, thread_root_id, position DESC);
