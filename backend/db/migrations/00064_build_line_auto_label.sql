-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- A line can pick up open issues that carry a label (ADR-0070).
ALTER TABLE build_lines
    ADD COLUMN auto_label VARCHAR(100) CHECK (auto_label IS NULL OR char_length(btrim(auto_label)) BETWEEN 1 AND 100),
    ADD COLUMN auto_checked_at TIMESTAMPTZ;

CREATE INDEX build_lines_auto_label ON build_lines (auto_checked_at) WHERE auto_label IS NOT NULL;
