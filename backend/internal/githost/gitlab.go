// SPDX-License-Identifier: AGPL-3.0-only

package githost

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type gitlab struct {
	api
	project string
}

type gitlabIssue struct {
	IID         int      `json:"iid"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	WebURL      string   `json:"web_url"`
	State       string   `json:"state"`
	Labels      []string `json:"labels"`
}

func (i gitlabIssue) issue() Issue {
	return Issue{Number: i.IID, Title: i.Title, Body: i.Description, URL: i.WebURL, Open: i.State == "opened", Labels: i.Labels}
}

func (g gitlab) Issue(ctx context.Context, number int) (Issue, error) {
	var out gitlabIssue
	_, err := g.call(ctx, http.MethodGet, fmt.Sprintf("%s/issues/%d", g.project, number), nil, &out)
	return out.issue(), err
}

func (g gitlab) OpenIssues(ctx context.Context, search string) ([]Issue, error) {
	q := url.Values{"state": {"opened"}, "per_page": {"50"}, "order_by": {"updated_at"}}
	if search = strings.TrimSpace(search); search != "" {
		q.Set("search", search)
	}
	var rows []gitlabIssue
	if _, err := g.call(ctx, http.MethodGet, g.project+"/issues?"+q.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	out := make([]Issue, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.issue())
	}
	return out, nil
}

func (g gitlab) MergeRequest(ctx context.Context, number int) (MergeRequest, error) {
	var mr struct {
		IID          int    `json:"iid"`
		WebURL       string `json:"web_url"`
		State        string `json:"state"`
		Draft        bool   `json:"draft"`
		HasConflicts bool   `json:"has_conflicts"`
		SourceBranch string `json:"source_branch"`
		TargetBranch string `json:"target_branch"`
		SHA          string `json:"sha"`
	}
	_, err := g.call(ctx, http.MethodGet, fmt.Sprintf("%s/merge_requests/%d", g.project, number), nil, &mr)
	return MergeRequest{
		Number: mr.IID, URL: mr.WebURL, Open: mr.State == "opened", Merged: mr.State == "merged", Draft: mr.Draft,
		Conflicts: mr.HasConflicts, SourceBranch: mr.SourceBranch, TargetBranch: mr.TargetBranch, HeadSHA: mr.SHA,
	}, err
}

func (g gitlab) Checks(ctx context.Context, sha string) (Checks, error) {
	var pipelines []struct {
		ID       int     `json:"id"`
		Status   string  `json:"status"`
		Coverage *string `json:"coverage"`
	}
	q := url.Values{"sha": {sha}, "per_page": {"1"}, "order_by": {"id"}, "sort": {"desc"}}
	if _, err := g.call(ctx, http.MethodGet, g.project+"/pipelines?"+q.Encode(), nil, &pipelines); err != nil {
		return Checks{}, err
	}
	if len(pipelines) == 0 {
		return Checks{}, nil
	}
	p := pipelines[0]
	out := Checks{Found: true, Finished: gitlabFinished(p.Status)}
	if p.Coverage != nil {
		if v, err := strconv.ParseFloat(*p.Coverage, 64); err == nil {
			out.Coverage = &v
		}
	}
	for page := 1; page <= maxPages; page++ {
		var jobs []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		}
		path := fmt.Sprintf("%s/pipelines/%d/jobs?per_page=100&page=%d", g.project, p.ID, page)
		if _, err := g.call(ctx, http.MethodGet, path, nil, &jobs); err != nil {
			return Checks{}, err
		}
		for _, j := range jobs {
			out.Checks = append(out.Checks, Check{Name: j.Name, State: gitlabState(j.Status)})
		}
		if len(jobs) < 100 {
			break
		}
	}
	return out, nil
}

func gitlabFinished(status string) bool {
	switch status {
	case "success", "failed", "canceled", "skipped":
		return true
	}
	return false
}

func gitlabState(status string) CheckState {
	switch status {
	case "success":
		return CheckSuccess
	case "failed", "canceled", "skipped":
		return CheckFailed
	}
	return CheckPending
}

func (g gitlab) Changes(ctx context.Context, number int) ([]Change, error) {
	var out []Change
	for page := 1; page <= maxPages; page++ {
		var diffs []struct {
			OldPath string `json:"old_path"`
			NewPath string `json:"new_path"`
			Diff    string `json:"diff"`
		}
		path := fmt.Sprintf("%s/merge_requests/%d/diffs?per_page=100&page=%d", g.project, number, page)
		if _, err := g.call(ctx, http.MethodGet, path, nil, &diffs); err != nil {
			return nil, err
		}
		for _, d := range diffs {
			add, del := diffStat(d.Diff)
			out = append(out, Change{Path: d.NewPath, OldPath: d.OldPath, Additions: add, Deletions: del})
		}
		if len(diffs) < 100 {
			return out, nil
		}
	}
	return nil, fmt.Errorf("%w: too many changed files", ErrRejected)
}

func (g gitlab) Merge(ctx context.Context, number int, sha string) error {
	body := map[string]any{"sha": sha, "should_remove_source_branch": true}
	_, err := g.call(ctx, http.MethodPut, fmt.Sprintf("%s/merge_requests/%d/merge", g.project, number), body, nil)
	return err
}

// LabeledIssues sorts by update time, because adding a label to an old issue
// counts as an update.
func (g gitlab) LabeledIssues(ctx context.Context, label string) ([]Issue, error) {
	q := url.Values{"state": {"opened"}, "per_page": {"50"}, "labels": {label}, "order_by": {"updated_at"}}
	var rows []gitlabIssue
	if _, err := g.call(ctx, http.MethodGet, g.project+"/issues?"+q.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	out := make([]Issue, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.issue())
	}
	return withLabel(out, label, sameLabel), nil
}
