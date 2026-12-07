-- SPDX-License-Identifier: AGPL-3.0-only

-- name: CreateBotTurnGitSnapshot :one
INSERT INTO bot_turn_git_snapshots (
    id,
    workspace_id,
    bot_id,
    conversation_id,
    turn_id,
    repo_path,
    repo_name,
    branch,
    head_sha,
    base_sha,
    files_changed,
    additions,
    deletions,
    files_json,
    untracked_files,
    diff_text,
    truncated
)
VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17
)
RETURNING *;

-- name: GetBotTurnGitSnapshot :one
SELECT *
FROM bot_turn_git_snapshots
WHERE workspace_id = $1 AND bot_id = $2 AND id = $3;

-- name: ListConversationGitSnapshots :many
SELECT *
FROM bot_turn_git_snapshots
WHERE workspace_id = $1 AND conversation_id = $2
ORDER BY created_at DESC
LIMIT $3;
