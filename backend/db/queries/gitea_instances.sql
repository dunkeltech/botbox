-- name: ListGiteaInstances :many
SELECT * FROM gitea_instances WHERE workspace_id = $1 ORDER BY origin;

-- name: GetGiteaInstance :one
SELECT * FROM gitea_instances WHERE workspace_id = $1 AND origin = $2;

-- name: LockGiteaInstance :one
SELECT * FROM gitea_instances WHERE workspace_id = $1 AND origin = $2 FOR SHARE;

-- name: CreateGiteaInstance :one
INSERT INTO gitea_instances (workspace_id, origin, name)
SELECT $1, $2, $3 WHERE (SELECT count(*) FROM gitea_instances WHERE workspace_id = $1) < 20
RETURNING *;

-- name: DeleteGiteaInstance :execrows
DELETE FROM gitea_instances WHERE workspace_id = $1 AND origin = $2;

-- name: RevokeGiteaInstanceSessions :many
UPDATE broker_sessions SET status = 'revoked', revoked_at = now(), capture_suppressed = TRUE,
    takeover_user_id = NULL, updated_at = now()
WHERE workspace_id = $1 AND origin = $2 AND adapter_id = 'gitea_web' AND revoked_at IS NULL
RETURNING id;

-- name: LockGiteaWorkspace :one
SELECT id FROM workspaces WHERE id = $1 FOR UPDATE;

-- name: CancelGiteaInstanceRequests :many
UPDATE secret_requests SET status = 'cancelled', error_code = 'instance_removed',
    operation_id = NULL, updated_at = now()
WHERE workspace_id = $1 AND target_origin = $2 AND kind IN ('browser_login','cli_egress')
    AND adapter_id IN ('gitea_web','gitea_api','gitea_git') AND status IN ('pending', 'fulfilling')
RETURNING *;

-- name: ListBotGiteaInstances :many
SELECT gi.* FROM bot_gitea_instances bgi
JOIN gitea_instances gi ON gi.workspace_id = bgi.workspace_id AND gi.origin = bgi.origin
WHERE bgi.workspace_id = $1 AND bgi.bot_id = $2 ORDER BY gi.origin;

-- name: LockBotGiteaInstance :one
SELECT origin FROM bot_gitea_instances WHERE workspace_id = $1 AND bot_id = $2 AND origin = $3 FOR SHARE;

-- name: AssignBotGiteaInstance :exec
INSERT INTO bot_gitea_instances (workspace_id, bot_id, origin) VALUES ($1, $2, $3);

-- name: RemoveBotGiteaInstance :exec
DELETE FROM bot_gitea_instances WHERE workspace_id = $1 AND bot_id = $2 AND origin = $3;

-- name: RevokeBotGiteaInstanceSessions :many
UPDATE broker_sessions SET status = 'revoked', revoked_at = now(), capture_suppressed = TRUE,
    takeover_user_id = NULL, updated_at = now()
WHERE workspace_id = $1 AND bot_id = $2 AND origin = $3 AND adapter_id = 'gitea_web' AND revoked_at IS NULL
RETURNING id;

-- name: CancelBotGiteaInstanceRequests :many
UPDATE secret_requests SET status = 'cancelled', error_code = 'instance_removed', operation_id = NULL, updated_at = now()
WHERE workspace_id = $1 AND bot_id = $2 AND target_origin = $3 AND kind IN ('browser_login','cli_egress')
    AND adapter_id IN ('gitea_web','gitea_api','gitea_git') AND status IN ('pending', 'fulfilling')
RETURNING *;

-- name: BlockGiteaWorkspaceSecretsForBot :exec
INSERT INTO gitea_workspace_secret_blocks(workspace_id, bot_id, secret_id)
SELECT s.workspace_id, sqlc.arg(bot_id)::uuid, s.id FROM workspace_secrets s
WHERE s.workspace_id = $1 AND s.domain_match = $2 AND s.adapter_id IN ('gitea_api', 'gitea_git')
ON CONFLICT DO NOTHING;

-- name: ListBlockedGiteaWorkspaceSecretsForBot :many
SELECT secret_id FROM gitea_workspace_secret_blocks WHERE workspace_id = $1 AND bot_id = $2;

-- name: HasSavedGiteaCredential :one
SELECT EXISTS (
    SELECT 1 FROM bot_secrets s
    WHERE s.workspace_id = sqlc.arg(workspace_id)::uuid AND s.bot_id = sqlc.arg(bot_id)::uuid
      AND s.adapter_id = sqlc.arg(adapter_id)::varchar AND s.domain_match = sqlc.arg(domain_match)::varchar
      AND NOT s.match_subdomains AND s.path_prefix IN ('', '/')
    UNION ALL
    SELECT 1 FROM workspace_secrets s
    WHERE s.workspace_id = sqlc.arg(workspace_id)::uuid
      AND s.adapter_id = sqlc.arg(adapter_id)::varchar AND s.domain_match = sqlc.arg(domain_match)::varchar
      AND NOT s.match_subdomains AND s.path_prefix IN ('', '/')
      AND NOT EXISTS (
          SELECT 1 FROM gitea_workspace_secret_blocks b
          WHERE b.workspace_id = s.workspace_id AND b.bot_id = sqlc.arg(bot_id)::uuid AND b.secret_id = s.id
      )
);

-- name: UnblockGiteaWorkspaceSecretForBot :exec
DELETE FROM gitea_workspace_secret_blocks WHERE workspace_id = $1 AND bot_id = $2 AND secret_id = $3;

-- name: DeleteBotGiteaCredentials :exec
DELETE FROM bot_secrets WHERE workspace_id = $1 AND bot_id = $2 AND domain_match = $3 AND adapter_id IN ('gitea_api', 'gitea_git');

-- name: DeleteInstanceBotGiteaCredentials :exec
DELETE FROM bot_secrets WHERE workspace_id = $1 AND domain_match = $2 AND adapter_id IN ('gitea_api', 'gitea_git');

-- name: DeleteInstanceWorkspaceGiteaCredentials :exec
DELETE FROM workspace_secrets WHERE workspace_id = $1 AND domain_match = $2 AND adapter_id IN ('gitea_api', 'gitea_git');

-- name: RevokeBotGiteaLeases :exec
UPDATE secret_leases SET revoked_at = now(), revocation_reason = 'instance_removed'
WHERE workspace_id = $1 AND bot_id = $2 AND domain_match = $3 AND adapter_id IN ('gitea_api', 'gitea_git') AND revoked_at IS NULL;

-- name: RevokeInstanceGiteaLeases :exec
UPDATE secret_leases SET revoked_at = now(), revocation_reason = 'instance_removed'
WHERE workspace_id = $1 AND domain_match = $2 AND adapter_id IN ('gitea_api', 'gitea_git') AND revoked_at IS NULL;

-- name: ListGiteaAssignedBots :many
SELECT bot_id FROM bot_gitea_instances WHERE workspace_id = $1 AND origin = $2;

-- name: ListKnownGiteaOrigins :many
SELECT origin FROM gitea_known_origins WHERE workspace_id = $1 ORDER BY origin;

-- SPDX-License-Identifier: AGPL-3.0-only
