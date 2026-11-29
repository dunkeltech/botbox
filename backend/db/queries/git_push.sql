-- name: LockGitPushGate :exec
-- Serialize push decisions of one bot, so two concurrent pushes cannot open
-- two cards for the same ref (ADR-0047).
SELECT pg_advisory_xact_lock(hashtext('git-push:' || sqlc.arg(workspace_id)::uuid::text), hashtext(sqlc.arg(bot_id)::uuid::text));

-- name: ListPushApprovalsForRef :many
-- Cards for one repository and ref in one conversation, newest first. The ref
-- compares in lower case like the gate does. A missed old row only holds a
-- push, it never lets one through.
SELECT id, status, payload
FROM approvals
WHERE workspace_id = $1 AND conversation_id = $2 AND bot_id = $3
  AND kind = 'push_protected'
  AND payload->>'repository' = sqlc.arg(repository)::text
  AND lower(payload->>'ref') = lower(sqlc.arg(ref)::text)
ORDER BY created_at DESC
LIMIT 200;

-- name: CountPushApprovalsForTurn :one
SELECT count(*)
FROM approvals
WHERE workspace_id = $1 AND conversation_id = $2 AND bot_id = $3
  AND kind = 'push_protected'
  AND payload->>'turnId' = sqlc.arg(turn_id)::text;

-- name: ListBotAskRules :many
-- A push with no running turn has no conversation. The gate then checks the
-- bot's own rules and those of every group the bot belongs to.
SELECT b.ask_before
FROM bots b
WHERE b.workspace_id = $1 AND b.id = $2
UNION ALL
SELECT c.ask_before
FROM conversations c
JOIN conversation_members m
  ON m.workspace_id = c.workspace_id AND m.conversation_id = c.id
 AND m.member_type = 'bot' AND m.member_id = $2
WHERE c.workspace_id = $1 AND c.type = 'group';

-- SPDX-License-Identifier: AGPL-3.0-only
