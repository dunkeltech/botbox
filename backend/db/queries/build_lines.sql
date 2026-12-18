-- SPDX-License-Identifier: AGPL-3.0-only

-- name: LockWorkspaceBuildLines :exec
SELECT pg_advisory_xact_lock(hashtext('build_lines'), hashtext($1::uuid::text));

-- name: CountBuildLines :one
SELECT count(*) FROM build_lines WHERE workspace_id = $1;

-- name: ListBuildLines :many
SELECT sqlc.embed(l), c.lead_bot_id
FROM build_lines l
JOIN conversations c ON c.workspace_id = l.workspace_id AND c.id = l.conversation_id
WHERE l.workspace_id = $1
ORDER BY lower(l.name), l.id;

-- name: GetBuildLine :one
SELECT sqlc.embed(l), c.lead_bot_id
FROM build_lines l
JOIN conversations c ON c.workspace_id = l.workspace_id AND c.id = l.conversation_id
WHERE l.workspace_id = $1 AND l.id = $2;

-- name: ListBuildLineBots :many
SELECT lb.line_id, lb.role_key, b.id, b.name, b.avatar_seed
FROM build_line_bots lb
JOIN bots b ON b.workspace_id = lb.workspace_id AND b.id = lb.bot_id
WHERE lb.workspace_id = $1
ORDER BY lb.line_id, lb.position;

-- name: InsertBuildLine :one
INSERT INTO build_lines (
    workspace_id, conversation_id, name, git_provider, git_origin, project_path, git_token_secret_id, definition,
    run_budget_micros, run_time_limit_minutes, max_parallel_runs, created_by_user_id, auto_label
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
RETURNING *;

-- name: UpdateBuildLine :one
UPDATE build_lines
SET name = $3, git_provider = $4, git_origin = $5, project_path = $6, git_token_secret_id = $7, definition = $8,
    run_budget_micros = $9, run_time_limit_minutes = $10, max_parallel_runs = $11, auto_label = $12,
    version = version + 1, updated_at = now()
WHERE workspace_id = $1 AND id = $2
RETURNING *;

-- name: DeleteBuildLine :exec
DELETE FROM build_lines WHERE workspace_id = $1 AND id = $2;

-- name: DeleteBuildLineBots :exec
DELETE FROM build_line_bots WHERE workspace_id = $1 AND line_id = $2;

-- name: InsertBuildLineBot :exec
INSERT INTO build_line_bots (workspace_id, line_id, bot_id, role_key, position)
VALUES ($1, $2, $3, $4, $5);

-- name: SetGroupLead :exec
UPDATE conversations SET lead_bot_id = $3
WHERE workspace_id = $1 AND id = $2 AND type = 'group';

-- name: ConversationHasBuildLine :one
SELECT EXISTS (
    SELECT 1 FROM build_lines WHERE workspace_id = $1 AND conversation_id = $2
) AS found;

-- name: CountMissingBuildLineBots :one
-- Bots of the line that are no longer members of its chat.
SELECT count(*)
FROM build_lines l
JOIN build_line_bots lb ON lb.workspace_id = l.workspace_id AND lb.line_id = l.id
WHERE l.workspace_id = $1 AND l.conversation_id = $2
  AND NOT EXISTS (
    SELECT 1 FROM conversation_members m
    WHERE m.workspace_id = l.workspace_id AND m.conversation_id = l.conversation_id
      AND m.member_type = 'bot' AND m.member_id = lb.bot_id
  );

-- name: GetBuildLineForRun :one
SELECT * FROM build_lines WHERE workspace_id = $1 AND id = $2 FOR SHARE;

-- name: GetBuildLineTokenSecret :one
SELECT * FROM workspace_secrets WHERE workspace_id = $1 AND id = $2;

-- name: BotInBuildLine :one
-- Bots of a build line never merge themselves (ADR-0070).
SELECT EXISTS (SELECT 1 FROM build_line_bots WHERE workspace_id = $1 AND bot_id = $2) AS found;
