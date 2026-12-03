-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- Keep the explanation outside the payload used to deduplicate pending cards.
ALTER TABLE approvals
    ADD COLUMN egress_reason text NOT NULL DEFAULT ''
    CHECK (egress_reason = '' OR (kind = 'new_host' AND char_length(egress_reason) <= 300));
