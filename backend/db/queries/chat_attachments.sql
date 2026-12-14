-- SPDX-License-Identifier: AGPL-3.0-only

-- name: CreateUserChatAttachment :one
INSERT INTO chat_attachments (
    workspace_id, conversation_id, uploaded_by_user_id, filename, mime_type, size_bytes, width, height, sha256, data
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
)
RETURNING id, workspace_id, conversation_id, message_id, turn_id, uploaded_by_user_id, uploaded_by_bot_id,
          filename, mime_type, size_bytes, width, height, sha256, position, created_at;

-- name: CreateBotTurnChatAttachment :one
INSERT INTO chat_attachments (
    workspace_id, conversation_id, turn_id, uploaded_by_bot_id, filename, mime_type, size_bytes, width, height, sha256, data, position
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
)
RETURNING id, workspace_id, conversation_id, message_id, turn_id, uploaded_by_user_id, uploaded_by_bot_id,
          filename, mime_type, size_bytes, width, height, sha256, position, created_at;

-- name: CountTurnChatAttachments :one
SELECT count(*)::bigint FROM chat_attachments
WHERE workspace_id = $1 AND turn_id = $2 AND message_id IS NULL;

-- name: GetChatAttachment :one
SELECT * FROM chat_attachments
WHERE workspace_id = $1 AND conversation_id = $2 AND id = $3;

-- name: ListChatAttachmentMetadataByMessageIDs :many
SELECT id, workspace_id, conversation_id, message_id, filename, mime_type, size_bytes, width, height, position, created_at
FROM chat_attachments
WHERE workspace_id = $1 AND conversation_id = $2 AND message_id = ANY(sqlc.arg(message_ids)::uuid[])
ORDER BY message_id, position ASC, created_at ASC;

-- name: ListChatAttachmentsWithDataByMessageIDs :many
SELECT id, workspace_id, conversation_id, message_id, filename, mime_type, size_bytes, width, height, data, position, created_at
FROM chat_attachments
WHERE workspace_id = $1 AND conversation_id = $2 AND message_id = ANY(sqlc.arg(message_ids)::uuid[])
ORDER BY message_id, position ASC, created_at ASC;

-- name: AttachUserDraftToMessage :execrows
UPDATE chat_attachments
SET message_id = sqlc.arg(message_id), position = sqlc.arg(position)
WHERE workspace_id = $1 AND conversation_id = $2 AND id = $3
  AND uploaded_by_user_id = $4 AND message_id IS NULL AND turn_id IS NULL;

-- name: DeleteUserDraftChatAttachment :execrows
DELETE FROM chat_attachments
WHERE workspace_id = $1 AND conversation_id = $2 AND id = $3
  AND uploaded_by_user_id = $4 AND message_id IS NULL AND turn_id IS NULL;

-- name: ListPendingTurnChatAttachments :many
SELECT id, filename, mime_type, size_bytes, width, height, position
FROM chat_attachments
WHERE workspace_id = $1 AND turn_id = $2 AND message_id IS NULL
ORDER BY position ASC, created_at ASC;

-- name: AttachTurnChatAttachmentsToMessage :execrows
UPDATE chat_attachments
SET message_id = sqlc.arg(message_id), turn_id = NULL
WHERE workspace_id = $1 AND turn_id = $2 AND message_id IS NULL;

-- name: DeleteUnattachedTurnChatAttachments :execrows
DELETE FROM chat_attachments
WHERE workspace_id = $1 AND turn_id = $2 AND message_id IS NULL;

-- name: DeleteExpiredDraftChatAttachments :execrows
DELETE FROM chat_attachments
WHERE message_id IS NULL AND turn_id IS NULL AND created_at < sqlc.arg(before_at)::timestamptz;

-- name: LockRunningBotTurnForAttachment :one
SELECT * FROM bot_turns
WHERE workspace_id = $1 AND id = $2 AND bot_id = $3
  AND status = 'running' AND NOT stop_requested
FOR NO KEY UPDATE;
