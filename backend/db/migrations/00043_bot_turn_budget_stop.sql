-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- The LLM proxy runs in another process. It marks the running turn when it
-- denies a model request for budget, and the worker ends that turn as
-- budget_exceeded instead of waiting for the CLI's retry loop (ADR-0048).
ALTER TABLE bot_turns ADD COLUMN budget_stopped BOOLEAN NOT NULL DEFAULT false;
