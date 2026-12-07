-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
ALTER TABLE conversations
    ADD COLUMN is_default_dm BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN chat_instructions TEXT;

-- Keep the existing DM identity and runner session for callers of /dm.
UPDATE conversations SET is_default_dm = true WHERE type = 'dm';
DROP INDEX conversations_dm_pair;
CREATE UNIQUE INDEX conversations_dm_pair
    ON conversations (workspace_id, user_id, bot_id)
    WHERE type = 'dm' AND is_default_dm;
CREATE INDEX conversations_bot_chats
    ON conversations (workspace_id, user_id, bot_id, is_default_dm DESC, created_at DESC, id DESC)
    WHERE type = 'dm';

ALTER TABLE conversations DROP CONSTRAINT conversations_name_check;
ALTER TABLE conversations
    ADD CONSTRAINT conversations_name_check CHECK (
        (type = 'dm' AND (name IS NULL OR char_length(name) BETWEEN 1 AND 100))
        OR (type = 'group' AND name IS NOT NULL AND char_length(name) BETWEEN 1 AND 100)
    ),
    ADD CONSTRAINT conversations_chat_instructions_check CHECK (
        (type = 'dm' AND (chat_instructions IS NULL OR (char_length(chat_instructions) <= 4000 AND octet_length(chat_instructions) <= 4096)))
        OR (type = 'group' AND NOT is_default_dm AND chat_instructions IS NULL)
    );
