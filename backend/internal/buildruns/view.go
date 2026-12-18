// SPDX-License-Identifier: AGPL-3.0-only

package buildruns

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// StepView is one step of a run as people see it.
type StepView struct {
	buildlines.Step
	RoleName string
	// State is done, current, pending or skipped.
	State    string
	Failures int
}

// GateView is the latest result of a gate in a step.
type GateView struct {
	Step, Type, Status, Detail, SHA string
	CheckedAt                       pgtype.Timestamptz
}

// BotView is a bot of the line with its role and whether it works on the run now.
type BotView struct {
	ID         uuid.UUID
	Name, Seed string
	Role       string
	Working    bool
}

// Detail is everything the run page shows.
type Detail struct {
	db.BuildRun
	LineName        string
	MergeRequestURL string
	Steps           []StepView
	Gates           []GateView
	Questions       []db.ListBuildRunQuestionsRow
	QuestionBots    map[uuid.UUID]string
	Decisions       []db.ListBuildRunDecisionsRow
	Events          []db.BuildRunEvent
	Bots            []BotView
	SpentMicros     int64
	Results         []ResultView
	// Parts are the parts of the current visit of a split step.
	Parts []PartView
}

// PartView is one part of a split step.
type PartView struct {
	Title, Branch, BotName string
	// State is done, working or waiting.
	State string
}

// ResultView is a result or review that a bot reported.
type ResultView struct {
	Visit     int32
	Step      string
	BotID     uuid.UUID
	Kind      string
	Summary   string
	MR        int
	Criteria  []string
	TestPlan  string
	Verdict   string
	CommitSHA string
	CreatedAt pgtype.Timestamptz
}

// List returns runs of the workspace, newest first. The caller must have
// checked that the user belongs to the workspace.
func (e *Engine) List(ctx context.Context, workspaceID uuid.UUID, lineID *uuid.UUID, activeOnly bool) ([]db.ListBuildRunsRow, error) {
	line := pgtype.UUID{}
	if lineID != nil {
		line = pgID(*lineID)
	}
	rows, err := db.New(e.Pool).ListBuildRuns(ctx, db.ListBuildRunsParams{WorkspaceID: pgID(workspaceID), LineID: line, ActiveOnly: activeOnly, RowLimit: 200})
	if err != nil {
		return nil, fmt.Errorf("list build runs: %w", err)
	}
	return rows, nil
}

// StepName names the current step of a listed run.
func StepName(row db.ListBuildRunsRow) string {
	r, err := decodeRun(row.BuildRun)
	if err != nil {
		return ""
	}
	return r.current().Name
}

// Get returns the run page. The caller must have checked that the user
// belongs to the workspace.
func (e *Engine) Get(ctx context.Context, workspaceID, runID uuid.UUID) (Detail, error) {
	q := db.New(e.Pool)
	row, err := q.GetBuildRun(ctx, db.GetBuildRunParams{WorkspaceID: pgID(workspaceID), ID: pgID(runID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Detail{}, ErrNotFound
	}
	if err != nil {
		return Detail{}, fmt.Errorf("load build run: %w", err)
	}
	r, err := decodeRun(row)
	if err != nil {
		return Detail{}, err
	}
	line, err := q.GetBuildLine(ctx, db.GetBuildLineParams{WorkspaceID: row.WorkspaceID, ID: row.LineID})
	if err != nil {
		return Detail{}, fmt.Errorf("load line of build run: %w", err)
	}
	d := Detail{BuildRun: row, LineName: line.BuildLine.Name, QuestionBots: map[uuid.UUID]string{}}
	if row.MergeRequest.Valid {
		d.MergeRequestURL = mergeRequestURL(line.BuildLine, int(row.MergeRequest.Int32))
	}
	_, current, _ := r.step(r.StepKey)
	for i, s := range r.def.Steps {
		state := "pending"
		switch {
		case row.Status == StatusSucceeded || (current >= 0 && i < current):
			state = "done"
		case i == current:
			state = "current"
		}
		d.Steps = append(d.Steps, StepView{Step: s, RoleName: r.roleName(s.Role), State: state, Failures: r.attempts[s.Key]})
	}
	gates, err := q.ListBuildRunGates(ctx, db.ListBuildRunGatesParams{WorkspaceID: row.WorkspaceID, RunID: row.ID})
	if err != nil {
		return Detail{}, fmt.Errorf("list gates of build run: %w", err)
	}
	latestVisit := map[string]int32{}
	for _, g := range gates {
		if g.Visit > latestVisit[g.StepKey] {
			latestVisit[g.StepKey] = g.Visit
		}
	}
	for _, g := range gates {
		if g.Visit == latestVisit[g.StepKey] {
			d.Gates = append(d.Gates, GateView{Step: g.StepKey, Type: g.GateType, Status: g.Status, Detail: g.Detail, SHA: g.Sha, CheckedAt: g.CheckedAt})
		}
	}
	if d.Questions, err = q.ListBuildRunQuestions(ctx, db.ListBuildRunQuestionsParams{WorkspaceID: row.WorkspaceID, RunID: row.ID}); err != nil {
		return Detail{}, fmt.Errorf("list questions of build run: %w", err)
	}
	if d.Decisions, err = q.ListBuildRunDecisions(ctx, db.ListBuildRunDecisionsParams{WorkspaceID: row.WorkspaceID, RunID: row.ID}); err != nil {
		return Detail{}, fmt.Errorf("list approvals of build run: %w", err)
	}
	if d.Events, err = q.ListBuildRunEvents(ctx, db.ListBuildRunEventsParams{WorkspaceID: row.WorkspaceID, RunID: row.ID}); err != nil {
		return Detail{}, fmt.Errorf("list events of build run: %w", err)
	}
	if d.SpentMicros, err = q.BuildRunSpend(ctx, db.BuildRunSpendParams{WorkspaceID: row.WorkspaceID, RunID: row.ID}); err != nil {
		return Detail{}, fmt.Errorf("read spend of build run: %w", err)
	}
	working := map[uuid.UUID]bool{}
	if !finished(row.Status) {
		turns, err := q.ListBuildRunVisitTurns(ctx, db.ListBuildRunVisitTurnsParams{WorkspaceID: row.WorkspaceID, RunID: row.ID, Visit: row.Visit})
		if err != nil {
			return Detail{}, fmt.Errorf("list turns of build run: %w", err)
		}
		for _, t := range turns {
			if t.Status == "queued" || t.Status == "running" || t.Status == "waiting_secret" {
				working[t.BotID.Bytes] = true
			}
		}
	}
	bots, err := q.ListBuildLineBots(ctx, row.WorkspaceID)
	if err != nil {
		return Detail{}, fmt.Errorf("list bots of build line: %w", err)
	}
	names := map[uuid.UUID]string{}
	for _, b := range bots {
		if b.LineID != row.LineID {
			continue
		}
		names[b.ID.Bytes] = b.Name
		d.Bots = append(d.Bots, BotView{ID: b.ID.Bytes, Name: b.Name, Seed: b.AvatarSeed, Role: r.roleName(b.RoleKey), Working: working[b.ID.Bytes]})
	}
	for _, question := range d.Questions {
		if name, ok := names[question.BotID.Bytes]; ok {
			d.QuestionBots[question.BotID.Bytes] = name
		}
	}
	rows, err := q.ListBuildRunResults(ctx, db.ListBuildRunResultsParams{WorkspaceID: row.WorkspaceID, RunID: row.ID})
	if err != nil {
		return Detail{}, fmt.Errorf("list results of build run: %w", err)
	}
	if d.Parts, err = e.partViews(ctx, q, r, rows, names); err != nil {
		return Detail{}, err
	}
	stepOfVisit, err := e.stepsByVisit(ctx, q, row)
	if err != nil {
		return Detail{}, err
	}
	for _, res := range decodeResults(rows) {
		d.Results = append(d.Results, ResultView{
			Visit: res.Visit, Step: stepOfVisit[res.Visit], BotID: res.BotID.Bytes, Kind: res.Kind, Summary: res.payload.Summary, MR: res.payload.MergeRequest,
			Criteria: res.payload.AcceptanceCriteria, TestPlan: res.payload.TestPlan, Verdict: res.payload.Verdict, CommitSHA: res.payload.CommitSHA, CreatedAt: res.CreatedAt,
		})
	}
	return d, nil
}

func (e *Engine) stepsByVisit(ctx context.Context, q *db.Queries, row db.BuildRun) (map[int32]string, error) {
	out := map[int32]string{}
	for visit := int32(1); visit <= row.Visit; visit++ {
		turns, err := q.ListBuildRunVisitTurns(ctx, db.ListBuildRunVisitTurnsParams{WorkspaceID: row.WorkspaceID, RunID: row.ID, Visit: visit})
		if err != nil {
			return nil, fmt.Errorf("list turns of build run: %w", err)
		}
		if len(turns) > 0 {
			out[visit] = turns[0].StepKey
		}
	}
	return out, nil
}

// mergeRequestURL builds the web address of a merge request for people.
func mergeRequestURL(line db.BuildLine, number int) string {
	base := strings.TrimSuffix(strings.Replace(line.GitOrigin, ":443", "", 1), "/") + "/" + line.ProjectPath
	switch githost.Provider(line.GitProvider) {
	case githost.GitHub:
		return fmt.Sprintf("%s/pull/%d", base, number)
	case githost.Gitea:
		return fmt.Sprintf("%s/pulls/%d", base, number)
	}
	return fmt.Sprintf("%s/-/merge_requests/%d", base, number)
}

func (e *Engine) partViews(ctx context.Context, q *db.Queries, r *run, rows []db.BuildRunResult, names map[uuid.UUID]string) ([]PartView, error) {
	parts, err := e.visitParts(ctx, q, r)
	if err != nil || len(parts) == 0 {
		return nil, err
	}
	turns, err := q.ListBuildRunVisitTurns(ctx, db.ListBuildRunVisitTurnsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit})
	if err != nil {
		return nil, fmt.Errorf("list turns of build run: %w", err)
	}
	done, working := map[pgtype.UUID]bool{}, map[pgtype.UUID]bool{}
	for _, res := range rows {
		if res.Visit == r.Visit {
			done[res.SubtaskID] = true
		}
	}
	for _, t := range turns {
		working[t.SubtaskID] = t.Status == "queued" || t.Status == "running" || t.Status == "waiting_secret"
	}
	out := make([]PartView, 0, len(parts))
	for _, p := range parts {
		state := "waiting"
		switch {
		case done[p.ID]:
			state = "done"
		case working[p.ID]:
			state = "working"
		}
		out = append(out, PartView{Title: p.Title, Branch: p.Branch, BotName: names[p.BotID.Bytes], State: state})
	}
	return out, nil
}
