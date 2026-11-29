// SPDX-License-Identifier: AGPL-3.0-only

package approvals

import "testing"

func TestContainsPhraseBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		phrase string
		want   bool
	}{
		{name: "word", text: "git\npush origin main", phrase: "main", want: true},
		{name: "inside remaining", text: "the remaining work", phrase: "main", want: false},
		{name: "inside domain", text: "domain", phrase: "main", want: false},
		{name: "case", text: "Push origin MAIN", phrase: "main", want: true},
		{name: "phrase", text: "I am Deleting Data now", phrase: "deleting data", want: true},
		{name: "phrase prefix", text: "deleting database", phrase: "deleting data", want: false},
		{name: "empty", text: "push main", phrase: "  ", want: false},
		{name: "punctuation", text: `push {"branch":"main"}`, phrase: "main", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := containsPhrase(tc.text, tc.phrase); got != tc.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}

func TestCustomMatcher(t *testing.T) {
	raw := []byte(`[{"kind":"push_protected","label":""},{"kind":"custom","label":"delete the database"},{"kind":"custom","label":""}]`)
	custom := customMatchesText(raw, "Please delete the database tonight")
	if len(custom) != 1 || custom[0].Label != "delete the database" {
		t.Fatalf("custom=%+v", custom)
	}
	if got := customMatchesText(raw, "delete the datab"); len(got) != 0 {
		t.Fatalf("partial custom %+v", got)
	}
	// Push rules are enforced by the proxy, so tool text never opens a card.
	if got := customMatchesText(raw, "git push origin main"); len(got) != 0 {
		t.Fatalf("push text matched %+v", got)
	}
}

func TestProtectedBranches(t *testing.T) {
	cases := []struct {
		name  string
		rules []string
		ref   string
		want  bool
	}{
		{name: "default main", rules: []string{`[{"kind":"push_protected"}]`}, ref: "refs/heads/main", want: true},
		{name: "default master", rules: []string{`[{"kind":"push_protected","label":"  "}]`}, ref: "refs/heads/master", want: true},
		{name: "default other", rules: []string{`[{"kind":"push_protected"}]`}, ref: "refs/heads/feature", want: false},
		{name: "label replaces default", rules: []string{`[{"kind":"push_protected","label":"release"}]`}, ref: "refs/heads/main", want: false},
		{name: "label", rules: []string{`[{"kind":"push_protected","label":"release"}]`}, ref: "refs/heads/release", want: true},
		{name: "comma list", rules: []string{`[{"kind":"push_protected","label":"main, develop"}]`}, ref: "refs/heads/develop", want: true},
		{name: "only commas", rules: []string{`[{"kind":"push_protected","label":" , "}]`}, ref: "refs/heads/main", want: true},
		{name: "full ref label", rules: []string{`[{"kind":"push_protected","label":"refs/heads/prod"}]`}, ref: "refs/heads/prod", want: true},
		{name: "case", rules: []string{`[{"kind":"push_protected"}]`}, ref: "refs/heads/Main", want: true},
		{name: "case in prefix", rules: []string{`[{"kind":"push_protected"}]`}, ref: "refs/HEADS/main", want: true},
		{name: "nested name", rules: []string{`[{"kind":"push_protected"}]`}, ref: "refs/heads/team/main", want: false},
		{name: "tag", rules: []string{`[{"kind":"push_protected"}]`}, ref: "refs/tags/main", want: false},
		{name: "agit review ref", rules: []string{`[{"kind":"push_protected"}]`}, ref: "refs/for/main", want: false},
		{name: "other kinds", rules: []string{`[{"kind":"custom","label":"main"},{"kind":"new_host"}]`}, ref: "refs/heads/main", want: false},
		{name: "no rules", rules: []string{`[]`}, ref: "refs/heads/main", want: false},
		{name: "invalid json", rules: []string{`{`}, ref: "refs/heads/main", want: false},
		{name: "union", rules: []string{`[]`, `{`, `[{"kind":"push_protected","label":"prod"}]`}, ref: "refs/heads/prod", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raws := make([][]byte, 0, len(tc.rules))
			for _, rule := range tc.rules {
				raws = append(raws, []byte(rule))
			}
			if _, got := protectedBranch(protectedBranches(raws...), tc.ref); got != tc.want {
				t.Fatalf("protected=%v", got)
			}
		})
	}
}

func TestPushCardContent(t *testing.T) {
	old := "1111111111111111111111111111111111111111"
	next := "2222222222222222222222222222222222222222"
	zero := "0000000000000000000000000000000000000000"
	for _, tc := range []struct {
		old, next, want string
	}{
		{old, next, "Protected push · main\ngitea.example.org/team/app · 1111111 → 2222222"},
		{zero, next, "Protected push · main\ngitea.example.org/team/app · new branch at 2222222"},
		{old, zero, "Protected push · main\ngitea.example.org/team/app · delete at 1111111"},
	} {
		card := Card{Kind: kindPushProtected, Branch: "main", Repository: "gitea.example.org/team/app", OldOID: tc.old, NewOID: tc.next}
		if got := cardContent(card); got != tc.want {
			t.Fatalf("content=%q want %q", got, tc.want)
		}
	}
}

func TestHostAllowed(t *testing.T) {
	if !hostAllowed("open", nil, "evil.example") {
		t.Fatal("open policy")
	}
	if !hostAllowed("allowlist", []string{"docs.example.com", "*.internal.test"}, "a.internal.test") {
		t.Fatal("wildcard")
	}
	if hostAllowed("allowlist", []string{"docs.example.com"}, "evil.example.com") {
		t.Fatal("unlisted host")
	}
	if host, ok := normalizeHost(" Evil.Example.COM "); !ok || host != "evil.example.com" {
		t.Fatalf("host=%q ok=%v", host, ok)
	}
	if _, ok := normalizeHost("user@evil.example.com"); ok {
		t.Fatal("userinfo")
	}
}
