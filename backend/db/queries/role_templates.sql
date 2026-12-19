-- SPDX-License-Identifier: AGPL-3.0-only

-- name: LockWorkspaceRoleTemplates :exec
SELECT pg_advisory_xact_lock(hashtext('role_templates'), hashtext($1::uuid::text));

-- name: ListRoleTemplates :many
-- The editor's name is empty after the person left the workspace.
SELECT sqlc.embed(t), COALESCE(u.display_name, '')::text AS updated_by_name
FROM role_templates t
LEFT JOIN workspace_members wm ON wm.workspace_id = t.workspace_id AND wm.user_id = t.updated_by_user_id
LEFT JOIN users u ON u.id = wm.user_id
WHERE t.workspace_id = $1
ORDER BY lower(t.name), t.id;

-- name: GetRoleTemplate :one
SELECT * FROM role_templates
WHERE workspace_id = $1 AND id = $2;

-- name: CountRoleTemplates :one
SELECT count(*) FROM role_templates
WHERE workspace_id = $1;

-- name: CreateRoleTemplate :one
INSERT INTO role_templates (workspace_id, name, content, updated_by_user_id)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: UpdateRoleTemplate :one
UPDATE role_templates
SET name = $3, content = $4, updated_by_user_id = $5, version = version + 1, updated_at = now()
WHERE workspace_id = $1 AND id = $2
RETURNING *;

-- name: DeleteRoleTemplate :execrows
DELETE FROM role_templates
WHERE workspace_id = $1 AND id = $2;

-- name: ListRoleTemplateBots :many
SELECT id, name, avatar_seed, role_template_id, role_addition
FROM bots
WHERE workspace_id = $1 AND role_template_id IS NOT NULL
ORDER BY created_at, id;

-- name: LockBotsByRoleTemplate :many
SELECT * FROM bots
WHERE workspace_id = $1 AND role_template_id = sqlc.arg(role_template_id)::uuid
ORDER BY id
FOR NO KEY UPDATE;

-- name: LockBotsByIDs :many
SELECT * FROM bots
WHERE workspace_id = $1 AND id = ANY (sqlc.arg(bot_ids)::uuid[])
ORDER BY id
FOR NO KEY UPDATE;

-- name: SetBotRole :exec
UPDATE bots
SET description = $3, role_template_id = sqlc.narg(role_template_id)::uuid, role_addition = $4, updated_at = now()
WHERE workspace_id = $1 AND id = $2;

-- name: DetachBotsFromRoleTemplate :many
-- The bots keep the complete text as their own role.
UPDATE bots
SET role_template_id = NULL, role_addition = '', updated_at = now()
WHERE workspace_id = $1 AND role_template_id = sqlc.arg(role_template_id)::uuid
RETURNING id;
