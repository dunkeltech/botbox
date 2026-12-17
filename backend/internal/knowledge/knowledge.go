// SPDX-License-Identifier: AGPL-3.0-only

// Package knowledge implements the workspace knowledge base: entries that people
// and all bots share, their history, and the review of suggestions from bots
// (ADR-0068). The private knowledge base of one bot lives in package memory.
package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/notify"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// PolicySuggest sends every contribution of a bot to a person first.
	PolicySuggest = "suggest"
	// PolicyAddNew publishes new entries from group chats without a review.
	PolicyAddNew = "add_new"

	// MaxEntries caps the entries of one workspace.
	MaxEntries = 500
	// AlwaysTokenLimit caps all always-in-context entries together. It is lower
	// than the private limit because every turn of every bot pays for it.
	AlwaysTokenLimit = 2000
	// MaxPromptBytes caps the serialized always-in-context entries in a prompt.
	MaxPromptBytes = 8000
	// MaxRevisions is the number of versions kept for each entry.
	MaxRevisions = 50
	// MaxSuggestionsPerTurn stops one turn from flooding the reviewers.
	MaxSuggestionsPerTurn = 3
	// MaxPendingPerBot stops a bot from suggesting more while nobody reviews.
	MaxPendingPerBot = 20
	// MaxReasonChars limits the reason of a suggestion.
	MaxReasonChars = 500

	// StatusPending marks a suggestion that waits for a person.
	StatusPending = "pending"
	// StatusApproved marks a suggestion that is now part of the knowledge base.
	StatusApproved = "approved"
	// StatusDeclined marks a suggestion that a person turned down.
	StatusDeclined = "declined"

	actionCreated  = "created"
	actionEdited   = "edited"
	actionRestored = "restored"

	conversationGroup = "group"
	readerWindow      = 7 * 24 * time.Hour
)

var (
	// ErrNotFound covers missing rows and rows that the caller must not see.
	ErrNotFound = errors.New("knowledge entry or suggestion not found")
	// ErrForbidden means the role of the caller does not allow the change.
	ErrForbidden = errors.New("insufficient permissions for this knowledge entry")
	// ErrVersionConflict means the entry changed after the caller read it.
	ErrVersionConflict = errors.New("the entry has changed; read it again")
	// ErrAlreadyDecided means the suggestion is not in the expected state.
	ErrAlreadyDecided = errors.New("the suggestion was already decided")
	// ErrLimitReached rejects entries beyond MaxEntries.
	ErrLimitReached = errors.New("workspace knowledge entry limit reached")
	// ErrAlwaysBudgetExceeded rejects changes beyond AlwaysTokenLimit.
	ErrAlwaysBudgetExceeded = errors.New("workspace always-in-context token budget exceeded")
	// ErrTurnLimit rejects more than MaxSuggestionsPerTurn suggestions.
	ErrTurnLimit = errors.New("suggestion limit for this turn reached")
	// ErrPendingLimit rejects suggestions beyond MaxPendingPerBot.
	ErrPendingLimit = errors.New("too many of your suggestions still wait for a review")
)

// Text holds the fields that a person or bot writes.
type Text struct {
	Title   string
	Content string
	Tags    []string
}

// Changes carries optional new values. A nil field keeps the current value.
type Changes struct {
	Title   *string
	Content *string
	Tags    *[]string
}

func (c Changes) apply(t Text) Text {
	if c.Title != nil {
		t.Title = *c.Title
	}
	if c.Content != nil {
		t.Content = *c.Content
	}
	if c.Tags != nil {
		t.Tags = *c.Tags
	}
	return t
}

func (t Text) normalize() (Text, error) {
	title, err := memory.ValidateTitle(t.Title)
	if err != nil {
		return Text{}, err
	}
	content, err := memory.ValidateContent(t.Content)
	if err != nil {
		return Text{}, err
	}
	tags, err := memory.NormalizeTags(t.Tags)
	if err != nil {
		return Text{}, err
	}
	if tags == nil {
		tags = []string{}
	}
	return Text{Title: title, Content: content, Tags: tags}, nil
}

func (t Text) fields() []string { return append([]string{t.Title, t.Content}, t.Tags...) }

func (t Text) equal(other Text) bool {
	return t.Title == other.Title && t.Content == other.Content && strings.Join(t.Tags, "\n") == strings.Join(other.Tags, "\n")
}

func entryText(e db.KnowledgeEntry) Text {
	return Text{Title: e.Title, Content: e.Content, Tags: e.Tags}
}

func normalizeReason(raw string) (string, error) {
	reason := strings.TrimSpace(raw)
	if reason == "" || utf8.RuneCountInString(reason) > MaxReasonChars || strings.ContainsRune(reason, 0) {
		return "", fmt.Errorf("%w: reason must have 1 to %d characters", memory.ErrValidation, MaxReasonChars)
	}
	return reason, nil
}

// Service owns the knowledge base of a workspace. It checks roles itself, inside
// the transaction, so a role that changed during the request takes effect.
type Service struct {
	Pool   *pgxpool.Pool
	Ring   *secrets.KeyRing
	Signal notify.Signal
	Now    func() time.Time
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func pgID(id uuid.UUID) pgtype.UUID {
	if id == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: id, Valid: true}
}

func pgTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t.UTC(), Valid: true} }

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

type actor struct {
	id     uuid.UUID
	write  bool
	manage bool
}

func loadActor(ctx context.Context, q *db.Queries, workspaceID, userID uuid.UUID) (actor, error) {
	member, err := q.GetWorkspaceMember(ctx, db.GetWorkspaceMemberParams{WorkspaceID: pgID(workspaceID), UserID: pgID(userID)})
	if err != nil {
		return actor{}, notFound(err)
	}
	role := workspaces.Role(member.Role)
	return actor{
		id:     userID,
		write:  workspaces.Can(role, workspaces.ActionWriteKnowledge, false),
		manage: workspaces.Can(role, workspaces.ActionManageKnowledge, false),
	}, nil
}

// change runs fn as one transaction. All writes of a workspace run one after the
// other, so the entry limit and the token budget also hold for parallel requests.
func (s Service) change(ctx context.Context, workspaceID uuid.UUID, fn func(q *db.Queries) error) error {
	if s.Pool == nil || workspaceID == uuid.Nil {
		return ErrNotFound
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin knowledge change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	if err := q.LockWorkspaceKnowledge(ctx, pgID(workspaceID)); err != nil {
		return fmt.Errorf("lock workspace knowledge: %w", err)
	}
	if err := fn(q); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit knowledge change: %w", err)
	}
	return nil
}

func (s Service) changeAs(ctx context.Context, workspaceID, userID uuid.UUID, fn func(q *db.Queries, who actor) error) error {
	return s.change(ctx, workspaceID, func(q *db.Queries) error {
		who, err := loadActor(ctx, q, workspaceID, userID)
		if err != nil {
			return err
		}
		if !who.write {
			return ErrForbidden
		}
		return fn(q, who)
	})
}

// origin names who wrote a text. Exactly one of user and bot is set. approver is
// the person who accepted a text from a bot.
type origin struct {
	user     uuid.UUID
	bot      uuid.UUID
	approver uuid.UUID
}

func (s Service) insertEntry(ctx context.Context, q *db.Queries, workspaceID uuid.UUID, text Text, mode string, from origin) (db.KnowledgeEntry, error) {
	summary, err := q.GetKnowledgeSummary(ctx, pgID(workspaceID))
	if err != nil {
		return db.KnowledgeEntry{}, fmt.Errorf("load knowledge summary: %w", err)
	}
	if summary.TotalCount >= MaxEntries {
		return db.KnowledgeEntry{}, ErrLimitReached
	}
	tokens := memory.EstimateTokens(text.Title, text.Content, text.Tags)
	if mode == memory.ModeAlways && summary.AlwaysTokens+int64(tokens) > AlwaysTokenLimit {
		return db.KnowledgeEntry{}, ErrAlwaysBudgetExceeded
	}
	if err := memory.CheckWorkspaceZeroSecret(ctx, q, s.Ring, workspaceID, text.fields()...); err != nil {
		return db.KnowledgeEntry{}, err
	}
	entry, err := q.CreateKnowledgeEntry(ctx, db.CreateKnowledgeEntryParams{
		WorkspaceID: pgID(workspaceID), Title: text.Title, Content: text.Content, Mode: mode, Tags: text.Tags, TokenEstimate: tokens,
		AuthorUserID: pgID(from.user), AuthorBotID: pgID(from.bot), ApprovedByUserID: pgID(from.approver), Now: pgTime(s.now()),
	})
	if err != nil {
		return db.KnowledgeEntry{}, fmt.Errorf("insert knowledge entry: %w", err)
	}
	return entry, s.recordRevision(ctx, q, entry, actionCreated, from)
}

func (s Service) updateEntry(ctx context.Context, q *db.Queries, current db.KnowledgeEntry, text Text, mode, action string, from origin) (db.KnowledgeEntry, error) {
	workspaceID := uuid.UUID(current.WorkspaceID.Bytes)
	tokens := memory.EstimateTokens(text.Title, text.Content, text.Tags)
	if mode == memory.ModeAlways {
		summary, err := q.GetKnowledgeSummary(ctx, current.WorkspaceID)
		if err != nil {
			return db.KnowledgeEntry{}, fmt.Errorf("load knowledge summary: %w", err)
		}
		before := int64(0)
		if current.Mode == memory.ModeAlways {
			before = int64(current.TokenEstimate)
		}
		// A shorter text is fine even when the budget is already exceeded.
		if int64(tokens) > before && summary.AlwaysTokens-before+int64(tokens) > AlwaysTokenLimit {
			return db.KnowledgeEntry{}, ErrAlwaysBudgetExceeded
		}
	}
	if err := memory.CheckWorkspaceZeroSecret(ctx, q, s.Ring, workspaceID, text.fields()...); err != nil {
		return db.KnowledgeEntry{}, err
	}
	entry, err := q.UpdateKnowledgeEntry(ctx, db.UpdateKnowledgeEntryParams{
		WorkspaceID: current.WorkspaceID, ID: current.ID, Title: text.Title, Content: text.Content, Mode: mode, Tags: text.Tags,
		TokenEstimate: tokens, Now: pgTime(s.now()),
	})
	if err != nil {
		return db.KnowledgeEntry{}, notFound(err)
	}
	return entry, s.recordRevision(ctx, q, entry, action, from)
}

func (s Service) recordRevision(ctx context.Context, q *db.Queries, e db.KnowledgeEntry, action string, from origin) error {
	if err := q.CreateKnowledgeRevision(ctx, db.CreateKnowledgeRevisionParams{
		WorkspaceID: e.WorkspaceID, EntryID: e.ID, Version: e.Version, Action: action,
		Title: e.Title, Content: e.Content, Mode: e.Mode, Tags: e.Tags,
		AuthorUserID: pgID(from.user), AuthorBotID: pgID(from.bot), ApprovedByUserID: pgID(from.approver), CreatedAt: e.UpdatedAt,
	}); err != nil {
		return fmt.Errorf("insert knowledge revision: %w", err)
	}
	if err := q.PruneKnowledgeRevisions(ctx, db.PruneKnowledgeRevisionsParams{
		WorkspaceID: e.WorkspaceID, EntryID: e.ID, NewestVersion: e.Version, Keep: MaxRevisions,
	}); err != nil {
		return fmt.Errorf("prune knowledge revisions: %w", err)
	}
	return nil
}

// audit never receives titles or texts: deleting an entry must remove its content.
func audit(ctx context.Context, q *db.Queries, workspaceID, userID uuid.UUID, action, targetType string, target pgtype.UUID, meta map[string]any) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if _, err := q.CreateAuditLog(ctx, db.CreateAuditLogParams{
		WorkspaceID: pgID(workspaceID), ActorUserID: pgID(userID), Action: action,
		TargetType: pgtype.Text{String: targetType, Valid: true}, TargetID: target, Metadata: raw,
	}); err != nil {
		return fmt.Errorf("write knowledge audit entry: %w", err)
	}
	return nil
}

func auditEntry(ctx context.Context, q *db.Queries, userID uuid.UUID, action string, e db.KnowledgeEntry) error {
	return audit(ctx, q, uuid.UUID(e.WorkspaceID.Bytes), userID, action, "knowledge_entry", e.ID,
		map[string]any{"version": e.Version, "mode": e.Mode, "tokens": e.TokenEstimate})
}
