// SPDX-License-Identifier: AGPL-3.0-only

package mitmproxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// MergeGate reports whether this bot must not merge on a Git host. Bots of a
// build line never merge; bot.Box merges after the gates (ADR-0070). An error
// blocks the request.
type MergeGate func(context.Context) (bool, error)

// maxGraphQLInspect bounds how much of a GraphQL body the proxy reads. A larger
// body is refused while merges are blocked, because it cannot be checked.
const maxGraphQLInspect = 1 << 20

// mergePath matches the REST merge endpoints of GitLab, GitHub and Gitea.
var mergePath = regexp.MustCompile(`(?i)/(merge_requests|pulls)/\d+/(merge|merge_when_pipeline_succeeds)/?$`)

// graphQLMerges are mutation names that merge or schedule a merge.
var graphQLMerges = []string{"mergerequestaccept", "mergerequestsetautomerge", "mergepullrequest", "enablepullrequestautomerge", "enqueuepullrequest"}

func isMergeCall(r *http.Request) bool {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		return false
	}
	return mergePath.MatchString(cleanRequestPath(r.URL.Path))
}

func isGraphQL(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasSuffix(strings.ToLower(strings.TrimSuffix(cleanRequestPath(r.URL.Path), "/")), "/graphql")
}

// gateMerge refuses merge calls when the gate says so. It returns the body to
// forward, or false after it has answered the client itself.
func (h *Handler) gateMerge(w http.ResponseWriter, r *http.Request) (io.ReadCloser, bool) {
	rest, graph := isMergeCall(r), isGraphQL(r)
	if !rest && !graph {
		return r.Body, true
	}
	blocked, err := h.cfg.MergeGate(r.Context())
	if err != nil {
		http.Error(w, "merge check unavailable", http.StatusServiceUnavailable)
		return nil, false
	}
	if !blocked {
		return r.Body, true
	}
	refuse := func() (io.ReadCloser, bool) {
		http.Error(w, "bot.Box merges the merge requests of a build line. Bots in a build line cannot merge.", http.StatusForbidden)
		return nil, false
	}
	if rest {
		return refuse()
	}
	var body []byte
	if r.Body != nil {
		body, err = io.ReadAll(io.LimitReader(r.Body, maxGraphQLInspect+1))
		if err != nil {
			http.Error(w, "unreadable request body", http.StatusBadRequest)
			return nil, false
		}
	}
	if len(body) > maxGraphQLInspect {
		return refuse()
	}
	lower := strings.ToLower(string(body))
	for _, name := range graphQLMerges {
		if strings.Contains(lower, name) {
			return refuse()
		}
	}
	return io.NopCloser(bytes.NewReader(body)), true
}
