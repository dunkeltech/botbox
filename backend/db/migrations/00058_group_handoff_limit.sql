-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Maximum consecutive back-and-forth handoffs between the same pair of bots
-- before pausing for a human; 0 disables loop detection (turn limit still applies).
ALTER TABLE conversations
    ADD COLUMN handoff_limit INTEGER NOT NULL DEFAULT 3 CHECK (handoff_limit >= 0 AND handoff_limit <= 100);
