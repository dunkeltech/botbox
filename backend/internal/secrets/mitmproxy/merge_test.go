// SPDX-License-Identifier: AGPL-3.0-only

package mitmproxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMergeGate(t *testing.T) {
	blocked := &Handler{cfg: Config{MergeGate: func(context.Context) (bool, error) { return true, nil }}}
	open := &Handler{cfg: Config{MergeGate: func(context.Context) (bool, error) { return false, nil }}}
	broken := &Handler{cfg: Config{MergeGate: func(context.Context) (bool, error) { return false, errors.New("db down") }}}
	for _, tc := range []struct {
		name, method, path, body string
		h                        *Handler
		want                     int
	}{
		{"GitLab merge", http.MethodPut, "/api/v4/projects/1/merge_requests/7/merge", "", blocked, http.StatusForbidden},
		{"GitLab auto merge", http.MethodPut, "/api/v4/projects/a%2Fb/merge_requests/7/merge_when_pipeline_succeeds", "", blocked, http.StatusForbidden},
		{"GitHub merge", http.MethodPut, "/repos/o/r/pulls/7/merge", "", blocked, http.StatusForbidden},
		{"Gitea merge", http.MethodPost, "/api/v1/repos/o/r/pulls/7/merge/", "", blocked, http.StatusForbidden},
		{"upper case path", http.MethodPut, "/REPOS/o/r/PULLS/7/MERGE", "", blocked, http.StatusForbidden},
		{"GraphQL merge", http.MethodPost, "/graphql", `{"query":"mutation { mergePullRequest(input:{}) { clientMutationId } }"}`, blocked, http.StatusForbidden},
		{"GitLab GraphQL", http.MethodPost, "/api/graphql", `{"query":"mutation{mergeRequestAccept(input:{}){errors}}"}`, blocked, http.StatusForbidden},
		{"huge GraphQL", http.MethodPost, "/graphql", strings.Repeat("x", maxGraphQLInspect+1), blocked, http.StatusForbidden},
		{"GraphQL read", http.MethodPost, "/graphql", `{"query":"{ viewer { login } }"}`, blocked, 0},
		{"merge state read", http.MethodGet, "/repos/o/r/pulls/7/merge", "", blocked, 0},
		{"open a pull request", http.MethodPost, "/repos/o/r/pulls", "", blocked, 0},
		{"bot outside a line", http.MethodPut, "/repos/o/r/pulls/7/merge", "", open, 0},
		{"gate error", http.MethodPut, "/repos/o/r/pulls/7/merge", "", broken, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "https://api.github.com"+tc.path, strings.NewReader(tc.body))
			w := httptest.NewRecorder()
			body, forward := tc.h.gateMerge(w, r)
			if tc.want == 0 {
				if !forward {
					t.Fatalf("refused with %d", w.Code)
				}
				got, _ := io.ReadAll(body)
				if string(got) != tc.body {
					t.Errorf("forwarded body = %q, want %q", got, tc.body)
				}
				return
			}
			if forward || w.Code != tc.want {
				t.Errorf("forward = %v, code %d, want %d", forward, w.Code, tc.want)
			}
		})
	}
}
