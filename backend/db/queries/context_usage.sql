-- name: InsertModelRequestContext :exec
INSERT INTO model_request_contexts (
    workspace_id, request_id, bot_id, turn_id, protocol, model,
    extended_context, message_count, tool_count, profile
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (workspace_id, request_id) DO NOTHING;

-- name: SetBotTurnPromptSections :exec
UPDATE bot_turns SET prompt_sections = $3
WHERE workspace_id = $1 AND id = $2;

-- name: GetContextUsageTarget :one
-- Read access to one bot's context in a chat: the caller is the private
-- participant and the bot is the chat's bot, or the caller and the bot are
-- both members of the group. Anything else looks like a missing chat.
SELECT b.id, b.llm_provider, b.llm_model, b.llm_context_window
FROM conversations c
JOIN bots b ON b.workspace_id = c.workspace_id AND b.id = sqlc.arg(bot_id)
WHERE c.workspace_id = sqlc.arg(workspace_id) AND c.id = sqlc.arg(conversation_id)
  AND (
    (c.type = 'dm' AND c.user_id = sqlc.arg(actor_id)::uuid AND c.bot_id = b.id)
    OR (
      c.type = 'group'
      AND EXISTS (
        SELECT 1 FROM conversation_members m
        WHERE m.workspace_id = c.workspace_id AND m.conversation_id = c.id
          AND m.member_type = 'user' AND m.member_id = sqlc.arg(actor_id)::uuid
      )
      AND EXISTS (
        SELECT 1 FROM conversation_members m
        WHERE m.workspace_id = c.workspace_id AND m.conversation_id = c.id
          AND m.member_type = 'bot' AND m.member_id = b.id
      )
    )
  );

-- name: ThreadRootExists :one
SELECT EXISTS (
    SELECT 1 FROM messages
    WHERE workspace_id = $1 AND conversation_id = $2 AND id = $3 AND thread_root_id IS NULL
);

-- name: ListContextUsageRequests :many
-- Newest first. A thread runs in its own CLI session, so the main chat and
-- each thread have separate timelines; a NULL thread root selects the main chat.
SELECT c.request_id, c.turn_id, c.created_at, c.model, c.tool_count,
       u.input_tokens, u.output_tokens, u.cache_tokens, u.cache_write_tokens, u.usage_known
FROM model_request_contexts c
JOIN bot_turns t ON t.workspace_id = c.workspace_id AND t.id = c.turn_id
JOIN messages m ON m.workspace_id = t.workspace_id AND m.id = t.message_id
JOIN usage_records u ON u.workspace_id = c.workspace_id AND u.request_id = c.request_id
WHERE c.workspace_id = sqlc.arg(workspace_id)
  AND t.conversation_id = sqlc.arg(conversation_id)
  AND c.bot_id = sqlc.arg(bot_id)
  AND m.thread_root_id IS NOT DISTINCT FROM sqlc.narg(thread_root_id)::uuid
ORDER BY c.created_at DESC, c.request_id DESC
LIMIT 100;

-- name: GetContextUsageRequest :one
-- The same scope as the timeline, so a request ID from another chat,
-- bot or thread is not found.
SELECT c.request_id, c.turn_id, c.created_at, c.model, c.protocol, c.extended_context,
       c.message_count, c.tool_count, c.profile, t.prompt_sections,
       u.input_tokens, u.output_tokens, u.cache_tokens, u.cache_write_tokens, u.usage_known
FROM model_request_contexts c
JOIN bot_turns t ON t.workspace_id = c.workspace_id AND t.id = c.turn_id
JOIN messages m ON m.workspace_id = t.workspace_id AND m.id = t.message_id
JOIN usage_records u ON u.workspace_id = c.workspace_id AND u.request_id = c.request_id
WHERE c.workspace_id = sqlc.arg(workspace_id)
  AND c.request_id = sqlc.arg(request_id)
  AND t.conversation_id = sqlc.arg(conversation_id)
  AND c.bot_id = sqlc.arg(bot_id)
  AND m.thread_root_id IS NOT DISTINCT FROM sqlc.narg(thread_root_id)::uuid;
