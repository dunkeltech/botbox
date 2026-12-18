// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/buildruns"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *server) writeBuildRunError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, buildruns.ErrValidation):
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid build run request")
	case errors.Is(err, buildruns.ErrSecret):
		writeError(w, s.logger, http.StatusBadRequest, "build_run.secret_rejected", buildruns.ErrSecret.Error())
	case errors.Is(err, buildruns.ErrNotFound):
		writeError(w, s.logger, http.StatusNotFound, "build_run.not_found", buildruns.ErrNotFound.Error())
	case errors.Is(err, buildruns.ErrForbidden):
		writeError(w, s.logger, http.StatusForbidden, "auth.forbidden", buildruns.ErrForbidden.Error())
	case errors.Is(err, buildruns.ErrNotReady):
		writeError(w, s.logger, http.StatusConflict, "build_line.not_ready", "the build line needs a bot for every role, a lead and an access token")
	case errors.Is(err, buildruns.ErrIssueBusy):
		writeError(w, s.logger, http.StatusConflict, "build_run.issue_busy", buildruns.ErrIssueBusy.Error())
	case errors.Is(err, buildruns.ErrIssueClosed):
		writeError(w, s.logger, http.StatusConflict, "build_run.issue_closed", buildruns.ErrIssueClosed.Error())
	case errors.Is(err, buildruns.ErrState):
		writeError(w, s.logger, http.StatusConflict, "build_run.state", buildruns.ErrState.Error())
	case errors.Is(err, githost.ErrUnauthorized):
		writeError(w, s.logger, http.StatusConflict, "git_host.unauthorized", "the Git host rejected the access token of the build line")
	case errors.Is(err, githost.ErrNotFound):
		writeError(w, s.logger, http.StatusConflict, "git_host.not_found", "the Git host does not know this repository")
	case errors.Is(err, githost.ErrUnavailable), errors.Is(err, githost.ErrRejected), errors.Is(err, githost.ErrConflict):
		writeError(w, s.logger, http.StatusBadGateway, "git_host.unavailable", "the Git host did not answer")
	default:
		s.logger.Error("build run operation failed", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "build run operation failed")
	}
}

func (s *server) uuidParam(w http.ResponseWriter, r *http.Request, name, label string) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid "+label+" identifier")
		return uuid.Nil, false
	}
	return id, true
}

func (s *server) handleListBuildLineIssues(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	lineID, ok := s.uuidParam(w, r, "lineID", "build line")
	if !ok {
		return
	}
	issues, err := s.buildRuns.Issues(r.Context(), fromPGUUID(ws.ID), claims.Subject, lineID, r.URL.Query().Get("q"))
	if err != nil {
		s.writeBuildRunError(w, err)
		return
	}
	out := apigen.GitIssueList{Issues: make([]apigen.GitIssue, 0, len(issues))}
	for _, i := range issues {
		labels := i.Labels
		if labels == nil {
			labels = []string{}
		}
		out.Issues = append(out.Issues, apigen.GitIssue{Number: i.Number, Title: i.Title, Url: i.URL, Labels: labels})
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

func (s *server) handleStartBuildRun(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionCreateBuildLine)
	if !ok {
		return
	}
	lineID, ok := s.uuidParam(w, r, "lineID", "build line")
	if !ok {
		return
	}
	var req apigen.StartBuildRunRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}
	id, err := s.buildRuns.Start(r.Context(), fromPGUUID(ws.ID), claims.Subject, lineID, req.IssueNumber)
	if err != nil {
		s.writeBuildRunError(w, err)
		return
	}
	s.writeBuildRun(w, r, http.StatusAccepted, fromPGUUID(ws.ID), claims.Subject, id)
}

func (s *server) handleListBuildRuns(w http.ResponseWriter, r *http.Request) {
	ws, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	var lineID *uuid.UUID
	if raw := r.URL.Query().Get("lineId"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid build line identifier")
			return
		}
		lineID = &id
	}
	active := false
	switch r.URL.Query().Get("active") {
	case "", "false":
	case "true":
		active = true
	default:
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "active must be true or false")
		return
	}
	rows, err := s.buildRuns.List(r.Context(), fromPGUUID(ws.ID), lineID, active)
	if err != nil {
		s.writeBuildRunError(w, err)
		return
	}
	out := apigen.BuildRunList{Runs: make([]apigen.BuildRunSummary, 0, len(rows))}
	for _, row := range rows {
		out.Runs = append(out.Runs, toAPIBuildRunSummary(row.BuildRun, row.LineName, buildruns.StepName(row)))
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

func toAPIBuildRunSummary(run db.BuildRun, lineName, stepName string) apigen.BuildRunSummary {
	out := apigen.BuildRunSummary{
		Id: fromPGUUID(run.ID), LineId: fromPGUUID(run.LineID), LineName: lineName, IssueNumber: int(run.IssueNumber),
		IssueTitle: run.IssueTitle, IssueUrl: run.IssueUrl, Status: apigen.BuildRunStatus(run.Status),
		StepKey: run.StepKey, StepName: stepName, CreatedAt: run.CreatedAt.Time.UTC(),
	}
	if run.WaitReason != "" {
		reason := apigen.BuildRunWaitReason(run.WaitReason)
		out.WaitReason = &reason
	}
	out.FinishedAt = optionalTime(run.FinishedAt)
	return out
}

func optionalTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

func (s *server) handleGetBuildRun(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	id, ok := s.uuidParam(w, r, "runID", "build run")
	if !ok {
		return
	}
	s.writeBuildRun(w, r, http.StatusOK, fromPGUUID(ws.ID), claims.Subject, id)
}

// writeBuildRun answers with the run page. Chat content is only shown to the
// people who can read the chat (ADR-0070).
func (s *server) writeBuildRun(w http.ResponseWriter, r *http.Request, status int, workspaceID, userID, runID uuid.UUID) {
	d, err := s.buildRuns.Get(r.Context(), workspaceID, runID)
	if err != nil {
		s.writeBuildRunError(w, err)
		return
	}
	member, err := s.queries.GetWorkspaceMember(r.Context(), db.GetWorkspaceMemberParams{WorkspaceID: toPGUUID(workspaceID), UserID: toPGUUID(userID)})
	if err != nil {
		s.writeBuildRunError(w, buildruns.ErrNotFound)
		return
	}
	inChat, err := s.queries.IsBuildRunChatMember(r.Context(), db.IsBuildRunChatMemberParams{WorkspaceID: d.WorkspaceID, ConversationID: d.ConversationID, MemberID: toPGUUID(userID)})
	if err != nil {
		s.writeBuildRunError(w, err)
		return
	}
	role := workspaces.Role(member.Role)
	line, err := s.queries.GetBuildLine(r.Context(), db.GetBuildLineParams{WorkspaceID: d.WorkspaceID, ID: d.LineID})
	if err != nil {
		s.writeBuildRunError(w, err)
		return
	}
	readsChat := inChat || role == workspaces.RoleOwner || role == workspaces.RoleAdmin
	writeJSON(w, s.logger, status, toAPIBuildRun(d, apiRunAccess{
		readsChat: readsChat,
		decides:   readsChat && role != workspaces.RoleViewer,
		manages:   workspaces.Can(role, workspaces.ActionManageBuildLine, line.BuildLine.CreatedByUserID == toPGUUID(userID)),
	}))
}

type apiRunAccess struct{ readsChat, decides, manages bool }

func toAPIBuildRun(d buildruns.Detail, access apiRunAccess) apigen.BuildRun {
	stepName := ""
	for _, st := range d.Steps {
		if st.Key == d.StepKey {
			stepName = st.Name
		}
	}
	sum := toAPIBuildRunSummary(d.BuildRun, d.LineName, stepName)
	out := apigen.BuildRun{
		Id: sum.Id, LineId: sum.LineId, LineName: sum.LineName, IssueNumber: sum.IssueNumber, IssueTitle: sum.IssueTitle, IssueUrl: sum.IssueUrl,
		Status: sum.Status, WaitReason: sum.WaitReason, StepKey: sum.StepKey, StepName: sum.StepName, CreatedAt: sum.CreatedAt, FinishedAt: sum.FinishedAt,
		ConversationId: fromPGUUID(d.ConversationID), SpentMicros: d.SpentMicros, CanManage: access.manages, CanDecide: access.decides,
		Steps: []apigen.BuildRunStepView{}, Gates: []apigen.BuildRunGateView{}, Questions: []apigen.BuildRunQuestion{}, Decisions: []apigen.BuildRunDecision{},
		Events: []apigen.BuildRunEvent{}, Bots: []apigen.BuildRunBot{}, Results: []apigen.BuildRunResult{}, Parts: []apigen.BuildRunPart{},
		StartedAt: optionalTime(d.StartedAt), DeadlineAt: optionalTime(d.DeadlineAt),
	}
	limit := int(d.TimeLimitMinutes)
	out.TimeLimitMinutes = &limit
	if d.MergeRequest.Valid {
		n := int(d.MergeRequest.Int32)
		out.MergeRequest, out.MergeRequestUrl = &n, &d.MergeRequestURL
	}
	out.Branch, out.HeadSha, out.Feedback, out.ErrorCode = nonEmpty(d.Branch), nonEmpty(d.HeadSha), nonEmpty(d.Feedback), nonEmpty(d.ErrorCode)
	if d.BudgetMicros.Valid {
		out.BudgetMicros = &d.BudgetMicros.Int64
	}
	for _, st := range d.Steps {
		view := apigen.BuildRunStepView{Key: st.Key, Name: st.Name, Kind: apigen.BuildRunStepViewKind(st.Kind), State: apigen.BuildRunStepViewState(st.State), Failures: st.Failures, MaxAttempts: st.MaxAttempts}
		if st.RoleName != "" && st.Role != "" {
			name := st.RoleName
			view.RoleName = &name
		}
		out.Steps = append(out.Steps, view)
	}
	for _, g := range d.Gates {
		out.Gates = append(out.Gates, apigen.BuildRunGateView{Step: g.Step, Type: apigen.BuildLineGateType(g.Type), Status: apigen.BuildRunGateViewStatus(g.Status), Detail: g.Detail, Sha: nonEmpty(g.SHA), CheckedAt: g.CheckedAt.Time.UTC()})
	}
	for _, q := range d.Questions {
		view := apigen.BuildRunQuestion{Id: fromPGUUID(q.ID), BotId: fromPGUUID(q.BotID), BotName: d.QuestionBots[q.BotID.Bytes], Open: !q.Answer.Valid, CreatedAt: q.CreatedAt.Time.UTC()}
		if access.readsChat {
			question := q.Question
			view.Question = &question
			var options []string
			if json.Unmarshal(q.Options, &options) == nil {
				view.Options = &options
			}
			if q.Answer.Valid {
				answer, by := q.Answer.String, q.AnsweredByName
				view.Answer, view.AnsweredByName = &answer, &by
			}
		}
		out.Questions = append(out.Questions, view)
	}
	for _, dec := range d.Decisions {
		view := apigen.BuildRunDecision{Id: fromPGUUID(dec.ID), Status: apigen.BuildRunDecisionStatus(dec.Status), Sha: nonEmpty(dec.Sha), DecidedByName: nonEmpty(dec.DecidedByName), CreatedAt: dec.CreatedAt.Time.UTC()}
		if access.readsChat {
			view.Comment = nonEmpty(dec.Comment)
		}
		out.Decisions = append(out.Decisions, view)
	}
	for _, ev := range d.Events {
		out.Events = append(out.Events, apigen.BuildRunEvent{Actor: ev.Actor, Text: ev.Text, CreatedAt: ev.CreatedAt.Time.UTC()})
	}
	for _, p := range d.Parts {
		out.Parts = append(out.Parts, apigen.BuildRunPart{Title: p.Title, Branch: p.Branch, BotName: nonEmpty(p.BotName), State: apigen.BuildRunPartState(p.State)})
	}
	for _, b := range d.Bots {
		out.Bots = append(out.Bots, apigen.BuildRunBot{Id: b.ID, Name: b.Name, AvatarSeed: b.Seed, Role: b.Role, Working: b.Working})
	}
	for _, res := range d.Results {
		view := apigen.BuildRunResult{Step: nonEmpty(res.Step), BotId: res.BotID, Kind: res.Kind, Summary: res.Summary, TestPlan: nonEmpty(res.TestPlan), Verdict: nonEmpty(res.Verdict), CommitSha: nonEmpty(res.CommitSHA), CreatedAt: res.CreatedAt.Time.UTC()}
		if res.MR > 0 {
			mr := res.MR
			view.MergeRequest = &mr
		}
		if len(res.Criteria) > 0 {
			criteria := res.Criteria
			view.AcceptanceCriteria = &criteria
		}
		out.Results = append(out.Results, view)
	}
	return out
}

func nonEmpty(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

func (s *server) runAction(w http.ResponseWriter, r *http.Request, action workspaces.Action, fn func(ctx context.Context, ws, user, run uuid.UUID) error) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, action)
	if !ok {
		return
	}
	id, ok := s.uuidParam(w, r, "runID", "build run")
	if !ok {
		return
	}
	if err := fn(r.Context(), fromPGUUID(ws.ID), claims.Subject, id); err != nil {
		s.writeBuildRunError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleCancelBuildRun(w http.ResponseWriter, r *http.Request) {
	s.runAction(w, r, workspaces.ActionCreateBuildLine, func(ctx context.Context, ws, user, run uuid.UUID) error {
		return s.buildRuns.Cancel(ctx, ws, user, run)
	})
}

func (s *server) handleResumeBuildRun(w http.ResponseWriter, r *http.Request) {
	var req apigen.ResumeBuildRunRequest
	s.runAction(w, r, workspaces.ActionCreateBuildLine, func(ctx context.Context, ws, user, run uuid.UUID) error {
		if !decodeJSONQuiet(r, &req) {
			return buildruns.ErrValidation
		}
		in := buildruns.ResumeInput{BudgetMicros: req.BudgetMicros, RemoveBudget: req.RemoveBudget != nil && *req.RemoveBudget}
		return s.buildRuns.Resume(ctx, ws, user, run, in)
	})
}

// handleAnswerBuildRunQuestion needs only workspace read access here. The
// engine checks chat membership and write access itself.
func (s *server) handleAnswerBuildRunQuestion(w http.ResponseWriter, r *http.Request) {
	var req apigen.AnswerBuildRunQuestionRequest
	s.runAction(w, r, workspaces.ActionViewWorkspace, func(ctx context.Context, ws, user, run uuid.UUID) error {
		question, err := uuid.Parse(chi.URLParam(r, "questionID"))
		if err != nil || !decodeJSONQuiet(r, &req) {
			return buildruns.ErrValidation
		}
		return s.buildRuns.Answer(ctx, ws, user, run, question, req.Answer)
	})
}

func (s *server) handleDecideBuildRun(w http.ResponseWriter, r *http.Request) {
	var req apigen.DecideBuildRunRequest
	s.runAction(w, r, workspaces.ActionViewWorkspace, func(ctx context.Context, ws, user, run uuid.UUID) error {
		decision, err := uuid.Parse(chi.URLParam(r, "decisionID"))
		if err != nil || !decodeJSONQuiet(r, &req) {
			return buildruns.ErrValidation
		}
		comment := ""
		if req.Comment != nil {
			comment = *req.Comment
		}
		return s.buildRuns.Decide(ctx, ws, user, run, decision, req.Approve, comment)
	})
}

// decodeJSONQuiet decodes a strict JSON body without answering the client, so
// the caller can check access before it reports a bad body.
func decodeJSONQuiet(r *http.Request, dst any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil {
		return false
	}
	var extra json.RawMessage
	return dec.Decode(&extra) == io.EOF
}

// parseBuildMeta reads the build run of a system line and the card of a
// build_card message (ADR-0070).
func parseBuildMeta(kind string, raw []byte) (*apigen.ChatMessageBuildCard, *uuid.UUID) {
	var meta struct {
		RunID      uuid.UUID `json:"buildRunId"`
		Card       string    `json:"buildCard"`
		QuestionID uuid.UUID `json:"questionId"`
		DecisionID uuid.UUID `json:"decisionId"`
	}
	if json.Unmarshal(raw, &meta) != nil || meta.RunID == uuid.Nil {
		return nil, nil
	}
	run := meta.RunID
	if kind != "build_card" {
		return nil, &run
	}
	card := &apigen.ChatMessageBuildCard{RunId: run, Type: apigen.ChatMessageBuildCardType(meta.Card)}
	switch {
	case meta.Card == "question" && meta.QuestionID != uuid.Nil:
		card.QuestionId = &meta.QuestionID
	case meta.Card == "approval" && meta.DecisionID != uuid.Nil:
		card.DecisionId = &meta.DecisionID
	default:
		return nil, &run
	}
	return card, &run
}
