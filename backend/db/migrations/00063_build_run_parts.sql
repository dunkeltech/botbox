-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- The lead bot splits a step into parts that several bots build in parallel
-- (ADR-0070, stage 4).
CREATE TABLE build_run_subtasks (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    run_id UUID NOT NULL,
    visit INT NOT NULL,
    position INT NOT NULL CHECK (position >= 0),
    title VARCHAR(200) NOT NULL CHECK (char_length(btrim(title)) > 0),
    instructions TEXT NOT NULL CHECK (char_length(instructions) <= 4000),
    branch VARCHAR(255) NOT NULL,
    bot_id UUID,
    -- A part may end once without a result before the step fails.
    nudged BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, run_id, visit, position),
    FOREIGN KEY (workspace_id, run_id) REFERENCES build_runs (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, bot_id) REFERENCES bots (workspace_id, id) ON DELETE SET NULL (bot_id)
);

ALTER TABLE build_run_turns
    ADD CONSTRAINT build_run_turns_subtask_fk FOREIGN KEY (workspace_id, subtask_id)
        REFERENCES build_run_subtasks (workspace_id, id) ON DELETE CASCADE;
ALTER TABLE build_run_results
    ADD CONSTRAINT build_run_results_subtask_fk FOREIGN KEY (workspace_id, subtask_id)
        REFERENCES build_run_subtasks (workspace_id, id) ON DELETE CASCADE;
