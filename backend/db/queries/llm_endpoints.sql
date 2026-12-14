-- name: CreateLLMEndpoint :one
INSERT INTO llm_endpoints (
    id, workspace_id, name, base_url, kek_id, wrapped_dek, encrypted_value,
    anthropic_base_url, gemini_base_url, openai_responses, auth_header, token_expires_at, anthropic_subscription_header
)
VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    sqlc.narg(anthropic_base_url), sqlc.narg(gemini_base_url), sqlc.arg(openai_responses), sqlc.arg(auth_header),
    sqlc.narg(token_expires_at), sqlc.narg(anthropic_subscription_header)
)
RETURNING *;

-- name: ListLLMEndpoints :many
SELECT e.*,
       (SELECT count(*) FROM bots b WHERE b.workspace_id = e.workspace_id AND b.llm_endpoint_id = e.id)::integer AS bot_count
FROM llm_endpoints e
WHERE e.workspace_id = $1
ORDER BY lower(e.name) ASC, e.id ASC;

-- name: GetLLMEndpoint :one
SELECT *
FROM llm_endpoints
WHERE workspace_id = $1 AND id = $2;

-- name: GetLLMEndpointForUpdate :one
SELECT *
FROM llm_endpoints
WHERE workspace_id = $1 AND id = $2
FOR UPDATE;

-- name: UpdateLLMEndpoint :one
UPDATE llm_endpoints
SET name = $3,
    base_url = $4,
    kek_id = $5,
    wrapped_dek = $6,
    encrypted_value = $7,
    anthropic_base_url = sqlc.narg(anthropic_base_url),
    gemini_base_url = sqlc.narg(gemini_base_url),
    openai_responses = sqlc.arg(openai_responses),
    auth_header = sqlc.arg(auth_header),
    token_expires_at = sqlc.narg(token_expires_at),
    anthropic_subscription_header = sqlc.narg(anthropic_subscription_header),
    updated_at = now()
WHERE workspace_id = $1 AND id = $2
RETURNING *;

-- name: CountBotsUsingLLMEndpoint :one
SELECT count(*)::integer
FROM bots
WHERE workspace_id = $1 AND llm_endpoint_id = $2;

-- name: DeleteLLMEndpoint :execrows
DELETE FROM llm_endpoints
WHERE workspace_id = $1 AND id = $2;

-- name: GetBotLLMEndpoint :one
-- The egress worker resolves the upstream for each request, so a changed
-- endpoint URL or key takes effect without restarting the bot computer.
-- Any provider may be bound: Pi uses the endpoint as its model server, other
-- runners route through it as an AI gateway (ADR-0064).
SELECT e.*, b.llm_provider AS bot_provider
FROM bots b
JOIN llm_endpoints e ON e.workspace_id = b.workspace_id AND e.id = b.llm_endpoint_id
WHERE b.workspace_id = $1 AND b.id = $2;

-- name: ListLLMEndpointsForKEKRotation :many
SELECT id, workspace_id, kek_id, wrapped_dek, encrypted_value
FROM llm_endpoints
WHERE wrapped_dek IS NOT NULL
  AND encrypted_value IS NOT NULL
  AND kek_id <> $1
ORDER BY created_at ASC, id ASC
FOR UPDATE;

-- name: UpdateLLMEndpointWrappedDEK :exec
UPDATE llm_endpoints
SET kek_id = $3,
    wrapped_dek = $4,
    updated_at = now()
WHERE workspace_id = $1 AND id = $2;

-- SPDX-License-Identifier: AGPL-3.0-only

-- name: ListBotProvidersUsingLLMEndpoint :many
-- An endpoint must keep serving the protocols of its bound bots, so an
-- update that drops one is refused (ADR-0064).
SELECT DISTINCT llm_provider
FROM bots
WHERE workspace_id = $1 AND llm_endpoint_id = $2;
