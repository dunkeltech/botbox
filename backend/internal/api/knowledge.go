// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/knowledge"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/notify"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *server) knowledgeService() knowledge.Service {
	return knowledge.Service{Pool: s.pool, Ring: s.keyRing, Now: s.now, Signal: s.signalConversation}
}

// signalConversation tells open chats to reload, so a suggestion card shows a
// decision that was made elsewhere. A missed signal is harmless: clients poll.
func (s *server) signalConversation(ctx context.Context, workspaceID, conversationID uuid.UUID, ids []uuid.UUID) {
	publisher, ok := s.turnQueue.(interface {
		PublishConversation(context.Context, uuid.UUID, uuid.UUID, []byte) error
	})
	if !ok {
		return
	}
	data, err := notify.MarshalSignal(conversationID, ids)
	if err == nil {
		err = publisher.PublishConversation(ctx, workspaceID, conversationID, data)
	}
	if err != nil {
		s.logger.Error("publish conversation signal", "err", err)
	}
}

func (s *server) writeKnowledgeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, knowledge.ErrNotFound):
		writeError(w, s.logger, http.StatusNotFound, "knowledge.not_found", "knowledge entry or suggestion not found")
	case errors.Is(err, knowledge.ErrForbidden):
		writeError(w, s.logger, http.StatusForbidden, "auth.forbidden", knowledge.ErrForbidden.Error())
	case errors.Is(err, memory.ErrSecretDetected):
		writeError(w, s.logger, http.StatusBadRequest, "knowledge.secret_rejected", "knowledge entries cannot contain credentials or secret values")
	case errors.Is(err, memory.ErrValidation):
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, knowledge.ErrVersionConflict):
		writeError(w, s.logger, http.StatusConflict, "knowledge.version_conflict", knowledge.ErrVersionConflict.Error())
	case errors.Is(err, knowledge.ErrAlreadyDecided):
		writeError(w, s.logger, http.StatusConflict, "knowledge.already_decided", knowledge.ErrAlreadyDecided.Error())
	case errors.Is(err, knowledge.ErrAlwaysBudgetExceeded):
		writeError(w, s.logger, http.StatusConflict, "knowledge.always_budget_exceeded", knowledge.ErrAlwaysBudgetExceeded.Error())
	case errors.Is(err, knowledge.ErrLimitReached):
		writeError(w, s.logger, http.StatusConflict, "knowledge.limit_reached", knowledge.ErrLimitReached.Error())
	default:
		s.logger.Error("knowledge operation failed", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "knowledge operation failed")
	}
}

// knowledgeRequest identifies the workspace and user of one request.
type knowledgeRequest struct {
	workspaceID uuid.UUID
	userID      uuid.UUID
}

func (s *server) knowledgeAccess(w http.ResponseWriter, r *http.Request, action workspaces.Action) (knowledgeRequest, bool) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, action)
	if !ok {
		return knowledgeRequest{}, false
	}
	return knowledgeRequest{workspaceID: fromPGUUID(ws.ID), userID: claims.Subject}, true
}

func (s *server) knowledgePathID(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid knowledge identifier")
		return uuid.Nil, false
	}
	return id, true
}

func (s *server) knowledgeInt(w http.ResponseWriter, raw, name string, fallback, minimum, maximum int64) (int32, bool) {
	if raw = strings.TrimSpace(raw); raw == "" {
		return int32(fallback), true // #nosec G115 -- callers pass small constants
	}
	value, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || value < minimum || value > maximum {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", name+" is out of range")
		return 0, false
	}
	return int32(value), true
}

// knowledgeAuthors resolves the authors of one response with at most two queries.
type knowledgeAuthors struct {
	users, bots []pgtype.UUID
	known       map[uuid.UUID]knowledge.Person
}

func (a *knowledgeAuthors) add(user, bot, approver pgtype.UUID) {
	for _, id := range []pgtype.UUID{user, approver} {
		if id.Valid {
			a.users = append(a.users, id)
		}
	}
	if bot.Valid {
		a.bots = append(a.bots, bot)
	}
}

func (a *knowledgeAuthors) load(ctx context.Context, svc knowledge.Service, workspaceID uuid.UUID) (err error) {
	a.known, err = svc.People(ctx, workspaceID, a.users, a.bots)
	return err
}

func (a *knowledgeAuthors) get(user, bot pgtype.UUID) apigen.KnowledgeAuthor {
	out := apigen.KnowledgeAuthor{Type: apigen.KnowledgeAuthorType("user"), Id: fromPGUUID(user)}
	if bot.Valid {
		out = apigen.KnowledgeAuthor{Type: apigen.KnowledgeAuthorType("bot"), Id: fromPGUUID(bot)}
	}
	if person, ok := a.known[out.Id]; ok {
		out.Name = &person.Name
		if person.Bot {
			out.AvatarSeed = &person.AvatarSeed
		}
	}
	return out
}

func (a *knowledgeAuthors) optional(user pgtype.UUID) *apigen.KnowledgeAuthor {
	if !user.Valid {
		return nil
	}
	out := a.get(user, pgtype.UUID{})
	return &out
}

func (a *knowledgeAuthors) entry(e db.KnowledgeEntry) apigen.KnowledgeEntry {
	return apigen.KnowledgeEntry{
		Id: fromPGUUID(e.ID), Title: e.Title, Mode: apigen.BotMemoryMode(e.Mode), Tags: e.Tags, Version: e.Version, TokenEstimate: int(e.TokenEstimate),
		Author: a.get(e.AuthorUserID, e.AuthorBotID), ApprovedBy: a.optional(e.ApprovedByUserID),
		CreatedAt: e.CreatedAt.Time.UTC(), UpdatedAt: e.UpdatedAt.Time.UTC(),
	}
}

func (a *knowledgeAuthors) suggestion(item knowledge.Suggestion) apigen.KnowledgeSuggestion {
	out := apigen.KnowledgeSuggestion{
		Id: fromPGUUID(item.ID), Status: apigen.KnowledgeSuggestionStatus(item.Status), IsNew: !item.EntryID.Valid,
		Title: item.Title, Content: item.Content, Tags: item.Tags, Reason: item.Reason, Bot: a.get(pgtype.UUID{}, item.BotID),
		ConversationId: fromPGUUID(item.ConversationID), ConversationType: apigen.KnowledgeSuggestionConversationType(item.ConversationType),
		DecidedBy: a.optional(item.DecidedByUserID), CanDecide: item.CanDecide, CreatedAt: item.CreatedAt.Time.UTC(),
		PublishedByPolicy: item.Status == knowledge.StatusApproved && !item.DecidedByUserID.Valid,
	}
	if item.ConversationName != "" {
		out.ConversationName = &item.ConversationName
	}
	if item.DecidedAt.Valid {
		at := item.DecidedAt.Time.UTC()
		out.DecidedAt = &at
	}
	if e := item.Entry; e != nil {
		out.Entry = &apigen.KnowledgeSuggestionEntry{Id: fromPGUUID(e.ID), Title: e.Title, Content: e.Content, Tags: e.Tags, Mode: apigen.BotMemoryMode(e.Mode), Version: e.Version}
	}
	return out
}

func (s *server) presentKnowledgeSuggestions(ctx context.Context, svc knowledge.Service, workspaceID uuid.UUID, items []knowledge.Suggestion) ([]apigen.KnowledgeSuggestion, error) {
	var authors knowledgeAuthors
	for _, item := range items {
		authors.add(item.DecidedByUserID, item.BotID, pgtype.UUID{})
	}
	if err := authors.load(ctx, svc, workspaceID); err != nil {
		return nil, err
	}
	out := make([]apigen.KnowledgeSuggestion, 0, len(items))
	for _, item := range items {
		out = append(out, authors.suggestion(item))
	}
	return out, nil
}

func (s *server) handleListKnowledge(w http.ResponseWriter, r *http.Request) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	params := r.URL.Query()
	filter := knowledge.Filter{Query: strings.TrimSpace(params.Get("q")), Author: params.Get("author")}
	if len(filter.Query) > 200 {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "search query must be at most 200 bytes")
		return
	}
	if filter.Author != "" && filter.Author != "people" && filter.Author != "bots" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid author filter")
		return
	}
	if raw := strings.TrimSpace(params.Get("tag")); raw != "" {
		tags, err := memory.NormalizeTags([]string{raw})
		if err != nil || len(tags) != 1 {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid tag filter")
			return
		}
		filter.Tag = tags[0]
	}
	if filter.Limit, ok = s.knowledgeInt(w, params.Get("limit"), "limit", 50, 1, 100); !ok {
		return
	}
	if filter.Offset, ok = s.knowledgeInt(w, params.Get("offset"), "offset", 0, 0, knowledge.MaxEntries); !ok {
		return
	}

	svc := s.knowledgeService()
	list, err := svc.List(r.Context(), req.workspaceID, filter)
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	pending, err := svc.Suggestions(r.Context(), req.workspaceID, req.userID, knowledge.StatusPending)
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	var authors knowledgeAuthors
	for _, e := range list.Entries {
		authors.add(e.AuthorUserID, e.AuthorBotID, e.ApprovedByUserID)
	}
	if err := authors.load(r.Context(), svc, req.workspaceID); err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	out := apigen.KnowledgeList{
		Summary: apigen.KnowledgeSummary{
			TotalCount: list.Summary.TotalCount, PeopleCount: list.Summary.PeopleCount, BotCount: list.Summary.BotCount,
			AlwaysTokens: list.Summary.AlwaysTokens, AlwaysTokenLimit: knowledge.AlwaysTokenLimit, MaxEntries: knowledge.MaxEntries,
			BotPolicy: apigen.KnowledgeBotPolicy(list.Policy),
		},
		Entries: make([]apigen.KnowledgeEntry, 0, len(list.Entries)), FilteredCount: list.FilteredCount, Tags: list.Tags,
	}
	if out.Tags == nil {
		out.Tags = []string{}
	}
	for _, item := range pending {
		if item.CanDecide {
			out.Summary.OpenSuggestions++
		}
	}
	for _, e := range list.Entries {
		out.Entries = append(out.Entries, authors.entry(e))
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

func (s *server) writeKnowledgeEntry(w http.ResponseWriter, r *http.Request, req knowledgeRequest, entryID uuid.UUID, status int) {
	svc := s.knowledgeService()
	detail, err := svc.Get(r.Context(), req.workspaceID, entryID)
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	rights, err := svc.RightsFor(r.Context(), req.workspaceID, req.userID, detail.Entry)
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	var authors knowledgeAuthors
	authors.add(detail.Entry.AuthorUserID, detail.Entry.AuthorBotID, detail.Entry.ApprovedByUserID)
	for _, rev := range detail.Revisions {
		authors.add(rev.AuthorUserID, rev.AuthorBotID, rev.ApprovedByUserID)
	}
	if err := authors.load(r.Context(), svc, req.workspaceID); err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	out := apigen.KnowledgeEntryDetail{
		Entry: authors.entry(detail.Entry), Content: detail.Entry.Content, CanEdit: rights.Edit, CanDelete: rights.Delete,
		History: make([]apigen.KnowledgeRevision, 0, len(detail.Revisions)), Readers: make([]apigen.KnowledgeAuthor, 0, len(detail.Readers)),
	}
	for _, rev := range detail.Revisions {
		changed := make([]apigen.KnowledgeRevisionChangedFields, 0, len(rev.Changed))
		for _, field := range rev.Changed {
			changed = append(changed, apigen.KnowledgeRevisionChangedFields(field))
		}
		out.History = append(out.History, apigen.KnowledgeRevision{
			Version: rev.Version, Action: apigen.KnowledgeRevisionAction(rev.Action), ChangedFields: changed,
			Author: authors.get(rev.AuthorUserID, rev.AuthorBotID), ApprovedBy: authors.optional(rev.ApprovedByUserID), CreatedAt: rev.CreatedAt.Time.UTC(),
		})
	}
	for _, reader := range detail.Readers {
		out.Readers = append(out.Readers, apigen.KnowledgeAuthor{Type: apigen.KnowledgeAuthorType("bot"), Id: fromPGUUID(reader.ID), Name: &reader.Name, AvatarSeed: &reader.AvatarSeed})
	}
	writeJSON(w, s.logger, status, out)
}

func (s *server) handleGetKnowledgeEntry(w http.ResponseWriter, r *http.Request) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	if entryID, ok := s.knowledgePathID(w, r, "entryID"); ok {
		s.writeKnowledgeEntry(w, r, req, entryID, http.StatusOK)
	}
}

func (s *server) handleCreateKnowledgeEntry(w http.ResponseWriter, r *http.Request) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionWriteKnowledge)
	if !ok {
		return
	}
	var body apigen.CreateKnowledgeEntryRequest
	if !decodeJSON(w, r, s.logger, &body) {
		return
	}
	text := knowledge.Text{Title: body.Title, Content: body.Content}
	if body.Tags != nil {
		text.Tags = *body.Tags
	}
	entry, err := s.knowledgeService().Create(r.Context(), req.workspaceID, req.userID, text, string(body.Mode))
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	s.writeKnowledgeEntry(w, r, req, fromPGUUID(entry.ID), http.StatusCreated)
}

func (s *server) handleUpdateKnowledgeEntry(w http.ResponseWriter, r *http.Request) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionWriteKnowledge)
	if !ok {
		return
	}
	entryID, ok := s.knowledgePathID(w, r, "entryID")
	if !ok {
		return
	}
	var body apigen.UpdateKnowledgeEntryRequest
	if !decodeJSON(w, r, s.logger, &body) {
		return
	}
	changes := knowledge.Changes{Title: body.Title, Content: body.Content, Tags: body.Tags}
	if _, err := s.knowledgeService().Update(r.Context(), req.workspaceID, req.userID, entryID, body.Version, changes, (*string)(body.Mode)); err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	s.writeKnowledgeEntry(w, r, req, entryID, http.StatusOK)
}

func (s *server) handleDeleteKnowledgeEntry(w http.ResponseWriter, r *http.Request) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionWriteKnowledge)
	if !ok {
		return
	}
	entryID, ok := s.knowledgePathID(w, r, "entryID")
	if !ok {
		return
	}
	if err := s.knowledgeService().Delete(r.Context(), req.workspaceID, req.userID, entryID); err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleGetKnowledgeRevision(w http.ResponseWriter, r *http.Request) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	entryID, ok := s.knowledgePathID(w, r, "entryID")
	if !ok {
		return
	}
	version, ok := s.knowledgeInt(w, chi.URLParam(r, "version"), "version", 0, 1, 1<<31-1)
	if !ok {
		return
	}
	row, err := s.knowledgeService().Revision(r.Context(), req.workspaceID, entryID, version)
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, apigen.KnowledgeRevisionDetail{
		Version: row.Version, Title: row.Title, Content: row.Content, Tags: row.Tags, Mode: apigen.BotMemoryMode(row.Mode), CreatedAt: row.CreatedAt.Time.UTC(),
	})
}

func (s *server) handleRestoreKnowledgeEntry(w http.ResponseWriter, r *http.Request) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionWriteKnowledge)
	if !ok {
		return
	}
	entryID, ok := s.knowledgePathID(w, r, "entryID")
	if !ok {
		return
	}
	var body apigen.RestoreKnowledgeEntryRequest
	if !decodeJSON(w, r, s.logger, &body) {
		return
	}
	if _, err := s.knowledgeService().Restore(r.Context(), req.workspaceID, req.userID, entryID, body.Version, body.RestoreVersion); err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	s.writeKnowledgeEntry(w, r, req, entryID, http.StatusOK)
}

func (s *server) handleUpdateKnowledgePolicy(w http.ResponseWriter, r *http.Request) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionManageKnowledge)
	if !ok {
		return
	}
	var body apigen.UpdateKnowledgePolicyRequest
	if !decodeJSON(w, r, s.logger, &body) {
		return
	}
	if err := s.knowledgeService().SetPolicy(r.Context(), req.workspaceID, req.userID, string(body.BotPolicy)); err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleListKnowledgeSuggestions(w http.ResponseWriter, r *http.Request) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	status := r.URL.Query().Get("status")
	switch status {
	case "":
		status = knowledge.StatusPending
	case knowledge.StatusPending, knowledge.StatusApproved, knowledge.StatusDeclined:
	default:
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid suggestion status")
		return
	}
	svc := s.knowledgeService()
	items, err := svc.Suggestions(r.Context(), req.workspaceID, req.userID, status)
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	out, err := s.presentKnowledgeSuggestions(r.Context(), svc, req.workspaceID, items)
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, apigen.KnowledgeSuggestionList{Suggestions: out})
}

func (s *server) decideKnowledgeSuggestion(w http.ResponseWriter, r *http.Request, body any, decide func(ctx context.Context, svc knowledge.Service, req knowledgeRequest, id uuid.UUID) (knowledge.Suggestion, error)) {
	req, ok := s.knowledgeAccess(w, r, workspaces.ActionWriteKnowledge)
	if !ok {
		return
	}
	id, ok := s.knowledgePathID(w, r, "suggestionID")
	if !ok {
		return
	}
	if body != nil && !decodeOptionalJSON(w, r, s.logger, body) {
		return
	}
	svc := s.knowledgeService()
	item, err := decide(r.Context(), svc, req, id)
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	out, err := s.presentKnowledgeSuggestions(r.Context(), svc, req.workspaceID, []knowledge.Suggestion{item})
	if err != nil {
		s.writeKnowledgeError(w, err)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, out[0])
}

func (s *server) handleApproveKnowledgeSuggestion(w http.ResponseWriter, r *http.Request) {
	var body apigen.ApproveKnowledgeSuggestionRequest
	s.decideKnowledgeSuggestion(w, r, &body, func(ctx context.Context, svc knowledge.Service, req knowledgeRequest, id uuid.UUID) (knowledge.Suggestion, error) {
		version := int32(0)
		if body.EntryVersion != nil {
			version = *body.EntryVersion
		}
		return svc.Approve(ctx, req.workspaceID, req.userID, id, version, knowledge.Changes{Title: body.Title, Content: body.Content, Tags: body.Tags})
	})
}

func (s *server) handleDeclineKnowledgeSuggestion(w http.ResponseWriter, r *http.Request) {
	s.decideKnowledgeSuggestion(w, r, nil, func(ctx context.Context, svc knowledge.Service, req knowledgeRequest, id uuid.UUID) (knowledge.Suggestion, error) {
		return svc.Decline(ctx, req.workspaceID, req.userID, id)
	})
}

func (s *server) handleUndoKnowledgeSuggestion(w http.ResponseWriter, r *http.Request) {
	s.decideKnowledgeSuggestion(w, r, nil, func(ctx context.Context, svc knowledge.Service, req knowledgeRequest, id uuid.UUID) (knowledge.Suggestion, error) {
		return svc.Undo(ctx, req.workspaceID, req.userID, id)
	})
}

// chatKnowledge holds the knowledge data of one history page.
type chatKnowledge struct {
	suggestions map[uuid.UUID]apigen.KnowledgeSuggestion
	reads       map[uuid.UUID][]apigen.KnowledgeRead
}

// knowledgeLink is the part of the message metadata that points to knowledge.
// Titles and texts are always loaded, because entries can change or disappear.
type knowledgeLink struct {
	SuggestionID uuid.UUID `json:"suggestionId"`
	TurnID       uuid.UUID `json:"turnId"`
}

func knowledgeLinkOf(m db.Message) knowledgeLink {
	var link knowledgeLink
	if m.Kind == knowledge.MessageKind || (m.Kind == "text" && m.SenderType == "bot") {
		if json.Unmarshal(m.Metadata, &link) != nil {
			return knowledgeLink{}
		}
	}
	return link
}

func (s *server) chatKnowledge(ctx context.Context, workspaceID, conversationID pgtype.UUID, rows []db.Message) (chatKnowledge, error) {
	out := chatKnowledge{suggestions: map[uuid.UUID]apigen.KnowledgeSuggestion{}, reads: map[uuid.UUID][]apigen.KnowledgeRead{}}
	var suggestions, turns []pgtype.UUID
	for _, m := range rows {
		link := knowledgeLinkOf(m)
		if link.SuggestionID != uuid.Nil {
			suggestions = append(suggestions, toPGUUID(link.SuggestionID))
		}
		if link.TurnID != uuid.Nil {
			turns = append(turns, toPGUUID(link.TurnID))
		}
	}
	if len(turns) > 0 {
		reads, err := s.queries.ListKnowledgeReadsByTurns(ctx, db.ListKnowledgeReadsByTurnsParams{WorkspaceID: workspaceID, TurnIds: turns})
		if err != nil {
			return out, err
		}
		for _, read := range reads {
			turn := fromPGUUID(read.TurnID)
			out.reads[turn] = append(out.reads[turn], apigen.KnowledgeRead{EntryId: fromPGUUID(read.EntryID), Title: read.Title})
		}
	}
	claims, ok := claimsFromContext(ctx)
	if len(suggestions) == 0 || !ok {
		return out, nil
	}
	svc := s.knowledgeService()
	found, err := svc.ForChat(ctx, fromPGUUID(workspaceID), fromPGUUID(conversationID), claims.Subject, suggestions)
	if err != nil {
		return out, err
	}
	items := make([]knowledge.Suggestion, 0, len(found))
	for _, item := range found {
		items = append(items, item)
	}
	presented, err := s.presentKnowledgeSuggestions(ctx, svc, fromPGUUID(workspaceID), items)
	if err != nil {
		return out, err
	}
	for _, item := range presented {
		out.suggestions[item.Id] = item
	}
	return out, nil
}

func (k chatKnowledge) apply(m db.Message, out *apigen.ChatMessage) {
	link := knowledgeLinkOf(m)
	if item, ok := k.suggestions[link.SuggestionID]; ok {
		out.KnowledgeSuggestion = &item
	}
	if reads := k.reads[link.TurnID]; len(reads) > 0 {
		out.KnowledgeReads = &reads
	}
}
