// SPDX-License-Identifier: AGPL-3.0-only

package buildruns

import "testing"

func TestMatchPath(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{".gitlab-ci.yml", ".gitlab-ci.yml", true},
		{".gitlab-ci.yml", "sub/.gitlab-ci.yml", false},
		{"deploy/**", "deploy/prod/values.yaml", true},
		{"deploy/**", "deploy", true},
		{"deploy/**", "deployment/x", false},
		{"deploy", "deploy/a/b", true},
		{"**/secrets.yaml", "a/b/secrets.yaml", true},
		{"**/secrets.yaml", "secrets.yaml", true},
		{"*.sql", "migrations/1.sql", false},
		{"migrations/*.sql", "migrations/1.sql", true},
		{"migrations/*.sql", "migrations/x/1.sql", false},
		{"a?c", "abc", true},
		{"a?c", "a/c", false},
		{"a.b", "axb", false},
		{"x", "", false},
	} {
		if got := MatchPath(tc.pattern, tc.name); got != tc.want {
			t.Errorf("MatchPath(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

func TestBranchName(t *testing.T) {
	for title, want := range map[string]string{
		"Export invoices as CSV": "botbox/482-export-invoices-as-csv",
		"!!!":                    "botbox/482",
		"Ünïcode & spaces  here": "botbox/482-n-code-spaces-here",
		"A very long title that goes on and on beyond forty characters": "botbox/482-a-very-long-title-that-goes-on-and-on-be",
	} {
		if got := branchName(482, title); got != want {
			t.Errorf("branchName(%q) = %q, want %q", title, got, want)
		}
	}
}
