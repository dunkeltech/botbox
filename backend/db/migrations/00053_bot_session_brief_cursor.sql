-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- The highest group message position the saved CLI session has received in
-- a group brief. A resumed session keeps every earlier brief, so later turns
-- send only newer messages (ADR-0061). Zero means the next turn sends the
-- full brief, which is also the state of every session saved before this.
ALTER TABLE bot_sessions
    ADD COLUMN brief_position BIGINT NOT NULL DEFAULT 0 CHECK (brief_position >= 0);
