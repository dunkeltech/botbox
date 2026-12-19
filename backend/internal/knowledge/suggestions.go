// SPDX-License-Identifier: AGPL-3.0-only

package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// MessageKind marks the chat card of a suggestion.
const MessageKind = "knowledge_suggestion"

// CardMetadata is all that a chat message stores about a suggestion. The history
// API adds the current state, so deleting an entry also removes its text here.
type CardMetadata struct {
	SuggestionID uuid.UUID `json:"suggestionId"`
}

// Suggestion is a proposal from a bot together with its source chat.
type Suggestion struct {
	db.KnowledgeSuggestion
	ConversationType string
	ConversationName string
	// Entry is the current entry that the suggestion wants to change, or the
	// entry it has created.
	Entry *db.KnowledgeEntry
	// CanDecide tells the UI whether to offer the decision.
	CanDecide bool
}

// Proposal is the input of a bot. A nil EntryID proposes a new entry.
type Proposal struct {
	EntryID uuid.UUID
	// Version is the version of the entry that the bot has read.
	Version int32
	Changes Changes
	Reason  string
}

// Suggest stores a proposal and posts its card in the chat of the running turn.
// It never pauses the bot, because nothing waits for the decision.
func (s Service) Suggest(ctx context.Context, scope memory.ToolScope, in Proposal) (db.KnowledgeSuggestion, error) {
	reason, err := normalizeReason(in.Reason)
	if err != nil {
		return db.KnowledgeSuggestion{}, err
	}
	var out db.KnowledgeSuggestion
	var conversation uuid.UUID
	err = s.change(ctx, scope.WorkspaceID, func(q *db.Queries) error {
		turn, err := loadRunningTurn(ctx, q, scope)
		if err != nil {
			return err
		}
		conversation = turn.ConversationID.Bytes

		var base Text
		var baseVersion pgtype.Int4
		if in.EntryID != uuid.Nil {
			current, err := q.GetKnowledgeEntry(ctx, db.GetKnowledgeEntryParams{WorkspaceID: pgID(scope.WorkspaceID), ID: pgID(in.EntryID)})
			if err != nil {
				return notFound(err)
			}
			if current.Version != in.Version {
				return ErrVersionConflict
			}
			base, baseVersion = entryText(current), pgtype.Int4{Int32: current.Version, Valid: true}
		}
		text, err := in.Changes.apply(base).normalize()
		if err != nil {
			return err
		}
		if in.EntryID != uuid.Nil && text.equal(base) {
			return fmt.Errorf("%w: the suggestion does not change the entry", memory.ErrValidation)
		}

		digest := digestOf(in.EntryID, text)
		out, err = q.GetPendingKnowledgeSuggestionByDigest(ctx, db.GetPendingKnowledgeSuggestionByDigestParams{
			WorkspaceID: pgID(scope.WorkspaceID), BotID: pgID(scope.BotID), ConversationID: turn.ConversationID, Digest: digest,
		})
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("load pending knowledge suggestion: %w", err)
		}

		counts, err := q.CountKnowledgeSuggestions(ctx, db.CountKnowledgeSuggestionsParams{WorkspaceID: pgID(scope.WorkspaceID), BotID: pgID(scope.BotID), TurnID: pgID(scope.TurnID)})
		if err != nil {
			return fmt.Errorf("count knowledge suggestions: %w", err)
		}
		if counts.TurnCount >= MaxSuggestionsPerTurn {
			return ErrTurnLimit
		}
		if counts.PendingCount >= MaxPendingPerBot {
			return ErrPendingLimit
		}
		if in.EntryID == uuid.Nil {
			summary, err := q.GetKnowledgeSummary(ctx, pgID(scope.WorkspaceID))
			if err != nil {
				return fmt.Errorf("load knowledge summary: %w", err)
			}
			if summary.TotalCount >= MaxEntries {
				return ErrLimitReached
			}
		}
		if err := memory.CheckWorkspaceZeroSecret(ctx, q, s.Ring, scope.WorkspaceID, append(text.fields(), reason)...); err != nil {
			return err
		}

		out, err = q.CreateKnowledgeSuggestion(ctx, db.CreateKnowledgeSuggestionParams{
			WorkspaceID: pgID(scope.WorkspaceID), EntryID: pgID(in.EntryID), BaseVersion: baseVersion,
			Title: text.Title, Content: text.Content, Tags: text.Tags, Reason: reason, Digest: digest,
			BotID: pgID(scope.BotID), ConversationID: turn.ConversationID, TurnID: pgID(scope.TurnID), CreatedAt: pgTime(s.now()),
		})
		if err != nil {
			return fmt.Errorf("insert knowledge suggestion: %w", err)
		}
		if err := s.postCard(ctx, q, scope, turn, uuid.UUID(out.ID.Bytes)); err != nil {
			return err
		}
		if err := auditSuggestion(ctx, q, uuid.Nil, "knowledge.suggested", out); err != nil {
			return err
		}

		policy, err := q.GetKnowledgeBotPolicy(ctx, pgID(scope.WorkspaceID))
		if err != nil {
			return fmt.Errorf("load knowledge policy: %w", err)
		}
		// Text from a direct message always needs its reader's consent, and a
		// change could remove something that a person wrote (ADR-0068).
		if policy == PolicyAddNew && in.EntryID == uuid.Nil && turn.ConversationType == conversationGroup {
			entry, err := s.insertEntry(ctx, q, scope.WorkspaceID, text, memory.ModeOnDemand, origin{bot: scope.BotID})
			if err != nil {
				return err
			}
			if out, err = s.decide(ctx, q, out, StatusApproved, uuid.Nil, text, &entry); err != nil {
				return err
			}
			if err := auditSuggestion(ctx, q, uuid.Nil, "knowledge.published_by_policy", out); err != nil {
				return err
			}
		}

		// The turn may have ended or been stopped while this transaction waited
		// for the lock. A late card would show up after the bot's last word.
		stopped, err := q.LockRunningBotTurnForFinalization(ctx, db.LockRunningBotTurnForFinalizationParams{WorkspaceID: pgID(scope.WorkspaceID), ID: pgID(scope.TurnID)})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && stopped) {
			return memory.ErrToolUnavailable
		}
		return err
	})
	if err != nil {
		return db.KnowledgeSuggestion{}, err
	}
	s.signal(ctx, scope.WorkspaceID, conversation)
	return out, nil
}

func (s Service) signal(ctx context.Context, workspaceID, conversationID uuid.UUID) {
	if s.Signal != nil {
		s.Signal(ctx, workspaceID, conversationID, nil)
	}
}

func digestOf(entryID uuid.UUID, text Text) string {
	raw, _ := json.Marshal([]any{entryID, text.Title, text.Content, text.Tags})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s Service) postCard(ctx context.Context, q *db.Queries, scope memory.ToolScope, turn db.GetKnowledgeTurnRow, suggestionID uuid.UUID) error {
	meta, err := json.Marshal(CardMetadata{SuggestionID: suggestionID})
	if err != nil {
		return err
	}
	if _, err := q.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID: pgID(uuid.New()), WorkspaceID: pgID(scope.WorkspaceID), ConversationID: turn.ConversationID, ThreadRootID: turn.ThreadRootID,
		SenderType: "bot", SenderBotID: pgID(scope.BotID), Kind: MessageKind, Content: "Knowledge suggestion", Metadata: meta,
	}); err != nil {
		return fmt.Errorf("create knowledge suggestion card: %w", err)
	}
	return nil
}

func (s Service) decide(ctx context.Context, q *db.Queries, row db.KnowledgeSuggestion, status string, userID uuid.UUID, text Text, entry *db.KnowledgeEntry) (db.KnowledgeSuggestion, error) {
	params := db.DecideKnowledgeSuggestionParams{
		WorkspaceID: row.WorkspaceID, ID: row.ID, Status: status, DecidedByUserID: pgID(userID), DecidedAt: pgTime(s.now()),
		Title: text.Title, Content: text.Content, Tags: text.Tags,
	}
	if entry != nil {
		params.AppliedEntryID, params.AppliedVersion = entry.ID, pgtype.Int4{Int32: entry.Version, Valid: true}
	}
	out, err := q.DecideKnowledgeSuggestion(ctx, params)
	if err != nil {
		return db.KnowledgeSuggestion{}, fmt.Errorf("save knowledge decision: %w", err)
	}
	return out, nil
}

func auditSuggestion(ctx context.Context, q *db.Queries, userID uuid.UUID, action string, row db.KnowledgeSuggestion) error {
	meta := map[string]any{"bot_id": uuid.UUID(row.BotID.Bytes).String()}
	for key, id := range map[string]pgtype.UUID{"entry_id": row.EntryID, "applied_entry_id": row.AppliedEntryID} {
		if id.Valid {
			meta[key] = uuid.UUID(id.Bytes).String()
		}
	}
	return audit(ctx, q, uuid.UUID(row.WorkspaceID.Bytes), userID, action, "knowledge_suggestion", row.ID, meta)
}

// Suggestions lists what the user may see: suggestions from their own direct
// messages and from groups. Owners and admins see those of all groups.
func (s Service) Suggestions(ctx context.Context, workspaceID, userID uuid.UUID, status string) ([]Suggestion, error) {
	q := db.New(s.Pool)
	who, err := loadActor(ctx, q, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListVisibleKnowledgeSuggestions(ctx, db.ListVisibleKnowledgeSuggestionsParams{
		WorkspaceID: pgID(workspaceID), Status: status, ViewerID: pgID(userID), ManagesWorkspace: who.manage,
	})
	if err != nil {
		return nil, fmt.Errorf("list knowledge suggestions: %w", err)
	}
	out := make([]Suggestion, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromVisible(db.GetVisibleKnowledgeSuggestionRow(r)))
	}
	return out, attachEntries(ctx, q, who, workspaceID, out)
}

// ForChat loads the suggestions behind the cards of one chat. The caller must
// have checked that the user can read the chat.
func (s Service) ForChat(ctx context.Context, workspaceID, conversationID, userID uuid.UUID, ids []pgtype.UUID) (map[uuid.UUID]Suggestion, error) {
	out := make(map[uuid.UUID]Suggestion, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	q := db.New(s.Pool)
	who, err := loadActor(ctx, q, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListKnowledgeSuggestionsByIDs(ctx, db.ListKnowledgeSuggestionsByIDsParams{WorkspaceID: pgID(workspaceID), ConversationID: pgID(conversationID), Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("load knowledge suggestion cards: %w", err)
	}
	list := make([]Suggestion, 0, len(rows))
	for _, r := range rows {
		list = append(list, fromVisible(db.GetVisibleKnowledgeSuggestionRow(r)))
	}
	if err := attachEntries(ctx, q, who, workspaceID, list); err != nil {
		return nil, err
	}
	for _, item := range list {
		out[item.ID.Bytes] = item
	}
	return out, nil
}

func fromVisible(r db.GetVisibleKnowledgeSuggestionRow) Suggestion {
	return Suggestion{
		KnowledgeSuggestion: db.KnowledgeSuggestion{
			ID: r.ID, WorkspaceID: r.WorkspaceID, EntryID: r.EntryID, BaseVersion: r.BaseVersion, Title: r.Title, Content: r.Content, Tags: r.Tags,
			Reason: r.Reason, Digest: r.Digest, BotID: r.BotID, ConversationID: r.ConversationID, TurnID: r.TurnID, Status: r.Status,
			DecidedByUserID: r.DecidedByUserID, DecidedAt: r.DecidedAt, AppliedEntryID: r.AppliedEntryID, AppliedVersion: r.AppliedVersion, CreatedAt: r.CreatedAt,
		},
		ConversationType: r.ConversationType,
		ConversationName: strings.TrimSpace(r.ConversationName.String),
	}
}

func attachEntries(ctx context.Context, q *db.Queries, who actor, workspaceID uuid.UUID, list []Suggestion) error {
	ids := make([]pgtype.UUID, 0, len(list))
	for _, item := range list {
		if id := item.target(); id.Valid {
			ids = append(ids, id)
		}
	}
	entries := make(map[pgtype.UUID]db.KnowledgeEntry, len(ids))
	if len(ids) > 0 {
		rows, err := q.ListKnowledgeEntriesByIDs(ctx, db.ListKnowledgeEntriesByIDsParams{WorkspaceID: pgID(workspaceID), Ids: ids})
		if err != nil {
			return fmt.Errorf("load suggested knowledge entries: %w", err)
		}
		for _, e := range rows {
			entries[e.ID] = e
		}
	}
	for i := range list {
		list[i].CanDecide = who.write
		if e, ok := entries[list[i].target()]; ok {
			list[i].Entry = &e
			list[i].CanDecide = who.write && (who.manage || e.Mode != memory.ModeAlways)
		}
	}
	return nil
}

func (s Suggestion) target() pgtype.UUID {
	if s.AppliedEntryID.Valid {
		return s.AppliedEntryID
	}
	return s.EntryID
}

// decideAs loads a suggestion that the user may decide and runs fn on it.
func (s Service) decideAs(ctx context.Context, workspaceID, userID, suggestionID uuid.UUID, fn func(q *db.Queries, who actor, row Suggestion) (db.KnowledgeSuggestion, error)) (Suggestion, error) {
	var out Suggestion
	err := s.change(ctx, workspaceID, func(q *db.Queries) error {
		who, err := loadActor(ctx, q, workspaceID, userID)
		if err != nil {
			return err
		}
		visible := db.GetVisibleKnowledgeSuggestionParams{WorkspaceID: pgID(workspaceID), ID: pgID(suggestionID), ViewerID: pgID(userID), ManagesWorkspace: who.manage}
		row, err := q.GetVisibleKnowledgeSuggestion(ctx, visible)
		if err != nil {
			return notFound(err)
		}
		// A viewer of the group sees the card, so this is 403 and not 404.
		if !who.write {
			return ErrForbidden
		}
		if _, err := fn(q, who, fromVisible(row)); err != nil {
			return err
		}
		if row, err = q.GetVisibleKnowledgeSuggestion(ctx, visible); err != nil {
			return notFound(err)
		}
		list := []Suggestion{fromVisible(row)}
		if err := attachEntries(ctx, q, who, workspaceID, list); err != nil {
			return err
		}
		out = list[0]
		return nil
	})
	if err != nil {
		return Suggestion{}, err
	}
	s.signal(ctx, workspaceID, out.ConversationID.Bytes)
	return out, nil
}

// Approve publishes a suggestion. entryVersion is the version of the entry that
// the reviewer saw next to it. edits replace parts of the proposed text.
func (s Service) Approve(ctx context.Context, workspaceID, userID, suggestionID uuid.UUID, entryVersion int32, edits Changes) (Suggestion, error) {
	return s.decideAs(ctx, workspaceID, userID, suggestionID, func(q *db.Queries, who actor, row Suggestion) (db.KnowledgeSuggestion, error) {
		if row.Status != StatusPending {
			return db.KnowledgeSuggestion{}, ErrAlreadyDecided
		}
		text, err := edits.apply(Text{Title: row.Title, Content: row.Content, Tags: row.Tags}).normalize()
		if err != nil {
			return db.KnowledgeSuggestion{}, err
		}
		from := origin{bot: row.BotID.Bytes, approver: userID}
		var entry db.KnowledgeEntry
		if row.EntryID.Valid {
			current, err := loadForWrite(ctx, q, who, workspaceID, row.EntryID.Bytes, entryVersion)
			if err != nil {
				return db.KnowledgeSuggestion{}, err
			}
			entry, err = s.updateEntry(ctx, q, current, text, current.Mode, actionEdited, from)
			if err != nil {
				return db.KnowledgeSuggestion{}, err
			}
		} else if entry, err = s.insertEntry(ctx, q, workspaceID, text, memory.ModeOnDemand, from); err != nil {
			return db.KnowledgeSuggestion{}, err
		}
		out, err := s.decide(ctx, q, row.KnowledgeSuggestion, StatusApproved, userID, text, &entry)
		if err != nil {
			return db.KnowledgeSuggestion{}, err
		}
		return out, auditSuggestion(ctx, q, userID, "knowledge.suggestion_approved", out)
	})
}

// Decline turns a suggestion down. Other bots never saw it.
func (s Service) Decline(ctx context.Context, workspaceID, userID, suggestionID uuid.UUID) (Suggestion, error) {
	return s.decideAs(ctx, workspaceID, userID, suggestionID, func(q *db.Queries, _ actor, row Suggestion) (db.KnowledgeSuggestion, error) {
		if row.Status != StatusPending {
			return db.KnowledgeSuggestion{}, ErrAlreadyDecided
		}
		out, err := s.decide(ctx, q, row.KnowledgeSuggestion, StatusDeclined, userID, Text{Title: row.Title, Content: row.Content, Tags: row.Tags}, nil)
		if err != nil {
			return db.KnowledgeSuggestion{}, err
		}
		return out, auditSuggestion(ctx, q, userID, "knowledge.suggestion_declined", out)
	})
}

// Undo puts a decided suggestion back to pending and takes its text out of the
// knowledge base. It fails when somebody changed the entry after the approval.
func (s Service) Undo(ctx context.Context, workspaceID, userID, suggestionID uuid.UUID) (Suggestion, error) {
	return s.decideAs(ctx, workspaceID, userID, suggestionID, func(q *db.Queries, who actor, row Suggestion) (db.KnowledgeSuggestion, error) {
		if row.Status == StatusPending {
			return db.KnowledgeSuggestion{}, ErrAlreadyDecided
		}
		text := Text{Title: row.Title, Content: row.Content, Tags: row.Tags}
		digest := digestOf(row.EntryID.Bytes, text)
		_, err := q.GetPendingKnowledgeSuggestionByDigest(ctx, db.GetPendingKnowledgeSuggestionByDigestParams{
			WorkspaceID: row.WorkspaceID, BotID: row.BotID, ConversationID: row.ConversationID, Digest: digest,
		})
		if err == nil {
			// The bot has suggested the same text again in the meantime.
			return db.KnowledgeSuggestion{}, ErrAlreadyDecided
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return db.KnowledgeSuggestion{}, fmt.Errorf("load pending knowledge suggestion: %w", err)
		}

		base := row.BaseVersion
		var created *db.KnowledgeEntry
		if row.Status == StatusApproved {
			current, err := loadForWrite(ctx, q, who, workspaceID, row.AppliedEntryID.Bytes, row.AppliedVersion.Int32)
			if err != nil {
				return db.KnowledgeSuggestion{}, err
			}
			if row.EntryID.Valid {
				old, err := q.GetKnowledgeRevision(ctx, db.GetKnowledgeRevisionParams{WorkspaceID: current.WorkspaceID, EntryID: current.ID, Version: current.Version - 1})
				if err != nil {
					return db.KnowledgeSuggestion{}, notFound(err)
				}
				reverted, err := s.updateEntry(ctx, q, current, Text{Title: old.Title, Content: old.Content, Tags: old.Tags}, old.Mode, actionRestored, origin{user: userID})
				if err != nil {
					return db.KnowledgeSuggestion{}, err
				}
				base = pgtype.Int4{Int32: reverted.Version, Valid: true}
			} else {
				created = &current
			}
		}
		out, err := q.ReopenKnowledgeSuggestion(ctx, db.ReopenKnowledgeSuggestionParams{WorkspaceID: row.WorkspaceID, ID: row.ID, BaseVersion: base, Digest: digest})
		if err != nil {
			return db.KnowledgeSuggestion{}, fmt.Errorf("reopen knowledge suggestion: %w", err)
		}
		// The row no longer points to the entry, so the suggestion survives.
		if created != nil {
			if _, err := q.DeleteKnowledgeEntry(ctx, db.DeleteKnowledgeEntryParams{WorkspaceID: created.WorkspaceID, ID: created.ID}); err != nil {
				return db.KnowledgeSuggestion{}, fmt.Errorf("remove undone knowledge entry: %w", err)
			}
		}
		return out, auditSuggestion(ctx, q, userID, "knowledge.suggestion_reopened", out)
	})
}
