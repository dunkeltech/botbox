-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- A proxy request that was cut off before the provider confirmed its usage
-- is settled from an estimate instead of blocking budgets (ADR-0063). The
-- flag keeps such rows visible to admins until one confirms or corrects them.
ALTER TABLE usage_records
    ADD COLUMN usage_estimated BOOLEAN NOT NULL DEFAULT FALSE;
