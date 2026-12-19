-- name: InsertGroup :one
-- The client supplies the id so a replay of the same create is idempotent (ADR-0015).
INSERT INTO conversations(
    id, workspace_id, type, name, goal, lead_bot_id, bot_talk, turn_limit, handoff_limit,
    answer_policy, ask_before, budget_limit_micros
) VALUES ($1, $2, 'group', $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING *;

-- name: GetGroupForMember :one
SELECT c.id, c.workspace_id, c.name, c.goal, c.lead_bot_id, c.bot_talk, c.turn_limit, c.handoff_limit,
       c.answer_policy, c.ask_before, c.budget_limit_micros, c.turns_since_human,
       c.paused, c.pause_reason, c.summary, c.rr_index, m.last_read_position,
       (SELECT count(*) FROM messages msg
         WHERE msg.workspace_id = c.workspace_id AND msg.conversation_id = c.id
           AND msg.kind = 'text' AND msg.thread_root_id IS NULL
           AND msg.position > m.last_read_position)::bigint AS unread
FROM conversations c
JOIN conversation_members m
  ON m.workspace_id = c.workspace_id AND m.conversation_id = c.id
 AND m.member_type = 'user' AND m.member_id = $3
WHERE c.workspace_id = $1 AND c.id = $2 AND c.type = 'group';

-- name: ListGroupsForMember :many
SELECT c.id, c.workspace_id, c.name, c.goal, c.lead_bot_id, c.bot_talk, c.turn_limit, c.handoff_limit,
       c.answer_policy, c.ask_before, c.budget_limit_micros, c.turns_since_human,
       c.paused, c.pause_reason, c.summary, c.rr_index, m.last_read_position,
       (SELECT count(*) FROM messages msg
         WHERE msg.workspace_id = c.workspace_id AND msg.conversation_id = c.id
           AND msg.kind = 'text' AND msg.thread_root_id IS NULL
           AND msg.position > m.last_read_position)::bigint AS unread
FROM conversations c
JOIN conversation_members m
  ON m.workspace_id = c.workspace_id AND m.conversation_id = c.id
 AND m.member_type = 'user' AND m.member_id = $2
WHERE c.workspace_id = $1 AND c.type = 'group'
ORDER BY c.created_at DESC;

-- name: UpsertGroupMember :exec
-- Conflict updates the role only. last_read_position and notify stay, so saving
-- settings does not mark the group unread or reset a member's notification choice.
-- A new member starts at the end of the chat. The history stays readable, but
-- messages from before they joined must not show up as unread.
INSERT INTO conversation_members(workspace_id, conversation_id, member_type, member_id, role_text, last_read_position)
VALUES ($1, $2, $3, $4, $5, COALESCE((
    SELECT max(msg.position) FROM messages msg
    WHERE msg.workspace_id = $1 AND msg.conversation_id = $2 AND msg.thread_root_id IS NULL
), 0))
ON CONFLICT (workspace_id, conversation_id, member_type, member_id)
DO UPDATE SET role_text = EXCLUDED.role_text;

-- name: DeleteGroupMember :exec
DELETE FROM conversation_members
WHERE workspace_id = $1 AND conversation_id = $2
  AND member_type = $3 AND member_id = $4;

-- name: ListGroupMemberRows :many
SELECT m.member_type, m.member_id, m.role_text,
       COALESCE(u.display_name, b.name, '') AS display_name,
       COALESCE(b.description, '') AS bot_description,
       COALESCE(wm.role_description, '') AS user_role_description
FROM conversation_members m
LEFT JOIN users u ON m.member_type = 'user' AND u.id = m.member_id
LEFT JOIN workspace_members wm ON m.member_type = 'user' AND wm.workspace_id = m.workspace_id AND wm.user_id = m.member_id
LEFT JOIN bots b ON m.member_type = 'bot' AND b.workspace_id = m.workspace_id AND b.id = m.member_id
WHERE m.workspace_id = $1 AND m.conversation_id = $2
ORDER BY m.member_type, display_name;

-- name: UpdateGroupSettings :execrows
UPDATE conversations
SET name = $3, goal = $4, lead_bot_id = $5, bot_talk = $6, turn_limit = $7, handoff_limit = $8,
    answer_policy = $9, ask_before = $10, budget_limit_micros = $11
WHERE workspace_id = $1 AND id = $2 AND type = 'group';

-- name: GetGroup :one
SELECT * FROM conversations WHERE workspace_id = $1 AND id = $2 AND type = 'group';

-- name: DeleteGroupForMember :execrows
DELETE FROM conversations c
WHERE c.workspace_id = $1 AND c.id = $2 AND c.type = 'group'
  AND EXISTS (
    SELECT 1 FROM conversation_members m
    WHERE m.workspace_id = c.workspace_id AND m.conversation_id = c.id
      AND m.member_type = 'user' AND m.member_id = $3
  );

-- name: LockGroupTurnsForDelete :many
-- Lock queued turns too, so a worker cannot start after the active-turn check.
SELECT status FROM bot_turns
WHERE workspace_id = $1 AND conversation_id = $2
ORDER BY id FOR UPDATE;

-- name: HasActiveGroupCredentials :one
SELECT EXISTS (
    SELECT 1 FROM broker_sessions bs
    WHERE bs.workspace_id = $1 AND bs.conversation_id = $2
      AND bs.revoked_at IS NULL AND bs.expires_at > now()
      AND bs.status NOT IN ('revoked', 'expired')
) OR EXISTS (
    SELECT 1 FROM secret_leases sl
    WHERE sl.workspace_id = $1 AND sl.conversation_id = $2
      AND sl.revoked_at IS NULL AND sl.expires_at > now()
) AS active;

-- name: GetGroupForUpdate :one
SELECT * FROM conversations WHERE workspace_id = $1 AND id = $2 AND type = 'group' FOR UPDATE;

-- name: GetConversationType :one
SELECT type FROM conversations WHERE workspace_id = $1 AND id = $2;

-- name: ApplyGroupPlan :exec
UPDATE conversations
SET turns_since_human = $3, paused = $4, pause_reason = $5, rr_index = $6, summary = $7
WHERE workspace_id = $1 AND id = $2 AND type = 'group';

-- name: IncrementGroupTurnsSinceHuman :execrows
UPDATE conversations
SET turns_since_human = turns_since_human + 1
WHERE workspace_id = $1 AND id = $2 AND type = 'group';

-- name: ListRecentGroupBotSpeakers :many
SELECT m.sender_bot_id FROM messages m
WHERE m.workspace_id = $1 AND m.conversation_id = $2
  AND m.sender_type = 'bot' AND m.kind = 'text' AND m.sender_bot_id IS NOT NULL AND m.thread_root_id IS NULL
  AND m.position > COALESCE((
      SELECT max(h.position) FROM messages h
      WHERE h.workspace_id = $1 AND h.conversation_id = $2
        AND h.sender_type = 'user' AND h.kind = 'text' AND h.thread_root_id IS NULL
  ), 0)
ORDER BY m.position DESC
LIMIT sqlc.arg(speaker_limit)::int;

-- name: ListGroupTranscript :many
SELECT id, position, sender_type, sender_user_id, sender_bot_id, content, kind
FROM messages
WHERE workspace_id = $1 AND conversation_id = $2 AND kind IN ('text', 'progress') AND thread_root_id IS NULL
ORDER BY position ASC;

-- name: GroupSpend :one
SELECT
    COALESCE(sum(COALESCE(u.cost_micros, u.internal_charge_micros)), 0)::bigint AS spent_micros,
    (CASE WHEN bool_or(u.cost_micros IS NULL AND u.internal_charge_micros IS NULL AND u.reserved_micros IS NULL AND (u.billing_kind = 'metered' OR u.subscription_budgeted)) THEN 1 ELSE 0 END)::int AS unknown_rows
FROM usage_records u
JOIN bot_turns t ON t.workspace_id = u.workspace_id AND t.id = u.turn_id
WHERE u.workspace_id = $1 AND t.conversation_id = $2 AND u.turn_id IS NOT NULL;

-- name: HasGroupBudgetWarning :one
SELECT EXISTS(
    SELECT 1 FROM messages
    WHERE workspace_id = $1 AND conversation_id = $2 AND kind = 'system'
      AND metadata->>'budgetWarning' = 'true'
) AS warned;

-- name: CreateGroupBudgetApproval :one
INSERT INTO approvals(workspace_id, bot_id, conversation_id, kind, payload)
VALUES ($1, $2, $3, 'raise_budget', sqlc.arg(payload))
ON CONFLICT (workspace_id, conversation_id) WHERE status = 'pending' AND kind = 'raise_budget' AND budget_id IS NULL
DO NOTHING
RETURNING id;

-- name: MarkGroupRead :execrows
UPDATE conversation_members
SET last_read_position = GREATEST(last_read_position, COALESCE(sqlc.narg(position)::bigint, (
    SELECT max(position) FROM messages WHERE messages.workspace_id = $1 AND messages.conversation_id = $2 AND thread_root_id IS NULL
), 0))
WHERE workspace_id = $1 AND conversation_id = $2 AND member_type = 'user' AND member_id = $3
  AND (sqlc.narg(position)::bigint IS NULL OR EXISTS (
      SELECT 1 FROM messages msg
      WHERE msg.workspace_id = $1 AND msg.conversation_id = $2
        AND msg.position = sqlc.narg(position)::bigint AND msg.kind = 'text' AND msg.thread_root_id IS NULL
  ));

-- SPDX-License-Identifier: AGPL-3.0-only
