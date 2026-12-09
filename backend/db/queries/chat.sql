-- name: OpenDirectMessage :one
INSERT INTO conversations(workspace_id,user_id,bot_id,is_default_dm)
VALUES($1,$2,$3,true)
ON CONFLICT(workspace_id,user_id,bot_id) WHERE type = 'dm' AND is_default_dm
DO UPDATE SET user_id=EXCLUDED.user_id
RETURNING *;

-- name: AddDirectMessageMember :exec
INSERT INTO conversation_members(workspace_id,conversation_id,member_type,member_id)
VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING;

-- name: GetPrivateConversation :one
SELECT * FROM conversations WHERE workspace_id=$1 AND id=$2 AND user_id=$3;

-- name: ListDirectMessages :many
SELECT c.*,b.name AS bot_name FROM conversations c JOIN bots b ON b.workspace_id=c.workspace_id AND b.id=c.bot_id
WHERE c.workspace_id=$1 AND c.user_id=$2 AND c.type='dm' AND c.is_default_dm ORDER BY c.created_at DESC;

-- name: ListBotChats :many
SELECT * FROM conversations
WHERE workspace_id=$1 AND user_id=$2 AND bot_id=$3 AND type='dm'
ORDER BY is_default_dm DESC, created_at DESC, id DESC;

-- name: CreateBotChat :one
INSERT INTO conversations(workspace_id,user_id,bot_id,name,chat_instructions)
VALUES($1,$2,$3,NULLIF(sqlc.arg(chat_name)::text,''),sqlc.arg(instructions)::text)
RETURNING *;

-- name: UpdateBotChat :one
-- Optional fields let context edits and renames leave each other's values intact.
UPDATE conversations
SET name=CASE WHEN sqlc.narg(chat_name)::text IS NULL THEN name ELSE NULLIF(sqlc.narg(chat_name)::text,'') END,
    chat_instructions=COALESCE(sqlc.narg(instructions)::text,chat_instructions)
WHERE workspace_id=$1 AND user_id=$2 AND bot_id=$3 AND id=$4 AND type='dm'
RETURNING *;

-- name: GetBotChatInstructions :one
SELECT chat_instructions FROM conversations
WHERE workspace_id=$1 AND bot_id=$2 AND id=$3 AND type='dm';

-- name: CreateChatMessage :one
INSERT INTO messages(id,workspace_id,conversation_id,sender_type,sender_user_id,sender_bot_id,kind,content,metadata,thread_root_id)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,sqlc.narg(thread_root_id)) RETURNING *;

-- name: ListChatMessages :many
SELECT * FROM messages WHERE workspace_id=$1 AND conversation_id=$2
AND (thread_root_id = sqlc.narg(thread_root_id)::uuid
     OR (sqlc.narg(thread_root_id) IS NULL AND thread_root_id IS NULL))
AND position < sqlc.arg(before_position)::bigint ORDER BY position DESC LIMIT sqlc.arg(page_limit)::int;

-- name: GetThreadRoot :one
SELECT * FROM messages
WHERE workspace_id=$1 AND conversation_id=$2 AND id=$3
  AND thread_root_id IS NULL AND kind='text' AND sender_type IN ('user','bot');

-- name: ListThreadSummaries :many
SELECT thread_root_id, count(*)::bigint AS reply_count, max(created_at)::timestamptz AS last_reply_at
FROM messages
WHERE workspace_id=$1 AND conversation_id=$2
  AND thread_root_id=ANY(sqlc.arg(root_ids)::uuid[]) AND kind='text'
GROUP BY thread_root_id;

-- name: ListThreadRecentSenders :many
-- The reply summary shows at most three avatars, so only the three senders
-- who replied last are returned, oldest first.
SELECT thread_root_id, sender_type, sender_user_id, sender_bot_id
FROM (
  SELECT thread_root_id, sender_type, sender_user_id, sender_bot_id,
         max(position) AS last_position,
         row_number() OVER (PARTITION BY thread_root_id ORDER BY max(position) DESC) AS recency
  FROM messages
  WHERE workspace_id=$1 AND conversation_id=$2
    AND thread_root_id=ANY(sqlc.arg(root_ids)::uuid[]) AND kind='text'
    AND sender_type IN ('user','bot')
  GROUP BY thread_root_id, sender_type, sender_user_id, sender_bot_id
) recent
WHERE recency <= 3
ORDER BY thread_root_id, last_position;

-- name: ListActiveThreadTurns :many
-- The main transcript leaves thread turns out, so it needs this to show that a
-- bot is answering in a thread. A running turn wins over waiting and queued ones.
SELECT DISTINCT ON (m.thread_root_id) m.thread_root_id, t.bot_id, t.status
FROM bot_turns t
JOIN messages m ON m.workspace_id=t.workspace_id AND m.conversation_id=t.conversation_id AND m.id=t.message_id
WHERE t.workspace_id=$1 AND t.conversation_id=$2
  AND m.thread_root_id=ANY(sqlc.arg(root_ids)::uuid[])
  AND t.status IN ('queued','running','waiting_secret')
ORDER BY m.thread_root_id,
  CASE t.status WHEN 'running' THEN 0 WHEN 'waiting_secret' THEN 1 ELSE 2 END, t.position;

-- name: ThreadBotIsMember :one
SELECT EXISTS (
  SELECT 1 FROM conversations c
  WHERE c.workspace_id=$1 AND c.id=$2
    AND (c.bot_id=sqlc.arg(bot_id)::uuid OR EXISTS (
      SELECT 1 FROM conversation_members cm
      WHERE cm.workspace_id=c.workspace_id AND cm.conversation_id=c.id
        AND cm.member_type='bot' AND cm.member_id=sqlc.arg(bot_id)::uuid
    ))
)::boolean;

-- name: CreateBotTurn :one
INSERT INTO bot_turns(workspace_id,bot_id,conversation_id,message_id) VALUES($1,$2,$3,$4) RETURNING *;

-- name: GetBotTurn :one
SELECT * FROM bot_turns WHERE workspace_id=$1 AND id=$2;

-- name: RequestBotTurnStop :exec
UPDATE bot_turns SET stop_requested=true
WHERE workspace_id=$1 AND conversation_id=$2 AND id=$3 AND status='running' AND NOT stop_requested;

-- name: GetBotRunningTurn :one
SELECT * FROM bot_turns
WHERE workspace_id=$1 AND bot_id=$2 AND status='running'
LIMIT 1;

-- name: ForceStopRunningBotTurn :one
UPDATE bot_turns
SET status='interrupted',
    error_code='engine.interrupted',
    stop_requested=true,
    updated_at=sqlc.arg(as_of)::timestamptz
WHERE workspace_id=$1 AND id=$2 AND status='running'
RETURNING *;

-- name: NextQueuedBotTurnID :one
SELECT id FROM bot_turns
WHERE workspace_id=$1 AND bot_id=$2 AND status='queued'
ORDER BY position LIMIT 1;

-- name: GetBotTurnStopState :one
-- The worker polls both flags. budget_stopped is set by the LLM proxy (ADR-0048).
SELECT stop_requested, budget_stopped FROM bot_turns WHERE workspace_id=$1 AND id=$2;

-- name: LockRunningBotTurnForFinalization :one
SELECT stop_requested FROM bot_turns WHERE workspace_id=$1 AND id=$2 AND status='running' FOR NO KEY UPDATE;

-- name: ListConversationTurns :many
SELECT t.*, (SELECT count(*) FROM bot_turns q WHERE q.workspace_id=t.workspace_id AND q.bot_id=t.bot_id AND q.status IN ('queued','running') AND q.position<t.position)::bigint AS queue_ahead
FROM bot_turns t
JOIN messages m ON m.workspace_id=t.workspace_id AND m.conversation_id=t.conversation_id AND m.id=t.message_id
WHERE t.workspace_id=$1 AND t.conversation_id=$2
  AND (m.thread_root_id = sqlc.narg(thread_root_id)::uuid
       OR (sqlc.narg(thread_root_id) IS NULL AND m.thread_root_id IS NULL))
ORDER BY t.position DESC LIMIT 100;

-- name: NextQueuedBotTurn :one
SELECT t.* FROM bot_turns t
WHERE t.workspace_id=$1 AND t.bot_id=$2 AND t.status='queued'
  AND NOT EXISTS (SELECT 1 FROM bot_turns running WHERE running.workspace_id=$1 AND running.bot_id=$2 AND running.status='running')
  AND NOT EXISTS (SELECT 1 FROM secret_leases sl WHERE sl.workspace_id=$1 AND sl.bot_id=$2 AND sl.revoked_at IS NULL AND sl.expires_at > now() AND sl.turn_id <> t.id)
ORDER BY t.position LIMIT 1 FOR UPDATE OF t SKIP LOCKED;

-- name: UpdateBotTurn :exec
UPDATE bot_turns SET status=$3,error_code=$4,updated_at=now() WHERE workspace_id=$1 AND id=$2;

-- name: StartBotTurn :exec
UPDATE bot_turns SET status='running', error_code='', updated_at=sqlc.arg(as_of), heartbeat_at=sqlc.arg(as_of),
run_deadline_at=sqlc.arg(run_deadline_at)
WHERE workspace_id=$1 AND id=$2 AND status='queued';

-- name: TouchBotTurnHeartbeat :exec
UPDATE bot_turns SET heartbeat_at=sqlc.arg(as_of)
WHERE workspace_id=$1 AND id=$2 AND status='running' AND NOT stop_requested;

-- name: SetBotTurnWaitingSecret :execrows
UPDATE bot_turns
SET status='waiting_secret', error_code='', updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND status='running' AND NOT stop_requested;

-- name: ResumeBotTurnFromSecret :execrows
UPDATE bot_turns
SET status='queued', continuation_prompt=$3, error_code='', updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND status='waiting_secret';

-- name: FailWaitingSecretBotTurn :exec
UPDATE bot_turns
SET status='failed', error_code=$3, updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND status='waiting_secret';

-- name: InterruptWaitingSecretTurnsForBot :execrows
UPDATE bot_turns
SET status='interrupted', error_code='engine.interrupted', updated_at=now()
WHERE workspace_id=$1 AND bot_id=$2 AND status='waiting_secret';

-- name: GetTurnMessage :one
SELECT * FROM messages WHERE workspace_id=$1 AND id=$2;

-- name: ListQueuedBots :many
SELECT DISTINCT workspace_id,bot_id FROM bot_turns WHERE workspace_id=$1 AND status='queued';

-- name: UpsertBotSession :exec
INSERT INTO bot_sessions(workspace_id,bot_id,conversation_id,runner,external_session_id,brief_position) VALUES($1,$2,$3,$4,$5,sqlc.arg(brief_position))
ON CONFLICT(workspace_id,bot_id,conversation_id) DO UPDATE SET runner=EXCLUDED.runner,external_session_id=EXCLUDED.external_session_id,brief_position=EXCLUDED.brief_position;

-- name: LockBotQueue :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(lock_key)::text, 0));

-- name: ListTurnContext :many
SELECT * FROM messages WHERE workspace_id=$1 AND conversation_id=$2 AND kind='text'
AND thread_root_id IS NULL AND position <= sqlc.arg(up_to_position)::bigint
ORDER BY position DESC LIMIT 50;

-- name: ListThreadTurnContext :many
-- A bot can finish an earlier thread turn after the next reply is already stored.
-- Include that bot output while keeping the trigger first and later human replies out.
SELECT * FROM messages WHERE workspace_id=$1 AND conversation_id=$2 AND kind='text'
AND thread_root_id = sqlc.arg(thread_root_id)::uuid
AND (position <= sqlc.arg(up_to_position)::bigint OR sender_type='bot')
ORDER BY (position = sqlc.arg(up_to_position)) DESC, position DESC LIMIT 50;

-- name: GetBotSession :one
SELECT * FROM bot_sessions WHERE workspace_id=$1 AND bot_id=$2 AND conversation_id=$3;

-- name: GetBotSessionResetTarget :one
-- Match both memberships for groups and the private participant and bot for DMs.
SELECT b.* FROM conversations c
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
  )
FOR SHARE OF c;

-- name: IsBotSessionBusy :one
SELECT EXISTS (
  SELECT 1 FROM bot_turns
  WHERE workspace_id = $1 AND bot_id = $2 AND conversation_id = $3
    AND status IN ('running', 'waiting_secret')
);

-- name: DeleteBotSessionInConversation :execrows
DELETE FROM bot_sessions WHERE workspace_id = $1 AND bot_id = $2 AND conversation_id = $3;

-- name: ListRunningBotActivity :many
SELECT t.bot_id,CASE WHEN (SELECT m.metadata->>'Kind' FROM messages m WHERE m.workspace_id=t.workspace_id
AND m.conversation_id=t.conversation_id AND m.kind='tool' AND m.metadata->>'TurnID'=t.id::text ORDER BY m.position DESC LIMIT 1)='tool_call'
THEN 'action' ELSE 'thinking' END::text AS activity
FROM bot_turns t WHERE t.workspace_id=$1 AND t.status='running';

-- name: ExpireStaleBotTurns :exec
UPDATE bot_turns SET status='interrupted',
error_code=CASE WHEN stop_requested THEN 'engine.interrupted' ELSE 'engine.worker_lost' END,
updated_at=sqlc.arg(as_of)::timestamptz
WHERE workspace_id=$1 AND bot_id=$2 AND status='running'
AND COALESCE(run_deadline_at + interval '5 minutes', updated_at + interval '20 minutes') < sqlc.arg(as_of)::timestamptz;

-- name: ExpireAllStaleBotTurns :many
UPDATE bot_turns SET status='interrupted',
error_code=CASE WHEN stop_requested THEN 'engine.interrupted' ELSE 'engine.worker_lost' END,
updated_at=sqlc.arg(as_of)::timestamptz
WHERE status='running'
AND COALESCE(run_deadline_at + interval '5 minutes', updated_at + interval '20 minutes') < sqlc.arg(as_of)::timestamptz
RETURNING *;

-- name: CountPendingBotTurns :one
SELECT count(*) FROM bot_turns WHERE workspace_id=$1 AND bot_id=$2 AND status IN ('queued','running','waiting_secret');

-- name: FinishRunningBotTurn :exec
-- Preserve the running slot until execution has returned and cleanup is done.
UPDATE bot_turns SET
status=CASE WHEN stop_requested THEN 'interrupted' ELSE sqlc.arg(status)::text END,
error_code=CASE WHEN stop_requested THEN 'engine.interrupted' ELSE sqlc.arg(error_code)::text END,
updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND status='running';

-- name: CountQueuedTurnsByWorkspace :many
SELECT workspace_id, count(*)::bigint AS total
FROM bot_turns
WHERE status = 'queued'
GROUP BY workspace_id;

-- SPDX-License-Identifier: AGPL-3.0-only
