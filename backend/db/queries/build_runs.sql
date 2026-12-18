-- SPDX-License-Identifier: AGPL-3.0-only

-- name: InsertBuildRun :one
INSERT INTO build_runs (
    workspace_id, line_id, conversation_id, issue_number, issue_title, issue_url, issue_body, definition,
    budget_micros, time_limit_minutes, started_by_user_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING *;

-- name: GetBuildRun :one
SELECT * FROM build_runs WHERE workspace_id = $1 AND id = $2;

-- name: LockBuildRun :one
SELECT * FROM build_runs WHERE workspace_id = $1 AND id = $2 FOR UPDATE;

-- name: ListActiveBuildRuns :many
-- The engine visits every unfinished run across workspaces.
SELECT workspace_id, id FROM build_runs
WHERE status IN ('queued', 'running', 'waiting')
ORDER BY created_at, id;

-- name: CountBusyBuildRuns :one
SELECT count(*) FROM build_runs
WHERE workspace_id = $1 AND line_id = $2 AND status IN ('running', 'waiting');

-- name: FirstQueuedBuildRun :one
SELECT id FROM build_runs
WHERE workspace_id = $1 AND line_id = $2 AND status = 'queued'
ORDER BY created_at, id LIMIT 1;

-- name: CountActiveBuildRunsOfLine :one
SELECT count(*) FROM build_runs
WHERE workspace_id = $1 AND line_id = $2 AND status IN ('queued', 'running', 'waiting');

-- name: ListBuildRuns :many
SELECT sqlc.embed(r), l.name AS line_name FROM build_runs r
JOIN build_lines l ON l.workspace_id = r.workspace_id AND l.id = r.line_id
WHERE r.workspace_id = $1 AND (sqlc.narg(line_id)::uuid IS NULL OR r.line_id = sqlc.narg(line_id)::uuid)
  AND (NOT sqlc.arg(active_only)::boolean OR r.status IN ('queued', 'running', 'waiting'))
ORDER BY r.created_at DESC, r.id
LIMIT sqlc.arg(row_limit)::int;

-- name: SaveBuildRun :exec
UPDATE build_runs SET
    status = $3, wait_reason = $4, phase = $5, step_key = $6, visit = $7, attempts = $8, nudged = $9,
    feedback = $10, merge_request = $11, branch = $12, head_sha = $13, budget_micros = $14,
    deadline_at = $15, waiting_since = $16, error_code = $17, started_at = $18, finished_at = $19,
    updated_at = now()
WHERE workspace_id = $1 AND id = $2;

-- name: InsertBuildRunTurn :exec
INSERT INTO build_run_turns (workspace_id, turn_id, run_id, visit, step_key, bot_id, purpose, subtask_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: CreateBuildRunBotTurn :one
-- The continuation prompt carries the run context instead of the group brief.
-- The ID is chosen first because the prompt names it.
INSERT INTO bot_turns (id, workspace_id, bot_id, conversation_id, message_id, continuation_prompt)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: GetBuildRunTurn :one
SELECT rt.*, r.status AS run_status FROM build_run_turns rt
JOIN build_runs r ON r.workspace_id = rt.workspace_id AND r.id = rt.run_id
WHERE rt.workspace_id = $1 AND rt.turn_id = $2;

-- name: ListBuildRunVisitTurns :many
SELECT rt.turn_id, rt.bot_id, rt.purpose, rt.subtask_id, rt.step_key, t.status, t.error_code
FROM build_run_turns rt
JOIN bot_turns t ON t.workspace_id = rt.workspace_id AND t.id = rt.turn_id
WHERE rt.workspace_id = $1 AND rt.run_id = $2 AND rt.visit = $3
ORDER BY t.position;

-- name: ListBuildRunAuthors :many
-- Bots that worked on the given steps of the run. They never review their own work.
SELECT DISTINCT rt.bot_id FROM build_run_turns rt
WHERE rt.workspace_id = $1 AND rt.run_id = $2 AND rt.step_key = ANY (sqlc.arg(step_keys)::text[]);

-- name: CountActiveTurnsOfBots :many
SELECT b.id, COALESCE(br.paused, false)::boolean AS paused, COALESCE(e.status, '')::text AS environment_status,
       (SELECT count(*) FROM bot_turns t
         WHERE t.workspace_id = b.workspace_id AND t.bot_id = b.id
           AND t.status IN ('queued', 'running', 'waiting_secret'))::bigint AS active
FROM bots b
LEFT JOIN bot_runtime br ON br.workspace_id = b.workspace_id AND br.bot_id = b.id
LEFT JOIN environments e ON e.bot_id = b.id
WHERE b.workspace_id = $1 AND b.id = ANY (sqlc.arg(bot_ids)::uuid[]);

-- name: InsertBuildRunResult :one
INSERT INTO build_run_results (workspace_id, run_id, visit, subtask_id, turn_id, bot_id, kind, payload)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: ListBuildRunResults :many
SELECT * FROM build_run_results
WHERE workspace_id = $1 AND run_id = $2
ORDER BY visit, created_at;

-- name: UpsertBuildRunGate :exec
INSERT INTO build_run_gates (workspace_id, run_id, visit, step_key, gate_type, status, detail, sha, checked_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
ON CONFLICT (workspace_id, run_id, visit, gate_type)
DO UPDATE SET status = EXCLUDED.status, detail = EXCLUDED.detail, sha = EXCLUDED.sha, checked_at = now();

-- name: ListBuildRunGates :many
SELECT * FROM build_run_gates
WHERE workspace_id = $1 AND run_id = $2
ORDER BY visit, gate_type;

-- name: InsertBuildRunEvent :exec
INSERT INTO build_run_events (workspace_id, run_id, actor, text) VALUES ($1, $2, $3, $4);

-- name: ListBuildRunEvents :many
SELECT * FROM build_run_events
WHERE workspace_id = $1 AND run_id = $2
ORDER BY id DESC LIMIT 100;

-- name: InsertBuildRunQuestion :one
INSERT INTO build_run_questions (workspace_id, run_id, visit, bot_id, turn_id, question, options)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: SetBuildRunQuestionMessage :exec
UPDATE build_run_questions SET message_id = $3 WHERE workspace_id = $1 AND id = $2;

-- name: CountBuildRunVisitQuestions :one
SELECT count(*) FROM build_run_questions
WHERE workspace_id = $1 AND run_id = $2 AND visit = $3;

-- name: ListBuildRunQuestions :many
SELECT q.*, COALESCE(u.display_name, '')::text AS answered_by_name
FROM build_run_questions q
LEFT JOIN users u ON u.id = q.answered_by_user_id
WHERE q.workspace_id = $1 AND q.run_id = $2
ORDER BY q.created_at;

-- name: LockBuildRunQuestion :one
SELECT * FROM build_run_questions WHERE workspace_id = $1 AND run_id = $2 AND id = $3 FOR UPDATE;

-- name: AnswerBuildRunQuestion :exec
UPDATE build_run_questions SET answer = $3, answered_by_user_id = $4, answered_at = now()
WHERE workspace_id = $1 AND id = $2 AND answer IS NULL;

-- name: MarkBuildRunQuestionsDelivered :exec
UPDATE build_run_questions SET delivered = true
WHERE workspace_id = $1 AND run_id = $2 AND visit = $3 AND answer IS NOT NULL;

-- name: InsertBuildRunDecision :one
INSERT INTO build_run_decisions (workspace_id, run_id, visit, sha)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: SetBuildRunDecisionMessage :exec
UPDATE build_run_decisions SET message_id = $3 WHERE workspace_id = $1 AND id = $2;

-- name: ListBuildRunDecisions :many
SELECT d.*, COALESCE(u.display_name, '')::text AS decided_by_name
FROM build_run_decisions d
LEFT JOIN users u ON u.id = d.decided_by_user_id
WHERE d.workspace_id = $1 AND d.run_id = $2
ORDER BY d.created_at;

-- name: LockBuildRunDecision :one
SELECT * FROM build_run_decisions WHERE workspace_id = $1 AND run_id = $2 AND id = $3 FOR UPDATE;

-- name: DecideBuildRunDecision :exec
UPDATE build_run_decisions SET status = $3, comment = $4, decided_by_user_id = $5, decided_at = now()
WHERE workspace_id = $1 AND id = $2 AND status = 'pending';

-- name: ExpireBuildRunDecisions :exec
-- A new commit or a new visit makes an open approval request obsolete.
UPDATE build_run_decisions SET status = 'expired', decided_at = now()
WHERE workspace_id = $1 AND run_id = $2 AND status = 'pending'
  AND (visit <> sqlc.arg(visit)::int OR sha <> sqlc.arg(sha)::text);

-- name: GetBuildRunSession :one
SELECT * FROM build_run_sessions WHERE workspace_id = $1 AND run_id = $2 AND bot_id = $3;

-- name: UpsertBuildRunSession :exec
INSERT INTO build_run_sessions (workspace_id, run_id, bot_id, runner, external_session_id)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (workspace_id, run_id, bot_id)
DO UPDATE SET runner = EXCLUDED.runner, external_session_id = EXCLUDED.external_session_id;

-- name: BuildRunSpend :one
-- Unknown costs count as nothing here; monetary budgets block them elsewhere.
SELECT COALESCE(sum(COALESCE(u.cost_micros, u.internal_charge_micros, u.reserved_micros, 0)), 0)::bigint AS spent_micros
FROM usage_records u
JOIN build_run_turns rt ON rt.workspace_id = u.workspace_id AND rt.turn_id = u.turn_id
WHERE rt.workspace_id = $1 AND rt.run_id = $2;

-- name: ListBuildRunMembers :many
-- People in the chat of the run who may answer and approve.
SELECT m.member_id, COALESCE(u.display_name, '')::text AS display_name, wm.role
FROM conversation_members m
JOIN workspace_members wm ON wm.workspace_id = m.workspace_id AND wm.user_id = m.member_id
JOIN users u ON u.id = m.member_id
WHERE m.workspace_id = $1 AND m.conversation_id = $2 AND m.member_type = 'user'
ORDER BY u.display_name;

-- name: IsBuildRunChatMember :one
SELECT EXISTS (
    SELECT 1 FROM conversation_members m
    WHERE m.workspace_id = $1 AND m.conversation_id = $2 AND m.member_type = 'user' AND m.member_id = $3
) AS found;

-- name: InterruptQueuedBuildRunTurns :exec
UPDATE bot_turns t SET status = 'interrupted', error_code = 'engine.interrupted', updated_at = now()
FROM build_run_turns rt
WHERE rt.workspace_id = t.workspace_id AND rt.turn_id = t.id
  AND rt.workspace_id = $1 AND rt.run_id = $2 AND t.status = 'queued';

-- name: StopRunningBuildRunTurns :exec
-- The worker watches this flag and ends the CLI turn.
UPDATE bot_turns t SET stop_requested = true
FROM build_run_turns rt
WHERE rt.workspace_id = t.workspace_id AND rt.turn_id = t.id
  AND rt.workspace_id = $1 AND rt.run_id = $2 AND t.status = 'running' AND NOT t.stop_requested;

-- name: InsertBuildRunSubtask :one
INSERT INTO build_run_subtasks (workspace_id, run_id, visit, position, title, instructions, branch)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: ListBuildRunSubtasks :many
SELECT * FROM build_run_subtasks
WHERE workspace_id = $1 AND run_id = $2
ORDER BY visit, position;

-- name: SetBuildRunSubtaskBot :exec
UPDATE build_run_subtasks SET bot_id = $3 WHERE workspace_id = $1 AND id = $2;

-- name: MarkBuildRunSubtaskNudged :exec
UPDATE build_run_subtasks SET nudged = true WHERE workspace_id = $1 AND id = $2;

-- name: ClaimBuildLinesForPickup :many
-- Lines whose label was not checked since before. The claim marks them, so
-- parallel API instances check each line once.
UPDATE build_lines SET auto_checked_at = sqlc.arg(checked_at)::timestamptz
WHERE id IN (
    SELECT l.id FROM build_lines l
    WHERE l.auto_label IS NOT NULL AND l.git_token_secret_id IS NOT NULL
      AND (l.auto_checked_at IS NULL OR l.auto_checked_at < sqlc.arg(before)::timestamptz)
    ORDER BY l.auto_checked_at NULLS FIRST
    LIMIT 20
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: BuildRunIssueSeen :one
-- A line picks up an issue once. People can start it again by hand.
SELECT EXISTS (
    SELECT 1 FROM build_runs WHERE workspace_id = $1 AND line_id = $2 AND issue_number = $3
) AS found;
