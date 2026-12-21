// SPDX-License-Identifier: AGPL-3.0-only

package buildruns

import (
	"errors"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/google/uuid"
)

func TestHasEvidence(t *testing.T) {
	cases := []struct {
		name      string
		index     int
		criterion string
		evidence  []evidence
		want      bool
	}{
		{
			name:      "exact match",
			index:     1,
			criterion: "CSV has a header",
			evidence:  []evidence{{Criterion: "CSV has a header", Evidence: "test_header"}},
			want:      true,
		},
		{
			name:      "case insensitive match",
			index:     1,
			criterion: "CSV has a header",
			evidence:  []evidence{{Criterion: "csv has a header", Evidence: "test_header"}},
			want:      true,
		},
		{
			name:      "bare plan number",
			index:     1,
			criterion: "CSV has a header",
			evidence:  []evidence{{Criterion: "1", Evidence: "test_header"}},
			want:      true,
		},
		{
			name:      "hash plan number",
			index:     2,
			criterion: "Empty period gives header only",
			evidence:  []evidence{{Criterion: "#2", Evidence: "test_empty"}},
			want:      true,
		},
		{
			name:      "trailing dot number",
			index:     3,
			criterion: "Filters by date",
			evidence:  []evidence{{Criterion: "3.", Evidence: "test_filter"}},
			want:      true,
		},
		{
			name:      "number with shortened summary",
			index:     1,
			criterion: "CSV has a header with localized column names",
			evidence:  []evidence{{Criterion: "1. CSV header", Evidence: "test_header"}},
			want:      true,
		},
		{
			name:      "number with parenthesis and summary",
			index:     4,
			criterion: "Handles empty input",
			evidence:  []evidence{{Criterion: "4) empty input", Evidence: "test_empty"}},
			want:      true,
		},
		{
			name:      "number with dash and summary",
			index:     5,
			criterion: "Exports UTF-8",
			evidence:  []evidence{{Criterion: "5 - UTF-8 export", Evidence: "test_utf8"}},
			want:      true,
		},
		{
			name:      "english criterion prefix",
			index:     1,
			criterion: "CSV has a header",
			evidence:  []evidence{{Criterion: "Criterion 1: CSV header", Evidence: "test_header"}},
			want:      true,
		},
		{
			name:      "german kriterium prefix",
			index:     2,
			criterion: "Leerer Zeitraum liefert nur Kopfzeile",
			evidence:  []evidence{{Criterion: "Kriterium 2: leerer Zeitraum", Evidence: "test_empty"}},
			want:      true,
		},
		{
			name:      "ac prefix without space",
			index:     3,
			criterion: "Supports pagination",
			evidence:  []evidence{{Criterion: "AC3", Evidence: "test_page"}},
			want:      true,
		},
		{
			name:      "ac prefix with space and colon",
			index:     3,
			criterion: "Supports pagination",
			evidence:  []evidence{{Criterion: "AC 3: pagination", Evidence: "test_page"}},
			want:      true,
		},
		{
			name:      "numbered exact text without index",
			index:     0,
			criterion: "CSV has a header",
			evidence:  []evidence{{Criterion: "1. CSV has a header", Evidence: "test_header"}},
			want:      true,
		},
		{
			name:      "reject number 10 for index 1",
			index:     1,
			criterion: "First criterion",
			evidence:  []evidence{{Criterion: "10. Tenth criterion", Evidence: "test_ten"}},
			want:      false,
		},
		{
			name:      "reject number 1 for index 10",
			index:     10,
			criterion: "Tenth criterion",
			evidence:  []evidence{{Criterion: "1. First criterion", Evidence: "test_one"}},
			want:      false,
		},
		{
			name:      "reject prose starting with percentage number",
			index:     100,
			criterion: "Coverage requirement",
			evidence:  []evidence{{Criterion: "100% coverage", Evidence: "go test -cover"}},
			want:      false,
		},
		{
			name:      "reject prose starting with http status",
			index:     200,
			criterion: "Returns OK",
			evidence:  []evidence{{Criterion: "200 OK response", Evidence: "curl"}},
			want:      false,
		},
		{
			name:      "reject empty evidence text",
			index:     1,
			criterion: "CSV has a header",
			evidence:  []evidence{{Criterion: "1", Evidence: "   "}},
			want:      false,
		},
		{
			name:      "reject missing criterion",
			index:     2,
			criterion: "Empty period gives header only",
			evidence:  []evidence{{Criterion: "1", Evidence: "test_header"}},
			want:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := (resultPayload{Evidence: tc.evidence}).hasEvidence(tc.index, tc.criterion)
			if got != tc.want {
				t.Fatalf("hasEvidence(%d, %q) = %v, want %v (evidence=%+v)", tc.index, tc.criterion, got, tc.want, tc.evidence)
			}
		})
	}
}

func TestToolsResultExposesSafeMessageAndMasksInternalErrors(t *testing.T) {
	tools := Tools{}
	msgErr := toolMessageError{sentinel: ErrToolArguments, message: "missing evidence for acceptance criteria 2 (of 2)"}
	if !errors.Is(msgErr, ErrToolArguments) {
		t.Fatalf("toolMessageError should match ErrToolArguments")
	}
	if got := tools.Result("", msgErr); got != msgErr.message {
		t.Fatalf("Result(msgErr) = %q, want %q", got, msgErr.message)
	}
	if got := tools.Result("", errors.New("pq: secret connection detail")); strings.Contains(got, "pq") || strings.Contains(got, "secret") {
		t.Fatalf("internal error leaked to model: %q", got)
	}
}

func TestFindingsTextFormatsMarkdownList(t *testing.T) {
	p := resultPayload{
		Summary: "Fallback summary",
		Findings: []finding{
			{File: "public/app.js", Line: 1371, Text: "loop on error"},
			{File: "collector/split.py", Text: "duplicate helper"},
			{Text: "general note"},
		},
	}
	want := "- `public/app.js:1371` loop on error\n- `collector/split.py` duplicate helper\n- general note"
	if got := p.findingsText(); got != want {
		t.Fatalf("findingsText() = %q, want %q", got, want)
	}
	empty := resultPayload{Summary: "All good"}
	if got := empty.findingsText(); got != "All good" {
		t.Fatalf("findingsText() without findings = %q, want summary", got)
	}
}

func TestReviewGateFormatsFailuresAsMarkdown(t *testing.T) {
	botID := uuid.New()
	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	mr := &githost.MergeRequest{HeadSHA: sha}
	s := &snapshot{
		r:       &run{BuildRun: db.BuildRun{Visit: 2}},
		mr:      mr,
		authors: map[uuid.UUID]bool{},
		results: []result{
			{BuildRunResult: db.BuildRunResult{Visit: 1, Kind: "result", BotID: pgID(botID)}, payload: resultPayload{AcceptanceCriteria: []string{"First criterion", "Second criterion"}}},
			{BuildRunResult: db.BuildRunResult{Visit: 2, Kind: "review", BotID: pgID(botID)}, payload: resultPayload{
				CommitSHA: sha,
				Verdict:   "changes_requested",
				Findings:  []finding{{File: "a.go", Line: 10, Text: "fix bug"}},
				Evidence:  []evidence{{Criterion: "1", Evidence: "ok"}},
			}},
		},
	}
	status, detail, _ := reviewGate(s, buildlines.Gate{Type: buildlines.GateBotReview})
	if status != gateFailed || detail != "Changes requested:\n- `a.go:10` fix bug" {
		t.Fatalf("bot_review = (%s, %q)", status, detail)
	}
	status, detail, _ = reviewGate(s, buildlines.Gate{Type: buildlines.GateCriteriaEvidence})
	if status != gateFailed || detail != "No evidence for:\n- Second criterion" {
		t.Fatalf("criteria_evidence = (%s, %q)", status, detail)
	}
}
