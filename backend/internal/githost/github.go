// SPDX-License-Identifier: AGPL-3.0-only

package githost

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type github struct {
	api
	repo string
}

type githubIssue struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	State       string `json:"state"`
	PullRequest *struct {
		URL string `json:"url"`
	} `json:"pull_request"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (i githubIssue) issue() Issue {
	out := Issue{Number: i.Number, Title: i.Title, Body: i.Body, URL: i.HTMLURL, Open: i.State == "open"}
	for _, l := range i.Labels {
		out.Labels = append(out.Labels, l.Name)
	}
	return out
}

func (g github) Issue(ctx context.Context, number int) (Issue, error) {
	var out githubIssue
	if _, err := g.call(ctx, http.MethodGet, fmt.Sprintf("%s/issues/%d", g.repo, number), nil, &out); err != nil {
		return Issue{}, err
	}
	// GitHub lists pull requests as issues too.
	if out.PullRequest != nil {
		return Issue{}, ErrNotFound
	}
	return out.issue(), nil
}

func (g github) OpenIssues(ctx context.Context, search string) ([]Issue, error) {
	var rows []githubIssue
	q := url.Values{"state": {"open"}, "per_page": {"100"}, "sort": {"updated"}}
	if _, err := g.call(ctx, http.MethodGet, g.repo+"/issues?"+q.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	search = strings.ToLower(strings.TrimSpace(search))
	out := make([]Issue, 0, len(rows))
	for _, r := range rows {
		if r.PullRequest != nil {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(fmt.Sprintf("%d %s", r.Number, r.Title)), search) {
			continue
		}
		out = append(out, r.issue())
		if len(out) == 50 {
			break
		}
	}
	return out, nil
}

func (g github) MergeRequest(ctx context.Context, number int) (MergeRequest, error) {
	var pr struct {
		Number    int    `json:"number"`
		HTMLURL   string `json:"html_url"`
		State     string `json:"state"`
		Merged    bool   `json:"merged"`
		Draft     bool   `json:"draft"`
		Mergeable *bool  `json:"mergeable"`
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
		// GitHub computes mergeability later; unknown is not a conflict.
		Conflicts:    pr.Mergeable != nil && !*pr.Mergeable,
		SourceBranch: pr.Head.Ref, TargetBranch: pr.Base.Ref, HeadSHA: pr.Head.SHA,
	}, err
}

func (g github) Checks(ctx context.Context, sha string) (Checks, error) {
	out := Checks{Finished: true}
	for page := 1; page <= maxPages; page++ {
		var runs struct {
			Total int `json:"total_count"`
			Runs  []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			} `json:"check_runs"`
		}
		path := fmt.Sprintf("%s/commits/%s/check-runs?per_page=100&page=%d", g.repo, url.PathEscape(sha), page)
		if _, err := g.call(ctx, http.MethodGet, path, nil, &runs); err != nil {
			return Checks{}, err
		}
		for _, r := range runs.Runs {
			state := CheckPending
			if r.Status == "completed" {
				state = CheckFailed
				if r.Conclusion == "success" || r.Conclusion == "neutral" || r.Conclusion == "skipped" {
					state = CheckSuccess
				}
			}
			out.Finished = out.Finished && state != CheckPending
			out.Checks = append(out.Checks, Check{Name: r.Name, State: state})
		}
		if len(runs.Runs) < 100 {
			break
		}
	}
	out.Found = len(out.Checks) > 0
	out.Finished = out.Found && out.Finished
	return out, nil
}

func (g github) Changes(ctx context.Context, number int) ([]Change, error) {
	var out []Change
	for page := 1; page <= maxPages; page++ {
		var files []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
			Additions        int    `json:"additions"`
			Deletions        int    `json:"deletions"`
		}
		path := fmt.Sprintf("%s/pulls/%d/files?per_page=100&page=%d", g.repo, number, page)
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
		if len(files) < 100 {
			return out, nil
		}
	}
	return nil, fmt.Errorf("%w: too many changed files", ErrRejected)
}

func (g github) Merge(ctx context.Context, number int, sha string) error {
	body := map[string]any{"sha": sha, "merge_method": "merge"}
	_, err := g.call(ctx, http.MethodPut, fmt.Sprintf("%s/pulls/%d/merge", g.repo, number), body, nil)
	return err
}

// LabeledIssues compares without case, because GitHub treats "Bot" and "bot"
// as one label.
func (g github) LabeledIssues(ctx context.Context, label string) ([]Issue, error) {
	var rows []githubIssue
	q := url.Values{"state": {"open"}, "per_page": {"50"}, "labels": {label}, "sort": {"updated"}}
	if _, err := g.call(ctx, http.MethodGet, g.repo+"/issues?"+q.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	out := make([]Issue, 0, len(rows))
	for _, r := range rows {
		if r.PullRequest == nil {
			out = append(out, r.issue())
		}
	}
	return withLabel(out, label, strings.EqualFold), nil
}
