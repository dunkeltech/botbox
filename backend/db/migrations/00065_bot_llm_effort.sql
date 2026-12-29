-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Reasoning effort of the bot's own turns (ADR-0072). NULL sends no effort, so
-- existing bots keep the default of their CLI.
ALTER TABLE bots
    ADD COLUMN llm_effort TEXT
        CHECK (llm_effort IS NULL OR llm_effort IN ('low', 'medium', 'high', 'xhigh', 'max'));
