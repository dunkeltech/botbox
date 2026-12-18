// SPDX-License-Identifier: AGPL-3.0-only

// Package buildlines stores reusable setups in which bots turn an issue into a
// merge request (ADR-0070). Each setup names the repository, the bots with their
// roles, the steps, and the quality gates between the steps.
package buildlines

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// StepKind says who does a step.
type StepKind string

const (
	// StepBot is done by a bot with the role of the step.
	StepBot StepKind = "bot"
	// StepMerge is done by bot.Box itself, so no bot can merge its own work.
	StepMerge StepKind = "merge"
)

// GateType names a check that bot.Box evaluates before the next step.
type GateType string

// The gate types and who decides them are listed in ADR-0070.
const (
	GateCriteriaComplete GateType = "criteria_complete"
	GateMergeRequestOpen GateType = "merge_request_open"
	GateCIJobs           GateType = "ci_jobs"
	GateCoverage         GateType = "coverage"
	GateDiffSize         GateType = "diff_size"
	GateProtectedPaths   GateType = "protected_paths"
	GateBotReview        GateType = "bot_review"
	GateCriteriaEvidence GateType = "criteria_evidence"
	GateHumanApproval    GateType = "human_approval"
)

const (
	maxRoles            = 10
	maxSteps            = 12
	maxAttempts         = 10
	maxGateItems        = 20
	maxDiffLines        = 100_000
	maxNameChars        = 80
	maxInstructionChars = 4000
	maxItemChars        = 200
)

// ErrValidation rejects a build line that could not run as written.
var ErrValidation = errors.New("invalid build line")

var keyPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$`)

// Role is a job in the line. Its bots are stored outside of the definition.
type Role struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// Gate is one check. Only the field that belongs to its type may be set.
type Gate struct {
	Type       GateType `json:"type"`
	Jobs       []string `json:"jobs,omitempty"`
	Paths      []string `json:"paths,omitempty"`
	MinPercent *int     `json:"minPercent,omitempty"`
	MaxLines   *int     `json:"maxLines,omitempty"`
}

// Step is one stage of a run. OnFail is the step that gets the reason when a
// gate fails.
type Step struct {
	Key          string   `json:"key"`
	Name         string   `json:"name"`
	Kind         StepKind `json:"kind"`
	Role         string   `json:"role,omitempty"`
	Instructions string   `json:"instructions"`
	Gates        []Gate   `json:"gates"`
	OnFail       string   `json:"onFail"`
	MaxAttempts  int      `json:"maxAttempts"`
	// Split lets the lead bot divide the step into parts that bots of the role
	// build in parallel. The lead then merges them into one merge request.
	Split bool `json:"split,omitempty"`
}

// Definition is the part of a build line that a run copies when it starts.
type Definition struct {
	Roles []Role `json:"roles"`
	Steps []Step `json:"steps"`
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrValidation, fmt.Sprintf(format, args...))
}

func cleanLine(field, value string, limit int) (string, error) {
	value = strings.TrimSpace(value)
	if n := utf8.RuneCountInString(value); n < 1 || n > limit || strings.ContainsAny(value, "\r\n\x00") {
		return "", invalid("%s must be one line of 1..%d characters", field, limit)
	}
	return value, nil
}

// Normalize trims the texts and returns an error when a run could get stuck,
// skip a check, or let a bot judge its own work.
func (d Definition) Normalize() (Definition, error) {
	out := Definition{Roles: make([]Role, 0, len(d.Roles)), Steps: make([]Step, 0, len(d.Steps))}
	if n := len(d.Roles); n < 1 || n > maxRoles {
		return out, invalid("a build line needs 1..%d roles", maxRoles)
	}
	roles := make(map[string]bool, len(d.Roles))
	for _, r := range d.Roles {
		if !keyPattern.MatchString(r.Key) || roles[r.Key] {
			return out, invalid("role keys must be unique and use a-z, 0-9 and -")
		}
		name, err := cleanLine("the role name", r.Name, maxNameChars)
		if err != nil {
			return out, err
		}
		roles[r.Key] = true
		out.Roles = append(out.Roles, Role{Key: r.Key, Name: name})
	}
	if n := len(d.Steps); n < 1 || n > maxSteps {
		return out, invalid("a build line needs 1..%d steps", maxSteps)
	}
	state := walk{roles: roles, used: map[string]bool{}, kinds: map[string]StepKind{}}
	for i, s := range d.Steps {
		step, err := state.step(s, i == len(d.Steps)-1)
		if err != nil {
			return out, err
		}
		out.Steps = append(out.Steps, step)
	}
	return out, nil
}

// walk remembers what the earlier steps of the line established.
type walk struct {
	roles, used map[string]bool
	kinds       map[string]StepKind
	hasMR       bool
	hasCriteria bool
}

func (w *walk) step(s Step, last bool) (Step, error) {
	if _, seen := w.kinds[s.Key]; seen || !keyPattern.MatchString(s.Key) {
		return s, invalid("step keys must be unique and use a-z, 0-9 and -")
	}
	name, err := cleanLine("the step name", s.Name, maxNameChars)
	if err != nil {
		return s, err
	}
	s.Name, s.Instructions = name, strings.TrimSpace(s.Instructions)
	if utf8.RuneCountInString(s.Instructions) > maxInstructionChars || strings.ContainsRune(s.Instructions, 0) {
		return s, invalid("step %q: instructions must have at most %d characters", s.Key, maxInstructionChars)
	}
	if s.MaxAttempts < 1 || s.MaxAttempts > maxAttempts {
		return s, invalid("step %q: attempts must be 1..%d", s.Key, maxAttempts)
	}
	w.kinds[s.Key] = s.Kind
	switch s.Kind {
	case StepBot:
		if !w.roles[s.Role] {
			return s, invalid("step %q: unknown role", s.Key)
		}
		if s.Instructions == "" {
			return s, invalid("step %q: instructions are required", s.Key)
		}
	case StepMerge:
		if s.Split {
			return s, invalid("step %q: bot.Box merges alone, so the step cannot be split", s.Key)
		}
		if s.Role != "" || !last {
			return s, invalid("step %q: a merge is the last step and has no role", s.Key)
		}
	default:
		return s, invalid("step %q: unknown kind", s.Key)
	}
	// Only earlier steps and the step itself are known here, so a run can never
	// jump forward over a gate.
	if w.kinds[s.OnFail] != StepBot {
		return s, invalid("step %q: a failed gate must go back to this or an earlier bot step", s.Key)
	}
	if s.Gates, err = w.gates(s); err != nil {
		return s, err
	}
	for _, g := range s.Gates {
		// A review judges one change, so its step stays with one bot.
		if s.Split && (g.Type == GateBotReview || g.Type == GateCriteriaEvidence) {
			return s, invalid("step %q: a review step cannot be split", s.Key)
		}
	}
	w.used[s.Role] = true
	return s, nil
}

func (w *walk) gates(s Step) ([]Gate, error) {
	types := make(map[GateType]bool, len(s.Gates))
	for _, g := range s.Gates {
		if types[g.Type] {
			return nil, invalid("step %q: gate %q is listed twice", s.Key, g.Type)
		}
		types[g.Type] = true
	}
	w.hasMR = w.hasMR || types[GateMergeRequestOpen]
	if s.Kind == StepMerge && (!w.hasMR || !types[GateHumanApproval]) {
		return nil, invalid("step %q: a merge needs an open merge request and a human approval", s.Key)
	}
	out := make([]Gate, 0, len(s.Gates))
	for _, g := range s.Gates {
		clean, err := g.normalize()
		if err != nil {
			return nil, fmt.Errorf("step %q: %w", s.Key, err)
		}
		switch g.Type {
		case GateCIJobs, GateCoverage, GateDiffSize, GateProtectedPaths, GateBotReview, GateCriteriaEvidence:
			if !w.hasMR {
				return nil, invalid("step %q: gate %q needs the gate %q in this or an earlier step", s.Key, g.Type, GateMergeRequestOpen)
			}
		}
		if g.Type == GateCriteriaEvidence && !w.hasCriteria {
			return nil, invalid("step %q: gate %q needs the gate %q in an earlier step", s.Key, g.Type, GateCriteriaComplete)
		}
		if g.Type == GateBotReview || g.Type == GateCriteriaEvidence {
			// The author of a change would approve it, so the judge must have a
			// role that did nothing before.
			if s.Kind != StepBot || len(w.used) == 0 || w.used[s.Role] {
				return nil, invalid("step %q: gate %q needs a bot role that did no earlier step", s.Key, g.Type)
			}
		}
		out = append(out, clean)
	}
	w.hasCriteria = w.hasCriteria || types[GateCriteriaComplete]
	return out, nil
}

func (g Gate) normalize() (Gate, error) {
	want := Gate{Type: g.Type}
	var err error
	switch g.Type {
	case GateCriteriaComplete, GateMergeRequestOpen, GateBotReview, GateCriteriaEvidence, GateHumanApproval:
	case GateCIJobs:
		want.Jobs, err = cleanItems("CI job names", g.Jobs)
	case GateProtectedPaths:
		if want.Paths, err = cleanItems("protected paths", g.Paths); err == nil {
			for _, p := range want.Paths {
				// A broken pattern would match nothing and protect nothing.
				if _, bad := path.Match(p, ""); bad != nil || strings.HasPrefix(p, "/") {
					return g, invalid("protected path %q is not a relative path pattern", p)
				}
			}
		}
	case GateCoverage:
		if want.MinPercent = g.MinPercent; g.MinPercent == nil || *g.MinPercent < 1 || *g.MinPercent > 100 {
			return g, invalid("coverage needs minPercent of 1..100")
		}
	case GateDiffSize:
		if want.MaxLines = g.MaxLines; g.MaxLines == nil || *g.MaxLines < 1 || *g.MaxLines > maxDiffLines {
			return g, invalid("diff_size needs maxLines of 1..%d", maxDiffLines)
		}
	default:
		return g, invalid("unknown gate type")
	}
	if err != nil {
		return g, err
	}
	if len(g.Jobs) != len(want.Jobs) || len(g.Paths) != len(want.Paths) || g.MinPercent != want.MinPercent || g.MaxLines != want.MaxLines {
		return g, invalid("gate %q has a setting that belongs to another gate", g.Type)
	}
	return want, nil
}

func cleanItems(field string, items []string) ([]string, error) {
	if len(items) < 1 || len(items) > maxGateItems {
		return nil, invalid("%s: name 1..%d entries", field, maxGateItems)
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		clean, err := cleanLine(field, item, maxItemChars)
		if err != nil {
			return nil, err
		}
		if seen[clean] {
			return nil, invalid("%s: %q is listed twice", field, clean)
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out, nil
}
