// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"errors"
	"net/http"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *server) buildLines() buildlines.Service {
	return buildlines.Service{Pool: s.pool, Ring: s.keyRing}
}

func (s *server) writeBuildLineError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, buildlines.ErrValidation):
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, memory.ErrSecretDetected):
		writeError(w, s.logger, http.StatusBadRequest, "build_line.secret_rejected", "build lines cannot contain credentials or secret values")
	case errors.Is(err, buildlines.ErrNotFound):
		writeError(w, s.logger, http.StatusNotFound, "build_line.not_found", buildlines.ErrNotFound.Error())
	case errors.Is(err, buildlines.ErrBotNotFound):
		writeError(w, s.logger, http.StatusNotFound, "bot.not_found", buildlines.ErrBotNotFound.Error())
	case errors.Is(err, buildlines.ErrForbidden):
		writeError(w, s.logger, http.StatusForbidden, "auth.forbidden", buildlines.ErrForbidden.Error())
	case errors.Is(err, buildlines.ErrNameTaken):
		writeError(w, s.logger, http.StatusConflict, "build_line.name_taken", buildlines.ErrNameTaken.Error())
	case errors.Is(err, buildlines.ErrVersionConflict):
		writeError(w, s.logger, http.StatusConflict, "build_line.version_conflict", buildlines.ErrVersionConflict.Error())
	case errors.Is(err, buildlines.ErrBusy):
		writeError(w, s.logger, http.StatusConflict, "build_line.busy", buildlines.ErrBusy.Error())
	case errors.Is(err, buildlines.ErrLimitReached):
		writeError(w, s.logger, http.StatusConflict, "build_line.limit_reached", buildlines.ErrLimitReached.Error())
	default:
		s.logger.Error("build line operation failed", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "build line operation failed")
	}
}

func buildLineInput(req apigen.UpdateBuildLineRequest) buildlines.Input {
	in := buildlines.Input{
		Name: req.Name, GitProvider: githost.Provider(req.GitProvider), GitOrigin: req.GitOrigin, ProjectPath: req.ProjectPath,
		GitTokenSecretID: req.GitTokenSecretId, LeadBotID: req.LeadBotId,
		RunBudgetMicros: req.RunBudgetMicros, RunTimeLimitMinutes: req.RunTimeLimitMinutes, MaxParallelRuns: req.MaxParallelRuns,
		AutoLabel: req.AutoLabel, Bots: make(map[string][]uuid.UUID, len(req.Roles)),
	}
	for _, r := range req.Roles {
		in.Definition.Roles = append(in.Definition.Roles, buildlines.Role{Key: r.Key, Name: r.Name})
		in.Bots[r.Key] = r.BotIds
	}
	for _, st := range req.Steps {
		step := buildlines.Step{
			Key: st.Key, Name: st.Name, Kind: buildlines.StepKind(st.Kind), Instructions: st.Instructions,
			OnFail: st.OnFail, MaxAttempts: st.MaxAttempts, Split: st.Split != nil && *st.Split,
		}
		if st.Role != nil {
			step.Role = *st.Role
		}
		for _, g := range st.Gates {
			gate := buildlines.Gate{Type: buildlines.GateType(g.Type), MinPercent: g.MinPercent, MaxLines: g.MaxLines}
			if g.Jobs != nil {
				gate.Jobs = *g.Jobs
			}
			if g.Paths != nil {
				gate.Paths = *g.Paths
			}
			step.Gates = append(step.Gates, gate)
		}
		in.Definition.Steps = append(in.Definition.Steps, step)
	}
	return in
}

func toAPIBuildLine(l buildlines.Line) apigen.BuildLine {
	out := apigen.BuildLine{
		Id: fromPGUUID(l.ID), Name: l.Name, GitProvider: apigen.BuildLineGitProvider(l.GitProvider), GitOrigin: l.GitOrigin, ProjectPath: l.ProjectPath,
		ConversationId: fromPGUUID(l.ConversationID), RunTimeLimitMinutes: l.RunTimeLimitMinutes, MaxParallelRuns: l.MaxParallelRuns,
		Version: l.Version, Ready: l.LeadBotID.Valid && l.GitTokenSecretID.Valid, UpdatedAt: l.UpdatedAt.Time.UTC(),
		Roles: make([]apigen.BuildLineRole, 0, len(l.Definition.Roles)), Steps: make([]apigen.BuildLineStep, 0, len(l.Definition.Steps)),
	}
	if l.LeadBotID.Valid {
		id := fromPGUUID(l.LeadBotID)
		out.LeadBotId = &id
	}
	if l.AutoLabel.Valid {
		out.AutoLabel = &l.AutoLabel.String
	}
	if l.GitTokenSecretID.Valid {
		id := fromPGUUID(l.GitTokenSecretID)
		out.GitTokenSecretId = &id
	}
	if l.CreatedByUserID.Valid {
		id := fromPGUUID(l.CreatedByUserID)
		out.CreatedByUserId = &id
	}
	if l.RunBudgetMicros.Valid {
		out.RunBudgetMicros = &l.RunBudgetMicros.Int64
	}
	for _, r := range l.Definition.Roles {
		role := apigen.BuildLineRole{Key: r.Key, Name: r.Name, Bots: make([]apigen.BuildLineBot, 0, len(l.Bots[r.Key]))}
		for _, b := range l.Bots[r.Key] {
			role.Bots = append(role.Bots, apigen.BuildLineBot{Id: fromPGUUID(b.ID), Name: b.Name, AvatarSeed: b.AvatarSeed})
		}
		out.Ready = out.Ready && len(role.Bots) > 0
		out.Roles = append(out.Roles, role)
	}
	for _, st := range l.Definition.Steps {
		step := apigen.BuildLineStep{
			Key: st.Key, Name: st.Name, Kind: apigen.BuildLineStepKind(st.Kind), Instructions: st.Instructions,
			OnFail: st.OnFail, MaxAttempts: st.MaxAttempts, Gates: make([]apigen.BuildLineGate, 0, len(st.Gates)),
		}
		if st.Role != "" {
			step.Role = &st.Role
		}
		if st.Split {
			split := true
			step.Split = &split
		}
		for _, g := range st.Gates {
			gate := apigen.BuildLineGate{Type: apigen.BuildLineGateType(g.Type), MinPercent: g.MinPercent, MaxLines: g.MaxLines}
			if len(g.Jobs) > 0 {
				gate.Jobs = &g.Jobs
			}
			if len(g.Paths) > 0 {
				gate.Paths = &g.Paths
			}
			step.Gates = append(step.Gates, gate)
		}
		out.Steps = append(out.Steps, step)
	}
	return out
}

func (s *server) buildLineID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "lineID"))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid build line identifier")
		return uuid.Nil, false
	}
	return id, true
}

func (s *server) writeBuildLine(w http.ResponseWriter, r *http.Request, status int, workspaceID, id uuid.UUID) {
	line, err := s.buildLines().Get(r.Context(), workspaceID, id)
	if err != nil {
		s.writeBuildLineError(w, err)
		return
	}
	writeJSON(w, s.logger, status, toAPIBuildLine(line))
}

func (s *server) handleListBuildLines(w http.ResponseWriter, r *http.Request) {
	ws, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	rows, err := s.buildLines().List(r.Context(), fromPGUUID(ws.ID))
	if err != nil {
		s.writeBuildLineError(w, err)
		return
	}
	out := apigen.BuildLineList{Lines: make([]apigen.BuildLine, 0, len(rows))}
	for _, l := range rows {
		out.Lines = append(out.Lines, toAPIBuildLine(l))
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

func (s *server) handleGetBuildLine(w http.ResponseWriter, r *http.Request) {
	ws, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	id, ok := s.buildLineID(w, r)
	if !ok {
		return
	}
	s.writeBuildLine(w, r, http.StatusOK, fromPGUUID(ws.ID), id)
}

func (s *server) handleCreateBuildLine(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionCreateBuildLine)
	if !ok {
		return
	}
	var req apigen.CreateBuildLineRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}
	var people []uuid.UUID
	if req.MemberUserIds != nil {
		people = *req.MemberUserIds
	}
	in := buildLineInput(apigen.UpdateBuildLineRequest{
		Name: req.Name, GitProvider: apigen.UpdateBuildLineRequestGitProvider(req.GitProvider), GitOrigin: req.GitOrigin,
		GitTokenSecretId: req.GitTokenSecretId, ProjectPath: req.ProjectPath, LeadBotId: req.LeadBotId,
		RunBudgetMicros: req.RunBudgetMicros, RunTimeLimitMinutes: req.RunTimeLimitMinutes, MaxParallelRuns: req.MaxParallelRuns,
		AutoLabel: req.AutoLabel, Roles: req.Roles, Steps: req.Steps,
	})
	id, err := s.buildLines().Create(r.Context(), fromPGUUID(ws.ID), claims.Subject, in, people)
	if err != nil {
		s.writeBuildLineError(w, err)
		return
	}
	s.writeBuildLine(w, r, http.StatusCreated, fromPGUUID(ws.ID), id)
}

// handleUpdateBuildLine needs the right to create lines first. The service then
// checks whether the caller may change this one.
func (s *server) handleUpdateBuildLine(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionCreateBuildLine)
	if !ok {
		return
	}
	id, ok := s.buildLineID(w, r)
	if !ok {
		return
	}
	var req apigen.UpdateBuildLineRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}
	if err := s.buildLines().Update(r.Context(), fromPGUUID(ws.ID), claims.Subject, id, req.Version, buildLineInput(req)); err != nil {
		s.writeBuildLineError(w, err)
		return
	}
	s.writeBuildLine(w, r, http.StatusOK, fromPGUUID(ws.ID), id)
}

func (s *server) handleDeleteBuildLine(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionCreateBuildLine)
	if !ok {
		return
	}
	id, ok := s.buildLineID(w, r)
	if !ok {
		return
	}
	if err := s.buildLines().Delete(r.Context(), fromPGUUID(ws.ID), claims.Subject, id); err != nil {
		s.writeBuildLineError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
