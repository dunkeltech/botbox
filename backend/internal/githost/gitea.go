// SPDX-License-Identifier: AGPL-3.0-only

package githost

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type gitea struct {
	api
	repo string
}

type giteaIssue struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	Labels  []struct {
		Name string `json:"name"`
	} `json:"labels"`
	PullRequest *struct {
		Merged bool `json:"merged"`
	} `json:"pull_request"`
}

func (i giteaIssue) issue() Issue {
	out := Issue{Number: i.Number, Title: i.Title, Body: i.Body, URL: i.HTMLURL, Open: i.State == "open"}
	for _, l := range i.Labels {
		out.Labels = append(out.Labels, l.Name)
	}
	return out
}

func (g gitea) Issue(ctx context.Context, number int) (Issue, error) {
	var out giteaIssue
	if _, err := g.call(ctx, http.MethodGet, fmt.Sprintf("%s/issues/%d", g.repo, number), nil, &out); err != nil {
		return Issue{}, err
	}
	if out.PullRequest != nil {
		return Issue{}, ErrNotFound
	}
	return out.issue(), nil
}

func (g gitea) OpenIssues(ctx context.Context, search string) ([]Issue, error) {
	q := url.Values{"state": {"open"}, "type": {"issues"}, "limit": {"50"}}
	if search = strings.TrimSpace(search); search != "" {
		q.Set("q", search)
	}
	var rows []giteaIssue
	if _, err := g.call(ctx, http.MethodGet, g.repo+"/issues?"+q.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	out := make([]Issue, 0, len(rows))
	for _, r := range rows {
		if r.PullRequest == nil {
			out = append(out, r.issue())
		}
	}
	return out, nil
}

func (g gitea) MergeRequest(ctx context.Context, number int) (MergeRequest, error) {
	var pr struct {
		Number    int    `json:"number"`
		HTMLURL   string `json:"html_url"`
		State     string `json:"state"`
		Merged    bool   `json:"merged"`
		Draft     bool   `json:"draft"`
		Mergeable bool   `json:"mergeable"`
		Head      struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	_, err := g.call(ctx, http.MethodGet, fmt.Sprintf("%s/pulls/%d", g.repo, number), nil, &pr)
	return MergeRequest{
		Number: pr.Number, URL: pr.HTMLURL, Open: pr.State == "open" && !pr.Merged, Merged: pr.Merged, Draft: pr.Draft,
		Conflicts: pr.State == "open" && !pr.Mergeable, SourceBranch: pr.Head.Ref, TargetBranch: pr.Base.Ref, HeadSHA: pr.Head.SHA,
	}, err
}

func (g gitea) Checks(ctx context.Context, sha string) (Checks, error) {
	var statuses []struct {
		Context string `json:"context"`
		Status  string `json:"status"`
	}
	if _, err := g.call(ctx, http.MethodGet, fmt.Sprintf("%s/commits/%s/statuses?limit=100", g.repo, url.PathEscape(sha)), nil, &statuses); err != nil {
		return Checks{}, err
	}
	// Gitea lists every status update, newest first. The first entry of a
	// context is its current state.
	seen := map[string]bool{}
	out := Checks{Finished: true}
	for _, s := range statuses {
		if seen[s.Context] {
			continue
		}
		seen[s.Context] = true
		state := CheckPending
		switch s.Status {
		case "success":
			state = CheckSuccess
		case "failure", "error":
			state = CheckFailed
		}
		out.Finished = out.Finished && state != CheckPending
		out.Checks = append(out.Checks, Check{Name: s.Context, State: state})
	}
	out.Found = len(out.Checks) > 0
	out.Finished = out.Found && out.Finished
	return out, nil
}

func (g gitea) Changes(ctx context.Context, number int) ([]Change, error) {
	var out []Change
	for page := 1; page <= maxPages; page++ {
		var files []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
			Additions        int    `json:"additions"`
			Deletions        int    `json:"deletions"`
		}
		path := fmt.Sprintf("%s/pulls/%d/files?limit=50&page=%d", g.repo, number, page)
		if _, err := g.call(ctx, http.MethodGet, path, nil, &files); err != nil {
			return nil, err
		}
		for _, f := range files {
			old := f.PreviousFilename
			if old == "" {
				old = f.Filename
			}
			out = append(out, Change{Path: f.Filename, OldPath: old, Additions: f.Additions, Deletions: f.Deletions})
		}
		if len(files) < 50 {
			return out, nil
		}
	}
	return nil, fmt.Errorf("%w: too many changed files", ErrRejected)
}

func (g gitea) Merge(ctx context.Context, number int, sha string) error {
	body := map[string]any{"Do": "merge", "head_commit_id": sha, "delete_branch_after_merge": true}
	_, err := g.call(ctx, http.MethodPost, fmt.Sprintf("%s/pulls/%d/merge", g.repo, number), body, nil)
	return err
}

func (g gitea) LabeledIssues(ctx context.Context, label string) ([]Issue, error) {
	q := url.Values{"state": {"open"}, "type": {"issues"}, "limit": {"50"}, "labels": {label}}
	var rows []giteaIssue
	if _, err := g.call(ctx, http.MethodGet, g.repo+"/issues?"+q.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	out := make([]Issue, 0, len(rows))
	for _, r := range rows {
		if r.PullRequest == nil {
			out = append(out, r.issue())
		}
	}
	return withLabel(out, label, sameLabel), nil
}
