-- SPDX-License-Identifier: AGPL-3.0-only

-- name: GetBotConversationSummary :one
SELECT * FROM bot_conversation_summaries
WHERE workspace_id = $1 AND bot_id = $2 AND conversation_id = $3;

-- name: UpsertBotConversationSummary :exec
INSERT INTO bot_conversation_summaries (workspace_id, bot_id, conversation_id, summary, through_position, model, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, sqlc.arg(updated_at)::timestamptz)
ON CONFLICT (workspace_id, bot_id, conversation_id) DO UPDATE
SET summary = EXCLUDED.summary,
    through_position = EXCLUDED.through_position,
    model = EXCLUDED.model,
    updated_at = EXCLUDED.updated_at;

-- name: SetBotTurnSummaryModel :execrows
UPDATE bot_turns SET summary_model = sqlc.narg(summary_model)::text
WHERE workspace_id = $1 AND id = $2 AND status = 'running';
