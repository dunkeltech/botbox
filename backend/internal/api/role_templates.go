// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/roletemplates"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *server) roleTemplates() roletemplates.Service {
	return roletemplates.Service{Pool: s.pool, Ring: s.keyRing}
}

func (s *server) writeRoleTemplateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, roletemplates.ErrValidation):
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, memory.ErrSecretDetected):
		writeError(w, s.logger, http.StatusBadRequest, "role_template.secret_rejected", "roles cannot contain credentials or secret values")
	case errors.Is(err, roletemplates.ErrNotFound):
		writeError(w, s.logger, http.StatusNotFound, "role_template.not_found", roletemplates.ErrNotFound.Error())
	case errors.Is(err, roletemplates.ErrBotNotFound):
		writeError(w, s.logger, http.StatusNotFound, "bot.not_found", roletemplates.ErrBotNotFound.Error())
	case errors.Is(err, roletemplates.ErrForbidden):
		writeError(w, s.logger, http.StatusForbidden, "auth.forbidden", roletemplates.ErrForbidden.Error())
	case errors.Is(err, roletemplates.ErrNameTaken):
		writeError(w, s.logger, http.StatusConflict, "role_template.name_taken", roletemplates.ErrNameTaken.Error())
	case errors.Is(err, roletemplates.ErrVersionConflict):
		writeError(w, s.logger, http.StatusConflict, "role_template.version_conflict", roletemplates.ErrVersionConflict.Error())
	case errors.Is(err, roletemplates.ErrLimitReached):
		writeError(w, s.logger, http.StatusConflict, "role_template.limit_reached", roletemplates.ErrLimitReached.Error())
	case errors.Is(err, roletemplates.ErrRoleTooLong):
		writeError(w, s.logger, http.StatusConflict, "role_template.role_too_long", roletemplates.ErrRoleTooLong.Error())
	default:
		s.logger.Error("role template operation failed", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "role template operation failed")
	}
}

// botRole is the role part of a bot row.
type botRole struct {
	description string
	templateID  pgtype.UUID
	addition    string
}

// botRoleRequest is the role part of a create or update request.
type botRoleRequest struct {
	description *string
	templateID  *uuid.UUID
	addition    *string
	clear       bool
}

// resolveBotRole validates the role fields of a request and returns the role to
// save. It writes the error response itself.
func (s *server) resolveBotRole(w http.ResponseWriter, r *http.Request, q *db.Queries, workspaceID uuid.UUID, req botRoleRequest, current botRole) (botRole, bool) {
	invalid := func(message string) (botRole, bool) {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", message)
		return botRole{}, false
	}
	if req.clear && (req.templateID != nil || req.addition != nil) {
		return invalid("clearRoleTemplate cannot be combined with roleTemplateId or roleAddition")
	}
	if req.description != nil && (req.templateID != nil || req.addition != nil) {
		return invalid("description cannot be combined with roleTemplateId or roleAddition")
	}
	next := current
	if req.clear {
		next.templateID, next.addition = pgtype.UUID{}, ""
	}
	if req.description != nil {
		// Without this check a client that does not know templates would detach
		// the bot by sending the role back unchanged.
		if next.templateID.Valid {
			return invalid("this bot uses a role template; set clearRoleTemplate to give it its own description")
		}
		if utf8.RuneCountInString(*req.description) > roletemplates.MaxRoleChars {
			return invalid("description must be at most 4000 characters")
		}
		next.description = strings.TrimSpace(*req.description)
	}
	if req.templateID == nil && req.addition == nil {
		return next, true
	}
	if req.templateID != nil {
		next.templateID = toPGUUID(*req.templateID)
	}
	if req.addition != nil {
		next.addition = strings.TrimSpace(*req.addition)
	}
	if !next.templateID.Valid {
		return invalid("roleAddition needs a role template")
	}
	if err := roletemplates.Lock(r.Context(), q, workspaceID); err != nil {
		s.writeRoleTemplateError(w, err)
		return botRole{}, false
	}
	role, err := roletemplates.Resolve(r.Context(), q, s.keyRing, workspaceID, fromPGUUID(next.templateID), next.addition)
	if err != nil {
		s.writeRoleTemplateError(w, err)
		return botRole{}, false
	}
	next.description = role
	return next, true
}

func toAPIRoleTemplate(t roletemplates.Template) apigen.RoleTemplate {
	out := apigen.RoleTemplate{
		Id: fromPGUUID(t.ID), Name: t.Name, Content: t.Content, Version: t.Version,
		UpdatedAt: t.UpdatedAt.Time.UTC(), Bots: make([]apigen.RoleTemplateBot, 0, len(t.Bots)),
	}
	if t.UpdatedByName != "" {
		out.UpdatedByName = &t.UpdatedByName
	}
	for _, b := range t.Bots {
		out.Bots = append(out.Bots, apigen.RoleTemplateBot{Id: fromPGUUID(b.ID), Name: b.Name, AvatarSeed: b.AvatarSeed, RoleAddition: b.RoleAddition})
	}
	return out
}

func (s *server) handleListRoleTemplates(w http.ResponseWriter, r *http.Request) {
	ws, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	rows, err := s.roleTemplates().List(r.Context(), fromPGUUID(ws.ID))
	if err != nil {
		s.writeRoleTemplateError(w, err)
		return
	}
	out := apigen.RoleTemplateList{Templates: make([]apigen.RoleTemplate, 0, len(rows))}
	for _, t := range rows {
		out.Templates = append(out.Templates, toAPIRoleTemplate(t))
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

// writeRoleTemplate answers a write with the same view that the list returns.
func (s *server) writeRoleTemplate(w http.ResponseWriter, r *http.Request, status int, row db.RoleTemplate) {
	rows, err := s.roleTemplates().List(r.Context(), fromPGUUID(row.WorkspaceID))
	if err != nil {
		s.writeRoleTemplateError(w, err)
		return
	}
	for _, t := range rows {
		if t.ID == row.ID {
			writeJSON(w, s.logger, status, toAPIRoleTemplate(t))
			return
		}
	}
	s.writeRoleTemplateError(w, roletemplates.ErrNotFound)
}

func (s *server) handleCreateRoleTemplate(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionManageRoleTemplates)
	if !ok {
		return
	}
	var req apigen.CreateRoleTemplateRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}
	row, err := s.roleTemplates().Create(r.Context(), fromPGUUID(ws.ID), claims.Subject, req.Name, req.Content)
	if err != nil {
		s.writeRoleTemplateError(w, err)
		return
	}
	s.writeRoleTemplate(w, r, http.StatusCreated, row)
}

func (s *server) roleTemplateID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "templateID"))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid role template identifier")
		return uuid.Nil, false
	}
	return id, true
}

func (s *server) handleUpdateRoleTemplate(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionManageRoleTemplates)
	if !ok {
		return
	}
	id, ok := s.roleTemplateID(w, r)
	if !ok {
		return
	}
	var req apigen.UpdateRoleTemplateRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}
	if req.Version < 1 {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "version must be at least 1")
		return
	}
	row, err := s.roleTemplates().Update(r.Context(), fromPGUUID(ws.ID), claims.Subject, id, req.Version, req.Name, req.Content)
	if err != nil {
		s.writeRoleTemplateError(w, err)
		return
	}
	s.writeRoleTemplate(w, r, http.StatusOK, row)
}

func (s *server) handleDeleteRoleTemplate(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionManageRoleTemplates)
	if !ok {
		return
	}
	id, ok := s.roleTemplateID(w, r)
	if !ok {
		return
	}
	if err := s.roleTemplates().Delete(r.Context(), fromPGUUID(ws.ID), claims.Subject, id); err != nil {
		s.writeRoleTemplateError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAssignRoleTemplate lets members assign templates to their own bots, so it
// needs only the right to create bots. The service checks every single bot.
func (s *server) handleAssignRoleTemplate(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionCreateBot)
	if !ok {
		return
	}
	id, ok := s.roleTemplateID(w, r)
	if !ok {
		return
	}
	var req apigen.AssignRoleTemplateRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}
	var assign, unassign []uuid.UUID
	if req.Assign != nil {
		assign = *req.Assign
	}
	if req.Unassign != nil {
		unassign = *req.Unassign
	}
	if err := s.roleTemplates().Assign(r.Context(), fromPGUUID(ws.ID), claims.Subject, id, assign, unassign); err != nil {
		s.writeRoleTemplateError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
