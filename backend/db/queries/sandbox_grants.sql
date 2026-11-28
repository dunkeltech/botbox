-- name: CreateSandboxHTTPGrant :one
INSERT INTO sandbox_http_grants (
    workspace_id,
    source_bot_id,
    destination_bot_id,
    destination_port,
    protocol,
    created_by,
    approval_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: CreateSandboxHTTPGrantIfNotExists :one
INSERT INTO sandbox_http_grants (
    workspace_id,
    source_bot_id,
    destination_bot_id,
    destination_port,
    protocol,
    created_by,
    approval_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (workspace_id, source_bot_id, destination_bot_id, destination_port, protocol) DO NOTHING
RETURNING *;

-- name: GetSandboxHTTPGrantByWorkspaceAndID :one
SELECT *
FROM sandbox_http_grants
WHERE workspace_id = $1 AND id = $2;

-- name: GetSandboxHTTPGrantByRoute :one
SELECT *
FROM sandbox_http_grants
WHERE workspace_id = $1
  AND source_bot_id = $2
  AND destination_bot_id = $3
  AND destination_port = $4
  AND protocol = $5;

-- name: ListSandboxHTTPGrantsByWorkspace :many
SELECT g.id,
       g.workspace_id,
       g.source_bot_id,
       sb.name AS source_bot_name,
       sb.avatar_seed AS source_bot_avatar_seed,
       g.destination_bot_id,
       db.name AS destination_bot_name,
       db.avatar_seed AS destination_bot_avatar_seed,
       COALESCE(de.status, 'stopped')::text AS destination_status,
       g.destination_port,
       g.protocol,
       g.approval_id,
       g.created_at,
       COALESCE(NULLIF(btrim(u.display_name), ''), u.email, '')::text AS created_by_name
FROM sandbox_http_grants g
JOIN bots sb ON sb.workspace_id = g.workspace_id AND sb.id = g.source_bot_id
JOIN bots db ON db.workspace_id = g.workspace_id AND db.id = g.destination_bot_id
LEFT JOIN environments de ON de.bot_id = db.id
LEFT JOIN users u ON u.id = g.created_by
WHERE g.workspace_id = $1
ORDER BY g.created_at DESC;

-- name: ListSandboxHTTPGrantsTouchingBot :many
SELECT id, workspace_id, source_bot_id, destination_bot_id
FROM sandbox_http_grants
WHERE workspace_id = $1
  AND (source_bot_id = $2 OR destination_bot_id = $2);

-- name: DeleteSandboxHTTPGrant :one
DELETE FROM sandbox_http_grants
WHERE workspace_id = $1 AND id = $2
RETURNING *;

-- name: ListWorkspaceAdminUserIDs :many
SELECT user_id
FROM workspace_members
WHERE workspace_id = $1
  AND role IN ('owner', 'admin')
ORDER BY joined_at ASC;

-- name: GetWorkspaceBotByID :one
SELECT id, workspace_id, name, avatar_seed
FROM bots
WHERE workspace_id = $1 AND id = $2;

-- name: LockSandboxApprovalRequests :exec
SELECT pg_advisory_xact_lock(hashtext('sandbox-http:' || sqlc.arg(workspace_id)::uuid::text), hashtext(sqlc.arg(source_bot_id)::uuid::text));

-- name: GetPendingSandboxApprovalByRoute :one
SELECT id
FROM approvals
WHERE workspace_id = $1 AND bot_id = $2 AND conversation_id = $3
  AND kind = 'sandbox_http' AND status = 'pending'
  AND payload ->> 'destinationBotId' = sqlc.arg(destination_bot_id)::text
  AND payload ->> 'destinationPort' = sqlc.arg(destination_port)::text
ORDER BY created_at, id
LIMIT 1;

-- name: CountSandboxApprovalsForTurn :one
SELECT count(*)
FROM approvals
WHERE workspace_id = $1 AND bot_id = $2 AND conversation_id = $3
  AND kind = 'sandbox_http' AND payload ->> 'turnId' = sqlc.arg(turn_id)::text;

-- name: ListSandboxDestinationBots :many
SELECT id, name
FROM bots
WHERE workspace_id = $1
  AND id <> sqlc.arg(caller_bot_id)
  AND (sqlc.narg(after_bot_id)::uuid IS NULL OR id > sqlc.narg(after_bot_id)::uuid)
ORDER BY id
LIMIT sqlc.arg(page_limit);

-- SPDX-License-Identifier: AGPL-3.0-only
