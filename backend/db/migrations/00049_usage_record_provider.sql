-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Store the canonical provider (matching model_prices.provider) on each usage
-- record so subscription summaries and unresolved requests show which provider
-- price applies regardless of bot alias or desktop plan overrides.
ALTER TABLE usage_records
    ADD COLUMN provider TEXT NOT NULL DEFAULT '';

UPDATE usage_records u
SET provider = CASE b.llm_provider
    WHEN 'claude' THEN 'anthropic'
    WHEN 'codex' THEN 'openai'
    WHEN 'agy' THEN 'google'
    WHEN 'google-acp' THEN 'google'
    ELSE b.llm_provider
END
FROM bots b
WHERE b.workspace_id = u.workspace_id
  AND b.id = u.bot_id
  AND u.provider = '';
