// SPDX-License-Identifier: AGPL-3.0-only

package buildlines

import (
	"errors"

	"github.com/dunkeltech/botbox/backend/internal/githost"

	"github.com/google/uuid"
	"strings"
	"testing"
)

func intp(v int) *int { return &v }

// feature is the default line of the design: plan, build, review, merge.
func feature() Definition {
	return Definition{
		Roles: []Role{{Key: "lead", Name: "Lead"}, {Key: "dev", Name: "Developer"}, {Key: "review", Name: "Reviewer"}},
		Steps: []Step{
			{Key: "plan", Name: "Plan", Kind: StepBot, Role: "lead", Instructions: "Write criteria.", OnFail: "plan", MaxAttempts: 2,
				Gates: []Gate{{Type: GateCriteriaComplete}, {Type: GateHumanApproval}}},
			{Key: "build", Name: "Build", Kind: StepBot, Role: "dev", Instructions: "Build it.", OnFail: "build", MaxAttempts: 3,
				Gates: []Gate{{Type: GateMergeRequestOpen}, {Type: GateCIJobs, Jobs: []string{"test", "lint"}}, {Type: GateCoverage, MinPercent: intp(80)}, {Type: GateProtectedPaths, Paths: []string{".gitlab-ci.yml", "deploy/**"}}}},
			{Key: "review", Name: "Review", Kind: StepBot, Role: "review", Instructions: "Check it.", OnFail: "build", MaxAttempts: 3,
				Gates: []Gate{{Type: GateBotReview}, {Type: GateCriteriaEvidence}}},
			{Key: "merge", Name: "Merge", Kind: StepMerge, OnFail: "build", MaxAttempts: 1, Gates: []Gate{{Type: GateHumanApproval}}},
		},
	}
}

func TestNormalizeAcceptsAndTrims(t *testing.T) {
	d := feature()
	d.Roles[0].Name = "  Lead "
	d.Steps[1].Instructions = "\n Build it. \n"
	d.Steps[1].Gates[1].Jobs = []string{" test ", "lint"}
	d.Steps[1].Split = true
	got, err := d.Normalize()
	if err != nil {
		t.Fatalf("Normalize() = %v", err)
	}
	if !got.Steps[1].Split {
		t.Error("Normalize() dropped split")
	}
	if got.Roles[0].Name != "Lead" || got.Steps[1].Instructions != "Build it." || got.Steps[1].Gates[1].Jobs[0] != "test" {
		t.Errorf("Normalize() did not trim: %+v", got)
	}
	// A step without gates is allowed: the UI warns about it instead.
	d = Definition{Roles: []Role{{Key: "dev", Name: "Dev"}}, Steps: []Step{{Key: "s", Name: "S", Kind: StepBot, Role: "dev", Instructions: "x", OnFail: "s", MaxAttempts: 1}}}
	if _, err := d.Normalize(); err != nil {
		t.Errorf("one step without gates: %v", err)
	}
}

func TestNormalizeRejects(t *testing.T) {
	for name, change := range map[string]func(*Definition){
		"no roles":               func(d *Definition) { d.Roles = nil },
		"too many roles":         func(d *Definition) { d.Roles = make([]Role, maxRoles+1) },
		"bad role key":           func(d *Definition) { d.Roles[0].Key = "Lead Bot" },
		"duplicate role":         func(d *Definition) { d.Roles[1].Key = "lead" },
		"blank role name":        func(d *Definition) { d.Roles[0].Name = " " },
		"two line role name":     func(d *Definition) { d.Roles[0].Name = "a\nb" },
		"no steps":               func(d *Definition) { d.Steps = nil },
		"too many steps":         func(d *Definition) { d.Steps = make([]Step, maxSteps+1) },
		"duplicate step":         func(d *Definition) { d.Steps[1].Key = "plan" },
		"unknown role":           func(d *Definition) { d.Steps[1].Role = "tester" },
		"unknown kind":           func(d *Definition) { d.Steps[1].Kind = "manual" },
		"no instructions":        func(d *Definition) { d.Steps[1].Instructions = " " },
		"long instructions":      func(d *Definition) { d.Steps[1].Instructions = strings.Repeat("x", 4001) },
		"zero attempts":          func(d *Definition) { d.Steps[1].MaxAttempts = 0 },
		"too many attempts":      func(d *Definition) { d.Steps[1].MaxAttempts = 11 },
		"fail goes forward":      func(d *Definition) { d.Steps[1].OnFail = "review" },
		"fail goes nowhere":      func(d *Definition) { d.Steps[1].OnFail = "" },
		"fail goes to merge":     func(d *Definition) { d.Steps[3].OnFail = "merge" },
		"merge not last":         func(d *Definition) { d.Steps[2], d.Steps[3] = d.Steps[3], d.Steps[2] },
		"merge with role":        func(d *Definition) { d.Steps[3].Role = "lead" },
		"merge without approval": func(d *Definition) { d.Steps[3].Gates = nil },
		"merge without MR":       func(d *Definition) { d.Steps[1].Gates = d.Steps[1].Gates[:0] },
		"CI before the MR": func(d *Definition) {
			d.Steps[0].Gates = append(d.Steps[0].Gates, Gate{Type: GateCIJobs, Jobs: []string{"t"}})
		},
		"gate twice":        func(d *Definition) { d.Steps[0].Gates = append(d.Steps[0].Gates, Gate{Type: GateHumanApproval}) },
		"unknown gate":      func(d *Definition) { d.Steps[0].Gates = append(d.Steps[0].Gates, Gate{Type: "vibes"}) },
		"CI without jobs":   func(d *Definition) { d.Steps[1].Gates[1].Jobs = nil },
		"CI job twice":      func(d *Definition) { d.Steps[1].Gates[1].Jobs = []string{"t", " t"} },
		"CI job blank":      func(d *Definition) { d.Steps[1].Gates[1].Jobs = []string{" "} },
		"coverage missing":  func(d *Definition) { d.Steps[1].Gates[2].MinPercent = nil },
		"coverage over 100": func(d *Definition) { d.Steps[1].Gates[2].MinPercent = intp(101) },
		"diff size zero": func(d *Definition) {
			d.Steps[1].Gates = append(d.Steps[1].Gates, Gate{Type: GateDiffSize, MaxLines: intp(0)})
		},
		"broken path pattern":         func(d *Definition) { d.Steps[1].Gates[3].Paths = []string{"deploy/["} },
		"absolute path":               func(d *Definition) { d.Steps[1].Gates[3].Paths = []string{"/etc"} },
		"setting of another gate":     func(d *Definition) { d.Steps[1].Gates[0].Jobs = []string{"t"} },
		"review by the author":        func(d *Definition) { d.Steps[2].Role = "dev" },
		"review in the first step":    func(d *Definition) { d.Steps[0].Gates = []Gate{{Type: GateMergeRequestOpen}, {Type: GateBotReview}} },
		"review in the merge step":    func(d *Definition) { d.Steps[3].Gates = append(d.Steps[3].Gates, Gate{Type: GateBotReview}) },
		"evidence by an earlier role": func(d *Definition) { d.Steps[2].Role = "lead" },
		"evidence without criteria":   func(d *Definition) { d.Steps[0].Gates = d.Steps[0].Gates[1:] },
		"split review":                func(d *Definition) { d.Steps[2].Split = true },
		"split merge":                 func(d *Definition) { d.Steps[3].Split = true },
	} {
		t.Run(name, func(t *testing.T) {
			d := feature()
			change(&d)
			if _, err := d.Normalize(); !errors.Is(err, ErrValidation) {
				t.Fatalf("Normalize() = %v, want ErrValidation", err)
			}
		})
	}
}

func TestInputNormalize(t *testing.T) {
	valid := func() Input {
		return Input{
			Name: " Feature delivery ", GitProvider: githost.GitLab, GitOrigin: PublicGitLab, ProjectPath: "odoo/addons", Definition: feature(),
			Bots:                map[string][]uuidT{"lead": {id(1)}, "dev": {id(2), id(3)}, "review": {id(4)}},
			LeadBotID:           id(1),
			RunTimeLimitMinutes: 480, MaxParallelRuns: 2,
		}
	}
	got, err := valid().normalize()
	if err != nil || got.Name != "Feature delivery" {
		t.Fatalf("normalize() = %q, %v", got.Name, err)
	}
	zero, huge := int64(0), int64(maxBudgetMicros+1)
	for name, change := range map[string]func(*Input){
		"blank name":            func(in *Input) { in.Name = "" },
		"project without group": func(in *Input) { in.ProjectPath = "addons" },
		"project with ..":       func(in *Input) { in.ProjectPath = "../addons" },
		"project URL":           func(in *Input) { in.ProjectPath = "https://gitlab.com/a/b" },
		"zero budget":           func(in *Input) { in.RunBudgetMicros = &zero },
		"huge budget":           func(in *Input) { in.RunBudgetMicros = &huge },
		"short time limit":      func(in *Input) { in.RunTimeLimitMinutes = 9 },
		"no parallel runs":      func(in *Input) { in.MaxParallelRuns = 0 },
		"role without bots":     func(in *Input) { in.Bots["review"] = nil },
		"bot with two roles":    func(in *Input) { in.Bots["review"] = []uuidT{id(2)} },
		"lead outside line":     func(in *Input) { in.LeadBotID = id(9) },
		"unknown provider":      func(in *Input) { in.GitProvider = "svn" },
		"GitHub Enterprise":     func(in *Input) { in.GitProvider, in.GitOrigin = githost.GitHub, "https://git.example.com:443" },
		"coverage on Gitea":     func(in *Input) { in.GitProvider = githost.Gitea },
		"blank label":           func(in *Input) { blank := " "; in.AutoLabel = &blank },
		"two labels":            func(in *Input) { two := "bot,ready"; in.AutoLabel = &two },
		"too many bots": func(in *Input) {
			for i := range MaxBots {
				in.Bots["dev"] = append(in.Bots["dev"], id(byte(10+i)))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := valid()
			change(&in)
			if _, err := in.normalize(); !errors.Is(err, ErrValidation) {
				t.Fatalf("normalize() = %v, want ErrValidation", err)
			}
		})
	}
}

func TestChatName(t *testing.T) {
	for in, want := range map[string]string{"Feature delivery": "feature-delivery", "Bug fixes (Odoo)": "bug-fixes-odoo", "Lieferung äöü": "lieferung-äöü", "!!!": "build-line"} {
		if got := chatName(in); got != want {
			t.Errorf("chatName(%q) = %q, want %q", in, got, want)
		}
	}
}

type uuidT = uuid.UUID

func id(b byte) uuidT { return uuidT{15: b} }
