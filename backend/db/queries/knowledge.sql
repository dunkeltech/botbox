-- SPDX-License-Identifier: AGPL-3.0-only

-- name: LockWorkspaceKnowledge :exec
SELECT pg_advisory_xact_lock(hashtext('knowledge'), hashtext($1::uuid::text));

-- name: GetKnowledgeBotPolicy :one
SELECT knowledge_bot_policy FROM workspaces WHERE id = $1;

-- name: SetKnowledgeBotPolicy :exec
UPDATE workspaces SET knowledge_bot_policy = $2 WHERE id = $1;

-- name: GetKnowledgeSummary :one
SELECT count(*)::bigint AS total_count,
       count(*) FILTER (WHERE author_user_id IS NOT NULL)::bigint AS people_count,
       count(*) FILTER (WHERE author_bot_id IS NOT NULL)::bigint AS bot_count,
       count(*) FILTER (WHERE mode = 'always')::bigint AS always_count,
       coalesce(sum(token_estimate) FILTER (WHERE mode = 'always'), 0)::bigint AS always_tokens
FROM knowledge_entries
WHERE workspace_id = $1;

-- name: ListKnowledgeEntries :many
SELECT e.*, count(*) OVER ()::bigint AS filtered_count
FROM knowledge_entries e
WHERE e.workspace_id = $1
  AND (sqlc.arg(author_filter)::text = ''
       OR (sqlc.arg(author_filter)::text = 'people' AND e.author_user_id IS NOT NULL)
       OR (sqlc.arg(author_filter)::text = 'bots' AND e.author_bot_id IS NOT NULL))
  AND (sqlc.arg(tag_filter)::text = '' OR sqlc.arg(tag_filter)::text = ANY (e.tags))
  AND (
      sqlc.arg(search_query)::text = ''
      OR to_tsvector('simple', e.title || ' ' || e.content) @@ websearch_to_tsquery('simple', sqlc.arg(search_query)::text)
      OR e.title ILIKE '%' || sqlc.arg(like_query)::text || '%' ESCAPE '\'
      OR e.content ILIKE '%' || sqlc.arg(like_query)::text || '%' ESCAPE '\'
      OR EXISTS (
          SELECT 1 FROM unnest(e.tags) AS t(tag)
          WHERE t.tag ILIKE '%' || sqlc.arg(like_query)::text || '%' ESCAPE '\'
      )
  )
ORDER BY (e.mode = 'always') DESC, e.updated_at DESC, e.id
LIMIT sqlc.arg(page_limit)::int
OFFSET sqlc.arg(page_offset)::int;

-- name: SearchKnowledgeEntries :many
SELECT e.*,
       ts_rank(to_tsvector('simple', e.title || ' ' || e.content), websearch_to_tsquery('simple', sqlc.arg(search_query)::text))::real AS rank
FROM knowledge_entries e
WHERE e.workspace_id = $1
  AND (sqlc.arg(tag_filter)::text = '' OR sqlc.arg(tag_filter)::text = ANY (e.tags))
  AND (
      sqlc.arg(search_query)::text = ''
      OR to_tsvector('simple', e.title || ' ' || e.content) @@ websearch_to_tsquery('simple', sqlc.arg(search_query)::text)
      OR e.title ILIKE '%' || sqlc.arg(like_query)::text || '%' ESCAPE '\'
      OR e.content ILIKE '%' || sqlc.arg(like_query)::text || '%' ESCAPE '\'
      OR EXISTS (
          SELECT 1 FROM unnest(e.tags) AS t(tag)
          WHERE t.tag ILIKE '%' || sqlc.arg(like_query)::text || '%' ESCAPE '\'
      )
  )
ORDER BY rank DESC, e.updated_at DESC, e.id
LIMIT sqlc.arg(result_limit)::int;

-- name: ListAlwaysKnowledgeEntries :many
SELECT * FROM knowledge_entries
WHERE workspace_id = $1 AND mode = 'always'
ORDER BY created_at, id;

-- name: ListKnowledgeTags :many
SELECT DISTINCT t.tag::text AS tag
FROM knowledge_entries e, unnest(e.tags) AS t(tag)
WHERE e.workspace_id = $1
ORDER BY tag
LIMIT 100;

-- name: GetKnowledgeEntry :one
SELECT * FROM knowledge_entries WHERE workspace_id = $1 AND id = $2;

-- name: CreateKnowledgeEntry :one
INSERT INTO knowledge_entries (workspace_id, title, content, mode, tags, token_estimate, author_user_id, author_bot_id, approved_by_user_id, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, sqlc.arg(now), sqlc.arg(now))
RETURNING *;

-- name: UpdateKnowledgeEntry :one
UPDATE knowledge_entries
SET title = $3, content = $4, mode = $5, tags = $6, token_estimate = $7,
    version = version + 1, updated_at = sqlc.arg(now)
WHERE workspace_id = $1 AND id = $2
RETURNING *;

-- name: DeleteKnowledgeEntry :execrows
DELETE FROM knowledge_entries WHERE workspace_id = $1 AND id = $2;

-- name: CreateKnowledgeRevision :exec
INSERT INTO knowledge_revisions (workspace_id, entry_id, version, action, title, content, mode, tags, author_user_id, author_bot_id, approved_by_user_id, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- name: PruneKnowledgeRevisions :exec
DELETE FROM knowledge_revisions
WHERE workspace_id = $1 AND entry_id = $2 AND version <= sqlc.arg(newest_version)::int - sqlc.arg(keep)::int;

-- name: ListKnowledgeRevisions :many
SELECT * FROM knowledge_revisions
WHERE workspace_id = $1 AND entry_id = $2
ORDER BY version DESC;

-- name: GetKnowledgeRevision :one
SELECT * FROM knowledge_revisions
WHERE workspace_id = $1 AND entry_id = $2 AND version = $3;

-- name: RecordKnowledgeRead :exec
INSERT INTO knowledge_reads (workspace_id, turn_id, entry_id, bot_id, read_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING;

-- name: ListKnowledgeReaders :many
SELECT b.id, b.name, b.avatar_seed, max(r.read_at)::timestamptz AS last_read_at
FROM knowledge_reads r
JOIN bots b ON b.workspace_id = r.workspace_id AND b.id = r.bot_id
WHERE r.workspace_id = $1 AND r.entry_id = $2 AND r.read_at >= sqlc.arg(since)
GROUP BY b.id, b.name, b.avatar_seed
ORDER BY last_read_at DESC, b.id;

-- name: ListKnowledgeReadsByTurns :many
SELECT r.turn_id, e.id AS entry_id, e.title
FROM knowledge_reads r
JOIN knowledge_entries e ON e.workspace_id = r.workspace_id AND e.id = r.entry_id
WHERE r.workspace_id = $1 AND r.turn_id = ANY (sqlc.arg(turn_ids)::uuid[])
ORDER BY r.read_at, e.id;

-- name: ListKnowledgePeople :many
SELECT u.id, u.display_name
FROM workspace_members m
JOIN users u ON u.id = m.user_id
WHERE m.workspace_id = $1 AND m.user_id = ANY (sqlc.arg(user_ids)::uuid[]);

-- name: ListKnowledgeBots :many
SELECT id, name, avatar_seed
FROM bots
WHERE workspace_id = $1 AND id = ANY (sqlc.arg(bot_ids)::uuid[]);

-- name: GetKnowledgeTurn :one
SELECT t.bot_id, t.conversation_id, t.status, t.stop_requested, c.type AS conversation_type, m.thread_root_id
FROM bot_turns t
JOIN conversations c ON c.workspace_id = t.workspace_id AND c.id = t.conversation_id
JOIN messages m ON m.workspace_id = t.workspace_id AND m.id = t.message_id
WHERE t.workspace_id = $1 AND t.id = $2;

-- name: CountKnowledgeSuggestions :one
SELECT count(*) FILTER (WHERE turn_id = sqlc.arg(turn_id))::bigint AS turn_count,
       count(*) FILTER (WHERE status = 'pending')::bigint AS pending_count
FROM knowledge_suggestions
WHERE workspace_id = $1 AND bot_id = $2;

-- name: GetPendingKnowledgeSuggestionByDigest :one
SELECT * FROM knowledge_suggestions
WHERE workspace_id = $1 AND bot_id = $2 AND conversation_id = $3 AND digest = $4 AND status = 'pending';

-- name: CreateKnowledgeSuggestion :one
INSERT INTO knowledge_suggestions (workspace_id, entry_id, base_version, title, content, tags, reason, digest, bot_id, conversation_id, turn_id, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING *;

-- name: DecideKnowledgeSuggestion :one
UPDATE knowledge_suggestions
SET status = $3, decided_by_user_id = $4, decided_at = $5, applied_entry_id = $6, applied_version = $7,
    title = $8, content = $9, tags = $10
WHERE workspace_id = $1 AND id = $2
RETURNING *;

-- name: ReopenKnowledgeSuggestion :one
UPDATE knowledge_suggestions
SET status = 'pending', decided_by_user_id = NULL, decided_at = NULL, applied_entry_id = NULL, applied_version = NULL,
    base_version = $3, digest = $4
WHERE workspace_id = $1 AND id = $2
RETURNING *;

-- name: GetVisibleKnowledgeSuggestion :one
-- Visibility follows the source chat: a direct message belongs to one person,
-- and workspace managers get no exception there (ADR-0068).
SELECT s.*, c.type AS conversation_type, c.name AS conversation_name
FROM knowledge_suggestions s
JOIN conversations c ON c.workspace_id = s.workspace_id AND c.id = s.conversation_id
WHERE s.workspace_id = $1 AND s.id = $2
  AND ((c.type = 'dm' AND c.user_id = sqlc.arg(viewer_id))
    OR (c.type = 'group' AND (sqlc.arg(manages_workspace)::boolean OR EXISTS (
        SELECT 1 FROM conversation_members m
        WHERE m.workspace_id = c.workspace_id AND m.conversation_id = c.id
          AND m.member_type = 'user' AND m.member_id = sqlc.arg(viewer_id)))));

-- name: ListVisibleKnowledgeSuggestions :many
SELECT s.*, c.type AS conversation_type, c.name AS conversation_name
FROM knowledge_suggestions s
JOIN conversations c ON c.workspace_id = s.workspace_id AND c.id = s.conversation_id
WHERE s.workspace_id = $1 AND s.status = $2
  AND ((c.type = 'dm' AND c.user_id = sqlc.arg(viewer_id))
    OR (c.type = 'group' AND (sqlc.arg(manages_workspace)::boolean OR EXISTS (
        SELECT 1 FROM conversation_members m
        WHERE m.workspace_id = c.workspace_id AND m.conversation_id = c.id
          AND m.member_type = 'user' AND m.member_id = sqlc.arg(viewer_id)))))
ORDER BY s.created_at DESC, s.id
LIMIT 200;

-- name: ListKnowledgeSuggestionsByIDs :many
-- For the chat history only: the caller has already checked access to the chat.
SELECT s.*, c.type AS conversation_type, c.name AS conversation_name
FROM knowledge_suggestions s
JOIN conversations c ON c.workspace_id = s.workspace_id AND c.id = s.conversation_id
WHERE s.workspace_id = $1 AND s.conversation_id = $2 AND s.id = ANY (sqlc.arg(ids)::uuid[]);

-- name: ListKnowledgeEntriesByIDs :many
SELECT * FROM knowledge_entries
WHERE workspace_id = $1 AND id = ANY (sqlc.arg(ids)::uuid[]);
