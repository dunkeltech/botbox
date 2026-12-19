// SPDX-License-Identifier: AGPL-3.0-only

package knowledge

import (
	"context"
	"fmt"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// Filter selects entries for the knowledge page.
type Filter struct {
	Query string
	Tag   string
	// Author is empty, "people" or "bots".
	Author string
	Limit  int32
	Offset int32
}

// Listing is one page of entries with the counters of the whole workspace.
type Listing struct {
	Summary       db.GetKnowledgeSummaryRow
	Policy        string
	Entries       []db.KnowledgeEntry
	FilteredCount int64
	Tags          []string
}

// Revision is one version of an entry and the fields that it changed.
type Revision struct {
	db.KnowledgeRevision
	Changed []string
}

// Detail is an entry with its history and the bots that read it lately.
type Detail struct {
	Entry     db.KnowledgeEntry
	Revisions []Revision
	Readers   []db.ListKnowledgeReadersRow
}

// List returns entries, always-in-context first, then the latest changes. The
// caller must have checked that the user belongs to the workspace.
func (s Service) List(ctx context.Context, workspaceID uuid.UUID, f Filter) (Listing, error) {
	q, ws := db.New(s.Pool), pgID(workspaceID)
	policy, err := q.GetKnowledgeBotPolicy(ctx, ws)
	if err != nil {
		return Listing{}, notFound(err)
	}
	summary, err := q.GetKnowledgeSummary(ctx, ws)
	if err != nil {
		return Listing{}, fmt.Errorf("load knowledge summary: %w", err)
	}
	search := strings.TrimSpace(f.Query)
	rows, err := q.ListKnowledgeEntries(ctx, db.ListKnowledgeEntriesParams{
		WorkspaceID: ws, AuthorFilter: f.Author, TagFilter: f.Tag, SearchQuery: search, LikeQuery: memory.EscapeLike(search),
		PageLimit: f.Limit, PageOffset: f.Offset,
	})
	if err != nil {
		return Listing{}, fmt.Errorf("list knowledge entries: %w", err)
	}
	tags, err := q.ListKnowledgeTags(ctx, ws)
	if err != nil {
		return Listing{}, fmt.Errorf("list knowledge tags: %w", err)
	}
	out := Listing{Summary: summary, Policy: policy, Tags: tags, Entries: make([]db.KnowledgeEntry, 0, len(rows))}
	for _, r := range rows {
		out.FilteredCount = r.FilteredCount
		out.Entries = append(out.Entries, db.KnowledgeEntry{
			ID: r.ID, WorkspaceID: r.WorkspaceID, Title: r.Title, Content: r.Content, Mode: r.Mode, Tags: r.Tags, Version: r.Version,
			TokenEstimate: r.TokenEstimate, AuthorUserID: r.AuthorUserID, AuthorBotID: r.AuthorBotID, ApprovedByUserID: r.ApprovedByUserID,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

// Get returns one entry with its history and recent readers.
func (s Service) Get(ctx context.Context, workspaceID, entryID uuid.UUID) (Detail, error) {
	q, ws, id := db.New(s.Pool), pgID(workspaceID), pgID(entryID)
	entry, err := q.GetKnowledgeEntry(ctx, db.GetKnowledgeEntryParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return Detail{}, notFound(err)
	}
	rows, err := q.ListKnowledgeRevisions(ctx, db.ListKnowledgeRevisionsParams{WorkspaceID: ws, EntryID: id})
	if err != nil {
		return Detail{}, fmt.Errorf("list knowledge revisions: %w", err)
	}
	readers, err := q.ListKnowledgeReaders(ctx, db.ListKnowledgeReadersParams{WorkspaceID: ws, EntryID: id, Since: pgTime(s.now().Add(-readerWindow))})
	if err != nil {
		return Detail{}, fmt.Errorf("list knowledge readers: %w", err)
	}
	out := Detail{Entry: entry, Readers: readers, Revisions: make([]Revision, 0, len(rows))}
	for i, r := range rows {
		rev := Revision{KnowledgeRevision: r, Changed: []string{}}
		// Rows run from new to old. The oldest kept version has nothing to
		// compare with when earlier ones were pruned.
		if i+1 < len(rows) {
			rev.Changed = changedFields(rows[i+1], r)
		}
		out.Revisions = append(out.Revisions, rev)
	}
	return out, nil
}

func changedFields(before, after db.KnowledgeRevision) []string {
	changed := []string{}
	for _, f := range []struct {
		name string
		diff bool
	}{
		{"title", before.Title != after.Title},
		{"content", before.Content != after.Content},
		{"tags", strings.Join(before.Tags, "\n") != strings.Join(after.Tags, "\n")},
		{"mode", before.Mode != after.Mode},
	} {
		if f.diff {
			changed = append(changed, f.name)
		}
	}
	return changed
}

// Create adds an entry that a person wrote.
func (s Service) Create(ctx context.Context, workspaceID, userID uuid.UUID, in Text, mode string) (db.KnowledgeEntry, error) {
	text, err := in.normalize()
	if err != nil {
		return db.KnowledgeEntry{}, err
	}
	if mode, err = memory.ValidateMode(mode); err != nil {
		return db.KnowledgeEntry{}, err
	}
	var entry db.KnowledgeEntry
	err = s.changeAs(ctx, workspaceID, userID, func(q *db.Queries, who actor) error {
		if mode == memory.ModeAlways && !who.manage {
			return ErrForbidden
		}
		if entry, err = s.insertEntry(ctx, q, workspaceID, text, mode, origin{user: userID}); err != nil {
			return err
		}
		return auditEntry(ctx, q, userID, "knowledge.created", entry)
	})
	return entry, err
}

// loadForWrite returns the entry if the caller saw its current version and may
// change it.
func loadForWrite(ctx context.Context, q *db.Queries, who actor, workspaceID, entryID uuid.UUID, version int32) (db.KnowledgeEntry, error) {
	entry, err := q.GetKnowledgeEntry(ctx, db.GetKnowledgeEntryParams{WorkspaceID: pgID(workspaceID), ID: pgID(entryID)})
	if err != nil {
		return db.KnowledgeEntry{}, notFound(err)
	}
	if entry.Mode == memory.ModeAlways && !who.manage {
		return db.KnowledgeEntry{}, ErrForbidden
	}
	if entry.Version != version {
		return db.KnowledgeEntry{}, ErrVersionConflict
	}
	return entry, nil
}

// Update changes an entry. version is the version that the caller edited.
func (s Service) Update(ctx context.Context, workspaceID, userID, entryID uuid.UUID, version int32, in Changes, mode *string) (db.KnowledgeEntry, error) {
	if in == (Changes{}) && mode == nil {
		return db.KnowledgeEntry{}, fmt.Errorf("%w: at least one field must change", memory.ErrValidation)
	}
	var entry db.KnowledgeEntry
	err := s.changeAs(ctx, workspaceID, userID, func(q *db.Queries, who actor) error {
		current, err := loadForWrite(ctx, q, who, workspaceID, entryID, version)
		if err != nil {
			return err
		}
		text, err := in.apply(entryText(current)).normalize()
		if err != nil {
			return err
		}
		next := current.Mode
		if mode != nil {
			if next, err = memory.ValidateMode(*mode); err != nil {
				return err
			}
		}
		if next == memory.ModeAlways && !who.manage {
			return ErrForbidden
		}
		if next == current.Mode && text.equal(entryText(current)) {
			entry = current
			return nil
		}
		if entry, err = s.updateEntry(ctx, q, current, text, next, actionEdited, origin{user: userID}); err != nil {
			return err
		}
		return auditEntry(ctx, q, userID, "knowledge.updated", entry)
	})
	return entry, err
}

// Revision returns an older version of an entry.
func (s Service) Revision(ctx context.Context, workspaceID, entryID uuid.UUID, version int32) (db.KnowledgeRevision, error) {
	row, err := db.New(s.Pool).GetKnowledgeRevision(ctx, db.GetKnowledgeRevisionParams{WorkspaceID: pgID(workspaceID), EntryID: pgID(entryID), Version: version})
	return row, notFound(err)
}

// Restore makes an older version current again by writing it as a new version.
func (s Service) Restore(ctx context.Context, workspaceID, userID, entryID uuid.UUID, version, target int32) (db.KnowledgeEntry, error) {
	var entry db.KnowledgeEntry
	err := s.changeAs(ctx, workspaceID, userID, func(q *db.Queries, who actor) error {
		current, err := loadForWrite(ctx, q, who, workspaceID, entryID, version)
		if err != nil {
			return err
		}
		old, err := q.GetKnowledgeRevision(ctx, db.GetKnowledgeRevisionParams{WorkspaceID: current.WorkspaceID, EntryID: current.ID, Version: target})
		if err != nil {
			return notFound(err)
		}
		if old.Mode == memory.ModeAlways && !who.manage {
			return ErrForbidden
		}
		text := Text{Title: old.Title, Content: old.Content, Tags: old.Tags}
		if entry, err = s.updateEntry(ctx, q, current, text, old.Mode, actionRestored, origin{user: userID}); err != nil {
			return err
		}
		return auditEntry(ctx, q, userID, "knowledge.restored", entry)
	})
	return entry, err
}

// Delete removes an entry with its history and suggestions. Members may delete
// only what they wrote or approved.
func (s Service) Delete(ctx context.Context, workspaceID, userID, entryID uuid.UUID) error {
	return s.changeAs(ctx, workspaceID, userID, func(q *db.Queries, who actor) error {
		entry, err := q.GetKnowledgeEntry(ctx, db.GetKnowledgeEntryParams{WorkspaceID: pgID(workspaceID), ID: pgID(entryID)})
		if err != nil {
			return notFound(err)
		}
		if !canDelete(who, entry) {
			return ErrForbidden
		}
		if _, err := q.DeleteKnowledgeEntry(ctx, db.DeleteKnowledgeEntryParams{WorkspaceID: entry.WorkspaceID, ID: entry.ID}); err != nil {
			return fmt.Errorf("delete knowledge entry: %w", err)
		}
		return auditEntry(ctx, q, userID, "knowledge.deleted", entry)
	})
}

func canDelete(who actor, entry db.KnowledgeEntry) bool {
	own := entry.AuthorUserID == pgID(who.id) || entry.ApprovedByUserID == pgID(who.id)
	return who.manage || (who.write && own && entry.Mode != memory.ModeAlways)
}

// Rights tells the UI which controls to offer. Every change checks them again.
type Rights struct {
	Edit   bool
	Delete bool
}

// RightsFor reports what the user may do with the entry.
func (s Service) RightsFor(ctx context.Context, workspaceID, userID uuid.UUID, entry db.KnowledgeEntry) (Rights, error) {
	who, err := loadActor(ctx, db.New(s.Pool), workspaceID, userID)
	if err != nil {
		return Rights{}, err
	}
	return Rights{
		Edit:   who.write && (who.manage || entry.Mode != memory.ModeAlways),
		Delete: canDelete(who, entry),
	}, nil
}

// SetPolicy decides whether bots may publish new entries without a review.
func (s Service) SetPolicy(ctx context.Context, workspaceID, userID uuid.UUID, policy string) error {
	if policy != PolicySuggest && policy != PolicyAddNew {
		return fmt.Errorf("%w: unknown bot policy", memory.ErrValidation)
	}
	return s.changeAs(ctx, workspaceID, userID, func(q *db.Queries, who actor) error {
		if !who.manage {
			return ErrForbidden
		}
		if err := q.SetKnowledgeBotPolicy(ctx, db.SetKnowledgeBotPolicyParams{ID: pgID(workspaceID), KnowledgeBotPolicy: policy}); err != nil {
			return fmt.Errorf("save knowledge policy: %w", err)
		}
		return audit(ctx, q, workspaceID, userID, "knowledge.policy_changed", "workspace", pgID(workspaceID), map[string]any{"policy": policy})
	})
}

// Person is an author or approver. Name is empty for a deleted bot and for
// someone who left the workspace.
type Person struct {
	ID         uuid.UUID
	Bot        bool
	Name       string
	AvatarSeed string
}

// People resolves author IDs to names within one workspace.
func (s Service) People(ctx context.Context, workspaceID uuid.UUID, users, bots []pgtype.UUID) (map[uuid.UUID]Person, error) {
	q, out := db.New(s.Pool), make(map[uuid.UUID]Person)
	if len(users) > 0 {
		rows, err := q.ListKnowledgePeople(ctx, db.ListKnowledgePeopleParams{WorkspaceID: pgID(workspaceID), UserIds: users})
		if err != nil {
			return nil, fmt.Errorf("load knowledge authors: %w", err)
		}
		for _, r := range rows {
			out[r.ID.Bytes] = Person{ID: r.ID.Bytes, Name: r.DisplayName}
		}
	}
	if len(bots) > 0 {
		rows, err := q.ListKnowledgeBots(ctx, db.ListKnowledgeBotsParams{WorkspaceID: pgID(workspaceID), BotIds: bots})
		if err != nil {
			return nil, fmt.Errorf("load knowledge bot authors: %w", err)
		}
		for _, r := range rows {
			out[r.ID.Bytes] = Person{ID: r.ID.Bytes, Bot: true, Name: r.Name, AvatarSeed: r.AvatarSeed}
		}
	}
	return out, nil
}
