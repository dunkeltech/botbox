-- name: CreateBot :one
INSERT INTO bots (
    workspace_id,
    owner_user_id,
    name,
    description,
    avatar_seed,
    llm_mode,
    llm_provider,
    llm_model,
    google_cloud_project,
    driver_type,
    reply_language,
    turn_timeout_minutes,
    ask_before,
    llm_endpoint_id,
    llm_context_window,
    llm_image_input,
    summary_model,
    summary_effort,
    llm_effort,
    role_template_id,
    role_addition
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, COALESCE(sqlc.narg(turn_timeout_minutes)::integer, 10), COALESCE(sqlc.narg(ask_before)::jsonb, '[]'::jsonb),
    sqlc.narg(llm_endpoint_id)::uuid, sqlc.narg(llm_context_window)::integer, sqlc.arg(llm_image_input)::boolean,
    sqlc.narg(summary_model)::text, sqlc.narg(summary_effort)::text,
    sqlc.narg(llm_effort)::text,
    sqlc.narg(role_template_id)::uuid, sqlc.arg(role_addition)::text)
RETURNING *;

-- name: ListBotsByWorkspace :many
SELECT *
FROM bots
WHERE workspace_id = $1
ORDER BY created_at ASC, name ASC;

-- name: GetBotByWorkspaceAndID :one
SELECT *
FROM bots
WHERE workspace_id = $1 AND id = $2;

-- name: LockBotByWorkspaceAndID :one
SELECT *
FROM bots
WHERE workspace_id = $1 AND id = $2
FOR NO KEY UPDATE;

-- name: UpdateBotByWorkspaceAndID :one
UPDATE bots
SET name = $3,
    description = $4,
    avatar_seed = $5,
    llm_mode = $6,
    llm_provider = $7,
    llm_model = $8,
    google_cloud_project = $9,
    driver_type = $10,
    reply_language = $11,
    turn_timeout_minutes = COALESCE(sqlc.narg(turn_timeout_minutes)::integer, turn_timeout_minutes),
    ask_before = COALESCE(sqlc.narg(ask_before)::jsonb, ask_before),
    llm_endpoint_id = sqlc.narg(llm_endpoint_id)::uuid,
    llm_context_window = sqlc.narg(llm_context_window)::integer,
    llm_image_input = sqlc.arg(llm_image_input)::boolean,
    summary_model = sqlc.narg(summary_model)::text,
    summary_effort = sqlc.narg(summary_effort)::text,
    llm_effort = sqlc.narg(llm_effort)::text,
    role_template_id = sqlc.narg(role_template_id)::uuid,
    role_addition = sqlc.arg(role_addition)::text,
    updated_at = now()
WHERE workspace_id = $1 AND id = $2
RETURNING *;

-- name: DeleteBotByWorkspaceAndID :execrows
DELETE FROM bots
WHERE workspace_id = $1 AND id = $2;

-- SPDX-License-Identifier: AGPL-3.0-only
