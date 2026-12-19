// SPDX-License-Identifier: AGPL-3.0-only

package githost_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/githost"
)

const token = "tok-123456"

// server answers by path. It checks the auth header of the provider.
func server(t *testing.T, header, value string, routes map[string]any) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		if r.Header.Get(header) != value {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		key := r.Method + " " + r.URL.EscapedPath()
		answer, ok := routes[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if code, isCode := answer.(int); isCode {
			w.WriteHeader(code)
			return
		}
		if fn, isFn := answer.(func(*http.Request) any); isFn {
			answer = fn(r)
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func open(t *testing.T, p githost.Provider, origin, base string) githost.Host {
	t.Helper()
	h, err := githost.New(githost.Repository{Provider: p, Origin: origin, Path: "odoo/addons"}, token, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	return githost.WithBase(h, base)
}

func TestGitLab(t *testing.T) {
	var mergeBody map[string]any
	srv, seen := server(t, "PRIVATE-TOKEN", token, map[string]any{
		"GET /projects/odoo%2Faddons/issues/482": map[string]any{"iid": 482, "title": "Export", "description": "Body", "web_url": "u", "state": "opened", "labels": []string{"bot"}},
		"GET /projects/odoo%2Faddons/issues":     []map[string]any{{"iid": 1, "title": "A", "state": "opened"}},
		"GET /projects/odoo%2Faddons/merge_requests/7": map[string]any{"iid": 7, "state": "opened", "draft": false, "has_conflicts": true,
			"source_branch": "b", "target_branch": "main", "sha": "abc", "web_url": "mr"},
		"GET /projects/odoo%2Faddons/pipelines":              []map[string]any{{"id": 9, "status": "running", "coverage": "81.5"}},
		"GET /projects/odoo%2Faddons/pipelines/9/jobs":       []map[string]any{{"name": "test", "status": "success"}, {"name": "lint", "status": "pending"}, {"name": "e2e", "status": "failed"}},
		"GET /projects/odoo%2Faddons/merge_requests/7/diffs": []map[string]any{{"old_path": "a.py", "new_path": "a.py", "diff": "@@ -1 +1,2 @@\n-x\n+y\n+z\n"}},
		"PUT /projects/odoo%2Faddons/merge_requests/7/merge": func(r *http.Request) any {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &mergeBody)
			return map[string]any{}
		},
		"PUT /projects/odoo%2Faddons/merge_requests/8/merge": 409,
	})
	h := open(t, githost.GitLab, "https://gitlab.com:443", srv.URL)
	ctx := context.Background()
	issue, err := h.Issue(ctx, 482)
	if err != nil || issue.Title != "Export" || !issue.Open || issue.Body != "Body" || issue.Labels[0] != "bot" {
		t.Fatalf("issue = %+v %v", issue, err)
	}
	if list, err := h.OpenIssues(ctx, " csv "); err != nil || len(list) != 1 {
		t.Fatalf("open issues = %+v %v", list, err)
	}
	if !strings.Contains(strings.Join(*seen, " "), "search=csv") {
		t.Errorf("search not sent: %v", *seen)
	}
	mr, err := h.MergeRequest(ctx, 7)
	if err != nil || !mr.Open || !mr.Conflicts || mr.HeadSHA != "abc" || mr.SourceBranch != "b" {
		t.Fatalf("merge request = %+v %v", mr, err)
	}
	checks, err := h.Checks(ctx, "abc")
	if err != nil || !checks.Found || checks.Finished || len(checks.Checks) != 3 || *checks.Coverage != 81.5 {
		t.Fatalf("checks = %+v %v", checks, err)
	}
	if checks.Checks[1].State != githost.CheckPending || checks.Checks[2].State != githost.CheckFailed {
		t.Errorf("job states = %+v", checks.Checks)
	}
	changes, err := h.Changes(ctx, 7)
	if err != nil || len(changes) != 1 || changes[0].Additions != 2 || changes[0].Deletions != 1 {
		t.Fatalf("changes = %+v %v", changes, err)
	}
	if err := h.Merge(ctx, 7, "abc"); err != nil || mergeBody["sha"] != "abc" {
		t.Fatalf("merge = %v, body %v", err, mergeBody)
	}
	if err := h.Merge(ctx, 8, "abc"); !errors.Is(err, githost.ErrConflict) {
		t.Errorf("merge of a moved MR = %v", err)
	}
	if _, err := h.Issue(ctx, 1); !errors.Is(err, githost.ErrNotFound) {
		t.Errorf("missing issue = %v", err)
	}
}

func TestGitHub(t *testing.T) {
	srv, _ := server(t, "Authorization", "Bearer "+token, map[string]any{
		"GET /repos/odoo/addons/issues/5":               map[string]any{"number": 5, "title": "PR", "state": "open", "pull_request": map[string]any{"url": "x"}},
		"GET /repos/odoo/addons/issues/6":               map[string]any{"number": 6, "title": "Issue", "state": "open", "labels": []map[string]string{{"name": "bug"}}},
		"GET /repos/odoo/addons/issues":                 []map[string]any{{"number": 5, "title": "PR", "pull_request": map[string]any{"url": "x"}}, {"number": 6, "title": "Export CSV"}, {"number": 7, "title": "Other"}},
		"GET /repos/odoo/addons/pulls/7":                map[string]any{"number": 7, "state": "open", "merged": false, "mergeable": nil, "head": map[string]any{"ref": "b", "sha": "abc"}, "base": map[string]any{"ref": "main"}},
		"GET /repos/odoo/addons/commits/abc/check-runs": map[string]any{"check_runs": []map[string]any{{"name": "test", "status": "completed", "conclusion": "success"}, {"name": "lint", "status": "completed", "conclusion": "failure"}}},
		"GET /repos/odoo/addons/pulls/7/files":          []map[string]any{{"filename": "new.go", "previous_filename": "old.go", "additions": 3, "deletions": 4}},
		"PUT /repos/odoo/addons/pulls/7/merge":          map[string]any{"merged": true},
		"PUT /repos/odoo/addons/pulls/8/merge":          405,
	})
	h := open(t, githost.GitHub, "https://github.com:443", srv.URL)
	ctx := context.Background()
	if _, err := h.Issue(ctx, 5); !errors.Is(err, githost.ErrNotFound) {
		t.Errorf("a pull request as issue = %v", err)
	}
	if issue, err := h.Issue(ctx, 6); err != nil || issue.Labels[0] != "bug" {
		t.Errorf("issue = %+v %v", issue, err)
	}
	if list, err := h.OpenIssues(ctx, "csv"); err != nil || len(list) != 1 || list[0].Number != 6 {
		t.Errorf("open issues = %+v %v", list, err)
	}
	mr, err := h.MergeRequest(ctx, 7)
	if err != nil || mr.Conflicts || !mr.Open || mr.HeadSHA != "abc" {
		t.Errorf("pull request = %+v %v", mr, err)
	}
	checks, err := h.Checks(ctx, "abc")
	if err != nil || !checks.Finished || checks.Checks[1].State != githost.CheckFailed || checks.Coverage != nil {
		t.Errorf("checks = %+v %v", checks, err)
	}
	if changes, err := h.Changes(ctx, 7); err != nil || changes[0].OldPath != "old.go" {
		t.Errorf("changes = %+v %v", changes, err)
	}
	if err := h.Merge(ctx, 7, "abc"); err != nil {
		t.Errorf("merge = %v", err)
	}
	if err := h.Merge(ctx, 8, "abc"); !errors.Is(err, githost.ErrConflict) {
		t.Errorf("not mergeable = %v", err)
	}
}

func TestGitea(t *testing.T) {
	srv, _ := server(t, "Authorization", "token "+token, map[string]any{
		"GET /repos/odoo/addons/issues/3": map[string]any{"number": 3, "title": "Bug", "state": "closed"},
		"GET /repos/odoo/addons/pulls/4":  map[string]any{"number": 4, "state": "open", "mergeable": false, "head": map[string]any{"ref": "b", "sha": "abc"}},
		"GET /repos/odoo/addons/commits/abc/statuses": []map[string]any{
			{"context": "ci/test", "status": "pending"}, {"context": "ci/test", "status": "failure"}, {"context": "ci/lint", "status": "success"},
		},
		"POST /repos/odoo/addons/pulls/4/merge": map[string]any{},
	})
	h := open(t, githost.Gitea, "https://git.example.org:443", srv.URL)
	ctx := context.Background()
	if issue, err := h.Issue(ctx, 3); err != nil || issue.Open {
		t.Errorf("closed issue = %+v %v", issue, err)
	}
	if mr, err := h.MergeRequest(ctx, 4); err != nil || !mr.Conflicts {
		t.Errorf("unmergeable pull = %+v %v", mr, err)
	}
	checks, err := h.Checks(ctx, "abc")
	if err != nil || checks.Finished || len(checks.Checks) != 2 || checks.Checks[0].State != githost.CheckPending {
		t.Errorf("newest status per context = %+v %v", checks, err)
	}
	if err := h.Merge(ctx, 4, "abc"); err != nil {
		t.Errorf("merge = %v", err)
	}
}

func TestErrorsAndSafety(t *testing.T) {
	srv, _ := server(t, "PRIVATE-TOKEN", "other", map[string]any{})
	h := open(t, githost.GitLab, "https://gitlab.com:443", srv.URL)
	_, err := h.Issue(context.Background(), 1)
	if !errors.Is(err, githost.ErrUnauthorized) || strings.Contains(err.Error(), token) {
		t.Errorf("wrong token = %v", err)
	}
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer down.Close()
	if _, err := githost.WithBase(h, down.URL).Issue(context.Background(), 1); !errors.Is(err, githost.ErrUnavailable) {
		t.Errorf("502 = %v", err)
	}
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }))
	defer limited.Close()
	if _, err := githost.WithBase(h, limited.URL).Issue(context.Background(), 1); !errors.Is(err, githost.ErrUnavailable) {
		t.Errorf("429 = %v", err)
	}
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }))
	defer garbage.Close()
	if _, err := githost.WithBase(h, garbage.URL).Issue(context.Background(), 1); !errors.Is(err, githost.ErrUnavailable) {
		t.Errorf("not JSON = %v", err)
	}
	// The production client never dials private addresses, such as this
	// loopback test server.
	safe, err := githost.New(githost.Repository{Provider: githost.GitLab, Origin: "https://gitlab.com:443", Path: "a/b"}, token, githost.PublicClient())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := githost.WithBase(safe, srv.URL).Issue(context.Background(), 1); !errors.Is(err, githost.ErrUnavailable) {
		t.Errorf("loopback through the public client = %v", err)
	}
	for name, repo := range map[string]githost.Repository{
		"http origin":       {Provider: githost.GitLab, Origin: "http://gitlab.com", Path: "a/b"},
		"custom port":       {Provider: githost.GitLab, Origin: "https://gitlab.com:8443", Path: "a/b"},
		"GitHub Enterprise": {Provider: githost.GitHub, Origin: "https://git.corp:443", Path: "a/b"},
		"unknown provider":  {Provider: "svn", Origin: "https://x.org:443", Path: "a/b"},
	} {
		if _, err := githost.New(repo, token, nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := githost.New(githost.Repository{Provider: githost.GitLab, Origin: "https://gitlab.com:443", Path: "a/b"}, "", nil); !errors.Is(err, githost.ErrUnauthorized) {
		t.Errorf("empty token = %v", err)
	}
	if host, _ := (githost.Repository{Provider: githost.GitHub, Origin: "https://github.com:443"}).APIHost(); host != "api.github.com" {
		t.Errorf("GitHub API host = %q", host)
	}
}

// The filters of the Git hosts are not strict, so the adapters check the labels
// again. Otherwise a wildcard or an unknown label would start every issue.
func TestLabeledIssues(t *testing.T) {
	type names []map[string]string
	for name, tc := range map[string]struct {
		provider              githost.Provider
		origin, header, value string
		path                  string
		answer                any
		label                 string
		want                  []int
	}{
		"gitlab": {githost.GitLab, "https://gitlab.com:443", "PRIVATE-TOKEN", token, "/projects/odoo%2Faddons/issues", []map[string]any{
			{"iid": 1, "state": "opened", "labels": []string{"bot", "bug"}}, {"iid": 2, "state": "opened", "labels": []string{"Bot"}}, {"iid": 3, "state": "closed", "labels": []string{"bot"}},
		}, "bot", []int{1}},
		"gitlab wildcard": {githost.GitLab, "https://gitlab.com:443", "PRIVATE-TOKEN", token, "/projects/odoo%2Faddons/issues", []map[string]any{
			{"iid": 1, "state": "opened", "labels": []string{"bug"}},
		}, "Any", nil},
		"github": {githost.GitHub, "https://github.com:443", "Authorization", "Bearer " + token, "/repos/odoo/addons/issues", []map[string]any{
			{"number": 5, "state": "open", "labels": names{{"name": "bot"}}, "pull_request": map[string]any{"url": "x"}}, {"number": 6, "state": "open", "labels": names{{"name": "Bot"}}}, {"number": 7, "state": "open"},
		}, "bot", []int{6}},
		"gitea unknown label": {githost.Gitea, "https://git.example.org:443", "Authorization", "token " + token, "/repos/odoo/addons/issues", []map[string]any{
			{"number": 8, "state": "open"}, {"number": 9, "state": "open", "labels": names{{"name": "bug"}}},
		}, "bot", nil},
		"gitea": {githost.Gitea, "https://git.example.org:443", "Authorization", "token " + token, "/repos/odoo/addons/issues", []map[string]any{
			{"number": 8, "state": "open", "labels": names{{"name": "bot"}}}, {"number": 9, "state": "open", "labels": names{{"name": "bot"}}, "pull_request": map[string]any{"merged": false}},
		}, "bot", []int{8}},
	} {
		t.Run(name, func(t *testing.T) {
			srv, seen := server(t, tc.header, tc.value, map[string]any{"GET " + tc.path: tc.answer})
			list, err := open(t, tc.provider, tc.origin, srv.URL).LabeledIssues(context.Background(), tc.label)
			if err != nil {
				t.Fatal(err)
			}
			var got []int
			for _, i := range list {
				got = append(got, i.Number)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("issues = %v, want %v", got, tc.want)
			}
			if !strings.Contains((*seen)[0], "labels="+tc.label) {
				t.Errorf("label not sent: %v", *seen)
			}
		})
	}
	srv, _ := server(t, "PRIVATE-TOKEN", token, map[string]any{"GET /projects/odoo%2Faddons/issues": 503})
	if _, err := open(t, githost.GitLab, "https://gitlab.com:443", srv.URL).LabeledIssues(context.Background(), "bot"); !errors.Is(err, githost.ErrUnavailable) {
		t.Errorf("host down = %v", err)
	}
}
