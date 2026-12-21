// SPDX-License-Identifier: AGPL-3.0-only

package buildruns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/groups"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/notify"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Names of the tools that bots use in a build run.
const (
	ToolSubmitResult = "submit_step_result"
	ToolSubmitReview = "submit_review"
	ToolAskPeople    = "ask_people"
	ToolAssignParts  = "assign_subtasks"
)

var (
	// ErrToolUnavailable covers turns that are not a running step of a run.
	ErrToolUnavailable = errors.New("build run tool unavailable: this turn is not a running step of a build run")
	// ErrToolArguments means the call does not match the tool schema.
	ErrToolArguments = errors.New("invalid build run tool arguments")
	// ErrToolLimit means the step used up its questions.
	ErrToolLimit = errors.New("this step already asked 3 questions; continue with the answers you have")
	// ErrToolPartsNamed means the lead already split this visit of the step.
	ErrToolPartsNamed = errors.New("the parts of this step are already named; end your turn")
	// ErrToolSecret rejects text that holds a credential.
	ErrToolSecret = errors.New("the text contains a credential or secret value; remove it")

	shaPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
	// criterionNamedPrefix matches explicit plan references such as "#1",
	// "Criterion 1", "Kriterium 2", or "AC 3" (optionally followed by a summary).
	criterionNamedPrefix = regexp.MustCompile(`(?i)^(?:#|(?:criterion|kriterium|ac)\s*)(\d+)(?:$|[.):\s–—-]+)`)
	// criterionBarePrefix matches a bare plan number ("1", "1.", "1)", "1:", "1 - ...")
	// without matching prose sentences that start with a number (such as "100% coverage").
	criterionBarePrefix = regexp.MustCompile(`^(\d+)(?:$|[.):](?:\s|$)|\s+[–—-]\s+)`)
)

// toolMessageError carries a safe, actionable message for the model while
// preserving sentinel matching via errors.Is.
type toolMessageError struct {
	sentinel error
	message  string
}

func (e toolMessageError) Error() string { return e.message }
func (e toolMessageError) Unwrap() error { return e.sentinel }

// resultPayload is what a bot reports. Review fields stay empty in a result.
type resultPayload struct {
	Summary            string     `json:"summary"`
	MergeRequest       int        `json:"merge_request,omitempty"`
	AcceptanceCriteria []string   `json:"acceptance_criteria,omitempty"`
	TestPlan           string     `json:"test_plan,omitempty"`
	CommitSHA          string     `json:"commit_sha,omitempty"`
	Verdict            string     `json:"verdict,omitempty"`
	Findings           []finding  `json:"findings,omitempty"`
	Evidence           []evidence `json:"evidence,omitempty"`
}

type finding struct {
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
	Text string `json:"text"`
}

type evidence struct {
	Criterion string `json:"criterion"`
	Evidence  string `json:"evidence"`
}

func (p resultPayload) findingsText() string {
	parts := make([]string, 0, len(p.Findings))
	for _, f := range p.Findings {
		switch {
		case f.File != "" && f.Line > 0:
			parts = append(parts, fmt.Sprintf("- `%s:%d` %s", f.File, f.Line, f.Text))
		case f.File != "":
			parts = append(parts, fmt.Sprintf("- `%s` %s", f.File, f.Text))
		default:
			parts = append(parts, "- "+f.Text)
		}
	}
	if len(parts) == 0 {
		return p.Summary
	}
	return strings.Join(parts, "\n")
}

// hasEvidence accepts either the criterion text (optionally prefixed with its
// plan number) or a reference to its 1-based number in the plan.
func (p resultPayload) hasEvidence(index int, criterion string) bool {
	want := strings.TrimSpace(criterion)
	wantNorm := stripCriterionPrefix(want)
	for _, e := range p.Evidence {
		if strings.TrimSpace(e.Evidence) == "" {
			continue
		}
		got := strings.TrimSpace(e.Criterion)
		if strings.EqualFold(got, want) || (wantNorm != "" && strings.EqualFold(stripCriterionPrefix(got), wantNorm)) {
			return true
		}
		if index >= 1 {
			if n, ok := criterionIndex(got); ok && n == index {
				return true
			}
		}
	}
	return false
}

func criterionIndex(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	for _, re := range []*regexp.Regexp{criterionNamedPrefix, criterionBarePrefix} {
		m := re.FindStringSubmatch(trimmed)
		if len(m) < 2 {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 1 {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

func stripCriterionPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	for _, re := range []*regexp.Regexp{criterionNamedPrefix, criterionBarePrefix} {
		if loc := re.FindStringIndex(trimmed); loc != nil && loc[1] < len(trimmed) {
			rest := strings.TrimLeft(trimmed[loc[1]:], " \t:.-–—)")
			if rest != "" {
				return rest
			}
		}
	}
	return trimmed
}

// Tools serve the build run tools on the bot's egress worker and in the API.
type Tools struct {
	Pool   *pgxpool.Pool
	Ring   *secrets.KeyRing
	Signal notify.Signal
	Now    func() time.Time
}

// Handles reports whether name is a build run tool.
func (Tools) Handles(name string) bool {
	return name == ToolSubmitResult || name == ToolSubmitReview || name == ToolAskPeople || name == ToolAssignParts
}

// Definitions returns the schemas. Each call names its turn.
func (Tools) Definitions() []groups.TeamToolDefinition {
	str := func(max int, desc string) map[string]any {
		return map[string]any{"type": "string", "minLength": 1, "maxLength": max, "description": desc}
	}
	schema := func(required []string, props map[string]any) map[string]any {
		props["turn_id"] = map[string]string{"type": "string", "description": "The current turn ID from your build step instructions."}
		return map[string]any{"type": "object", "properties": props, "required": append(required, "turn_id"), "additionalProperties": false}
	}
	return []groups.TeamToolDefinition{
		{
			Name: ToolSubmitResult, Description: "Report the result of your build run step. Only in a build run step. bot.Box then checks the quality gates. End your turn after the call.",
			InputSchema: schema([]string{"summary"}, map[string]any{
				"summary":             str(2000, "What you did and what is left, in a few sentences."),
				"merge_request":       map[string]any{"type": "integer", "minimum": 1, "description": "Number of the merge request or pull request with your change."},
				"acceptance_criteria": map[string]any{"type": "array", "maxItems": 20, "items": str(500, "One testable criterion."), "description": "The acceptance criteria of the issue, when the step asks for them."},
				"test_plan":           str(4000, "How the criteria will be tested, when the step asks for it."),
			}),
		},
		{
			Name: ToolSubmitReview, Description: "Report your review of the merge request of a build run. Only in a review step. End your turn after the call.",
			InputSchema: schema([]string{"summary", "commit_sha", "verdict"}, map[string]any{
				"summary":    str(2000, "Your overall assessment."),
				"commit_sha": map[string]any{"type": "string", "pattern": "^[0-9a-fA-F]{7,64}$", "description": "The commit you reviewed."},
				"verdict":    map[string]any{"type": "string", "enum": []string{"approve", "changes_requested"}},
				"findings": map[string]any{"type": "array", "maxItems": 50, "items": map[string]any{
					"type": "object", "required": []string{"text"}, "additionalProperties": false,
					"properties": map[string]any{"file": map[string]any{"type": "string", "maxLength": 300}, "line": map[string]any{"type": "integer", "minimum": 1}, "text": str(1000, "The finding.")},
				}},
				"evidence": map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{
					"type": "object", "required": []string{"criterion", "evidence"}, "additionalProperties": false,
					"properties": map[string]any{"criterion": str(500, "The criterion number from the plan (e.g. \"1\") or its exact text."), "evidence": str(1000, "Test, screenshot or log that shows it holds.")},
				}},
			}),
		},
		{
			Name: ToolAssignParts, Description: "Split your build run step into parts that bots build at the same time. Only when your step instructions ask you to split. End your turn after the call.",
			InputSchema: schema([]string{"parts"}, map[string]any{
				"parts": map[string]any{"type": "array", "minItems": 1, "maxItems": maxParts, "items": map[string]any{
					"type": "object", "required": []string{"title", "instructions"}, "additionalProperties": false,
					"properties": map[string]any{"title": str(200, "Short name of the part."), "instructions": str(4000, "What the bot builds, so that it needs no questions.")},
				}},
			}),
		},
		{
			Name: ToolAskPeople, Description: "Ask the people of the build line chat a question that only a person can decide. Only in a build run step. End your turn after the call; you get the answer in a new turn.",
			InputSchema: schema([]string{"question"}, map[string]any{
				"question": str(1000, "One clear question."),
				"options":  map[string]any{"type": "array", "maxItems": 4, "items": str(200, "A possible answer."), "description": "Up to 4 answers people can pick. They can also write their own."},
			}),
		},
	}
}

// Result keeps database errors out of the model's context.
func (Tools) Result(text string, err error) string {
	if err == nil {
		return text
	}
	var msgErr toolMessageError
	if errors.As(err, &msgErr) {
		return msgErr.Error()
	}
	for _, safe := range []error{ErrToolUnavailable, ErrToolArguments, ErrToolLimit, ErrToolPartsNamed, ErrToolSecret} {
		if errors.Is(err, safe) {
			return safe.Error()
		}
	}
	return "build run tool temporarily unavailable"
}

type toolArgs struct {
	TurnID             uuid.UUID  `json:"turn_id"`
	Summary            *string    `json:"summary"`
	MergeRequest       *int       `json:"merge_request"`
	AcceptanceCriteria []string   `json:"acceptance_criteria"`
	TestPlan           *string    `json:"test_plan"`
	CommitSHA          *string    `json:"commit_sha"`
	Verdict            *string    `json:"verdict"`
	Findings           []finding  `json:"findings"`
	Evidence           []evidence `json:"evidence"`
	Question           *string    `json:"question"`
	Options            []string   `json:"options"`
	Parts              []partArg  `json:"parts"`
}

type partArg struct {
	Title        *string `json:"title"`
	Instructions *string `json:"instructions"`
}

func text(value *string, limit int, required bool) (string, bool) {
	if value == nil {
		return "", !required
	}
	v := strings.TrimSpace(*value)
	n := utf8.RuneCountInString(v)
	return v, (n > 0 || !required) && n <= limit && !strings.ContainsRune(v, 0)
}

func decodeArgs(raw json.RawMessage) (toolArgs, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var args toolArgs
	if err := dec.Decode(&args); err != nil {
		return args, ErrToolArguments
	}
	return args, nil
}

// ValidateArguments checks the names and types of the arguments only. The ACP
// proxy ends the whole turn when it refuses a call, so limits and missing
// values are left to Call, whose answer the model can correct.
func ValidateArguments(raw json.RawMessage) error {
	_, err := decodeArgs(raw)
	return err
}

// Call runs one build tool for the turn named in the arguments. The bot and
// workspace come from the trusted transport and never from the arguments.
func (t Tools) Call(ctx context.Context, workspaceID, botID uuid.UUID, name string, raw json.RawMessage) (string, error) {
	args, err := decodeArgs(raw)
	if err != nil || args.TurnID == uuid.Nil {
		return "", ErrToolArguments
	}
	if t.Pool == nil {
		return "", ErrToolUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := t.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	ws := pgID(workspaceID)
	rt, err := q.GetBuildRunTurn(ctx, db.GetBuildRunTurnParams{WorkspaceID: ws, TurnID: pgID(args.TurnID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrToolUnavailable
	}
	if err != nil {
		return "", err
	}
	row, err := q.LockBuildRun(ctx, db.LockBuildRunParams{WorkspaceID: ws, ID: rt.RunID})
	if err != nil {
		return "", err
	}
	turn, err := q.GetBotTurn(ctx, db.GetBotTurnParams{WorkspaceID: ws, ID: pgID(args.TurnID)})
	if err != nil {
		return "", err
	}
	// Only the running turn of the current visit may report, so an old turn
	// can never pass a later check.
	working := row.Phase == phaseWork || row.Phase == phaseSplit || row.Phase == phaseIntegrate
	if uuid.UUID(rt.BotID.Bytes) != botID || turn.Status != "running" || row.Status != StatusRunning || !working || row.Visit != rt.Visit {
		return "", ErrToolUnavailable
	}
	// A part that is still running after the lead started to merge reports
	// nothing any more.
	if row.Phase != phaseWork && rt.SubtaskID.Valid {
		return "", ErrToolUnavailable
	}
	r, err := decodeRun(row)
	if err != nil {
		return "", err
	}
	var out string
	var notes []uuid.UUID
	switch name {
	case ToolSubmitResult, ToolSubmitReview:
		if row.Phase == phaseSplit {
			return "", fmt.Errorf("%w: this step expects assign_subtasks", ErrToolArguments)
		}
		out, err = t.report(ctx, q, r, rt, name, args)
	case ToolAssignParts:
		if row.Phase != phaseSplit {
			return "", fmt.Errorf("%w: only the lead splits a step, when its instructions ask for it", ErrToolUnavailable)
		}
		out, err = t.assign(ctx, q, r, rt, args)
	case ToolAskPeople:
		out, notes, err = t.ask(ctx, q, r, rt, args)
	default:
		return "", ErrToolArguments
	}
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	t.Signal.Send(ctx, workspaceID, uuid.UUID(r.ConversationID.Bytes), notes)
	return out, nil
}

func (t Tools) guard(ctx context.Context, q *db.Queries, workspaceID uuid.UUID, fields ...string) error {
	if err := memory.CheckWorkspaceZeroSecret(ctx, q, t.Ring, workspaceID, fields...); err != nil {
		if errors.Is(err, memory.ErrSecretDetected) {
			return ErrToolSecret
		}
		return err
	}
	return nil
}

func (t Tools) report(ctx context.Context, q *db.Queries, r *run, rt db.GetBuildRunTurnRow, name string, args toolArgs) (string, error) {
	review := name == ToolSubmitReview
	if review != judges(r.current()) {
		if review {
			return "", fmt.Errorf("%w: this step expects submit_step_result", ErrToolArguments)
		}
		return "", fmt.Errorf("%w: this step expects submit_review", ErrToolArguments)
	}
	summary, ok := text(args.Summary, 2000, true)
	if !ok || args.Question != nil || args.Options != nil || args.Parts != nil {
		return "", ErrToolArguments
	}
	p := resultPayload{Summary: summary}
	fields := []string{summary}
	if review {
		sha, okSHA := text(args.CommitSHA, 64, true)
		if !okSHA || !shaPattern.MatchString(sha) || args.Verdict == nil || (*args.Verdict != "approve" && *args.Verdict != "changes_requested") ||
			len(args.Findings) > 50 || len(args.Evidence) > 20 || args.MergeRequest != nil || args.AcceptanceCriteria != nil || args.TestPlan != nil {
			return "", ErrToolArguments
		}
		p.CommitSHA, p.Verdict = strings.ToLower(sha), *args.Verdict
		for _, f := range args.Findings {
			body, okText := text(&f.Text, 1000, true)
			if !okText || utf8.RuneCountInString(f.File) > 300 || f.Line < 0 {
				return "", ErrToolArguments
			}
			p.Findings = append(p.Findings, finding{File: strings.TrimSpace(f.File), Line: f.Line, Text: body})
			fields = append(fields, body, f.File)
		}
		for _, ev := range args.Evidence {
			c, okC := text(&ev.Criterion, 500, true)
			v, okV := text(&ev.Evidence, 1000, true)
			if !okC || !okV {
				return "", ErrToolArguments
			}
			p.Evidence = append(p.Evidence, evidence{Criterion: c, Evidence: v})
			fields = append(fields, c, v)
		}
	} else {
		if args.CommitSHA != nil || args.Verdict != nil || args.Findings != nil || args.Evidence != nil || len(args.AcceptanceCriteria) > 20 {
			return "", ErrToolArguments
		}
		if args.MergeRequest != nil {
			if *args.MergeRequest < 1 || *args.MergeRequest > 1<<30 {
				return "", ErrToolArguments
			}
			p.MergeRequest = *args.MergeRequest
		}
		for _, c := range args.AcceptanceCriteria {
			v, okC := text(&c, 500, true)
			if !okC {
				return "", ErrToolArguments
			}
			p.AcceptanceCriteria = append(p.AcceptanceCriteria, v)
			fields = append(fields, v)
		}
		plan, okPlan := text(args.TestPlan, 4000, false)
		if !okPlan {
			return "", ErrToolArguments
		}
		p.TestPlan = plan
		fields = append(fields, plan)
	}
	if err := t.guard(ctx, q, uuid.UUID(r.WorkspaceID.Bytes), fields...); err != nil {
		return "", err
	}
	// Reject an approval that omits required criteria evidence immediately so
	// the reviewer can fix it in the same turn instead of bouncing the run back
	// to the developer step.
	if review && p.Verdict == "approve" && hasGate(r.current(), buildlines.GateCriteriaEvidence) {
		rows, err := q.ListBuildRunResults(ctx, db.ListBuildRunResultsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID})
		if err != nil {
			return "", fmt.Errorf("list results for evidence check: %w", err)
		}
		criteria := planCriteria(decodeResults(rows))
		if len(criteria) > 0 {
			var missing []string
			for i, c := range criteria {
				if !p.hasEvidence(i+1, c) {
					missing = append(missing, strconv.Itoa(i+1))
				}
			}
			if len(missing) > 0 {
				return "", toolMessageError{
					sentinel: ErrToolArguments,
					message: fmt.Sprintf(
						"missing evidence for acceptance criteria %s (of %d); include an evidence item for each criterion (reference by plan number such as \"1\" or the exact criterion text) and call submit_review again",
						strings.Join(missing, ", "), len(criteria),
					),
				}
			}
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	kind := "result"
	if review {
		kind = "review"
	}
	if _, err := q.InsertBuildRunResult(ctx, db.InsertBuildRunResultParams{
		WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit, SubtaskID: rt.SubtaskID, TurnID: rt.TurnID, BotID: rt.BotID, Kind: kind, Payload: raw,
	}); err != nil {
		return "", fmt.Errorf("save build run result: %w", err)
	}
	bot, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: r.WorkspaceID, ID: rt.BotID})
	if err != nil {
		return "", err
	}
	what := "reported the result of " + r.current().Name
	if review {
		what = fmt.Sprintf("reviewed commit %s: %s", short(p.CommitSHA), strings.ReplaceAll(p.Verdict, "_", " "))
	}
	if err := (&Engine{}).event(ctx, q, r, bot.Name, what); err != nil {
		return "", err
	}
	return "Saved. End your turn now. bot.Box checks the quality gates and starts the next step.", nil
}

func (t Tools) ask(ctx context.Context, q *db.Queries, r *run, rt db.GetBuildRunTurnRow, args toolArgs) (string, []uuid.UUID, error) {
	question, ok := text(args.Question, 1000, true)
	if !ok || len(args.Options) > 4 || args.Summary != nil || args.MergeRequest != nil || args.CommitSHA != nil || args.Verdict != nil || args.Parts != nil {
		return "", nil, ErrToolArguments
	}
	fields := []string{question}
	options := make([]string, 0, len(args.Options))
	for _, o := range args.Options {
		v, okO := text(&o, 200, true)
		if !okO {
			return "", nil, ErrToolArguments
		}
		options = append(options, v)
		fields = append(fields, v)
	}
	count, err := q.CountBuildRunVisitQuestions(ctx, db.CountBuildRunVisitQuestionsParams{WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit})
	if err != nil {
		return "", nil, err
	}
	if count >= maxQuestionsPerVisit {
		return "", nil, ErrToolLimit
	}
	if err := t.guard(ctx, q, uuid.UUID(r.WorkspaceID.Bytes), fields...); err != nil {
		return "", nil, err
	}
	rawOptions, err := json.Marshal(options)
	if err != nil {
		return "", nil, err
	}
	row, err := q.InsertBuildRunQuestion(ctx, db.InsertBuildRunQuestionParams{
		WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit, BotID: rt.BotID, TurnID: rt.TurnID, Question: question, Options: rawOptions,
	})
	if err != nil {
		return "", nil, fmt.Errorf("save build run question: %w", err)
	}
	bot, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: r.WorkspaceID, ID: rt.BotID})
	if err != nil {
		return "", nil, err
	}
	e := &Engine{}
	msg, notes, err := e.card(ctx, q, r, fmt.Sprintf("%s asks about #%d: %s", bot.Name, r.IssueNumber, question), map[string]any{"buildCard": "question", "questionId": uuid.UUID(row.ID.Bytes).String()})
	if err != nil {
		return "", nil, err
	}
	if err := q.SetBuildRunQuestionMessage(ctx, db.SetBuildRunQuestionMessageParams{WorkspaceID: r.WorkspaceID, ID: row.ID, MessageID: msg.ID}); err != nil {
		return "", nil, err
	}
	if err := e.event(ctx, q, r, bot.Name, "asked the people of the chat a question"); err != nil {
		return "", nil, err
	}
	return "The question is posted to the people of the chat. End your turn now. You get the answer in a new turn.", notes, nil
}

// assign records the parts that the lead named for the current visit.
func (t Tools) assign(ctx context.Context, q *db.Queries, r *run, rt db.GetBuildRunTurnRow, args toolArgs) (string, error) {
	if args.Summary != nil || args.Question != nil || args.Options != nil || args.MergeRequest != nil || args.CommitSHA != nil || args.Verdict != nil {
		return "", ErrToolArguments
	}
	e := &Engine{}
	limit, err := e.partLimit(ctx, q, r)
	if err != nil {
		return "", err
	}
	if len(args.Parts) < 1 || len(args.Parts) > limit {
		return "", fmt.Errorf("%w: name 1 to %d parts, one for each bot of the role", ErrToolArguments, limit)
	}
	existing, err := e.visitParts(ctx, q, r)
	if err != nil {
		return "", err
	}
	if len(existing) > 0 {
		return "", ErrToolPartsNamed
	}
	type part struct{ title, instructions string }
	parts := make([]part, 0, len(args.Parts))
	var fields []string
	for _, p := range args.Parts {
		title, okTitle := text(p.Title, 200, true)
		instructions, okText := text(p.Instructions, 4000, true)
		if !okTitle || !okText {
			return "", ErrToolArguments
		}
		parts = append(parts, part{title, instructions})
		fields = append(fields, title, instructions)
	}
	if err := t.guard(ctx, q, uuid.UUID(r.WorkspaceID.Bytes), fields...); err != nil {
		return "", err
	}
	for i, p := range parts {
		if _, err := q.InsertBuildRunSubtask(ctx, db.InsertBuildRunSubtaskParams{
			WorkspaceID: r.WorkspaceID, RunID: r.ID, Visit: r.Visit, Position: int32(i), // #nosec G115 -- at most maxParts
			Title: p.title, Instructions: p.instructions, Branch: partBranch(r.IssueNumber, r.IssueTitle, i),
		}); err != nil {
			return "", fmt.Errorf("save part of build run: %w", err)
		}
	}
	lead, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: r.WorkspaceID, ID: rt.BotID})
	if err != nil {
		return "", err
	}
	if err := e.event(ctx, q, r, lead.Name, fmt.Sprintf("split %s into %d parts", r.current().Name, len(parts))); err != nil {
		return "", err
	}
	return fmt.Sprintf("Saved %d parts. End your turn now. bot.Box gives each part to a bot and asks you to merge them when all are done.", len(parts)), nil
}
