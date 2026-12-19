// SPDX-License-Identifier: AGPL-3.0-only

// Package githost reads issues, merge requests and checks from a Git host and
// merges for build runs (ADR-0070). bot.Box calls the host with a workspace
// secret of its own. Bots never get this token.
package githost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/netguard"
)

// Provider names a kind of Git host.
type Provider string

// The supported providers.
const (
	GitLab Provider = "gitlab"
	GitHub Provider = "github"
	Gitea  Provider = "gitea"
)

var (
	// ErrUnavailable is a network, rate limit or server error. A run tries
	// again later and counts no failed attempt.
	ErrUnavailable = errors.New("git host unavailable")
	// ErrNotFound covers missing issues, merge requests and repositories.
	ErrNotFound = errors.New("not found on the git host")
	// ErrUnauthorized means the token is missing, wrong or lacks a scope.
	ErrUnauthorized = errors.New("the git host rejected the token")
	// ErrConflict means the merge request moved or cannot be merged now.
	ErrConflict = errors.New("the merge request cannot be merged in this state")
	// ErrRejected is any other refusal of the host.
	ErrRejected = errors.New("the git host rejected the request")
)

// Issue is an open or closed issue of the repository.
type Issue struct {
	Number int
	Title  string
	Body   string
	URL    string
	Open   bool
	Labels []string
}

// MergeRequest is a merge request or pull request.
type MergeRequest struct {
	Number       int
	URL          string
	Open         bool
	Merged       bool
	Draft        bool
	Conflicts    bool
	SourceBranch string
	TargetBranch string
	HeadSHA      string
}

// CheckState is the state of one CI job or check.
type CheckState string

// The check states that gates distinguish.
const (
	CheckPending CheckState = "pending"
	CheckSuccess CheckState = "success"
	CheckFailed  CheckState = "failed"
)

// Check is one CI job, check run or commit status.
type Check struct {
	Name  string
	State CheckState
}

// Checks are the CI results of one commit. Finished is true when no check can
// change any more. Coverage is nil when the host reports none.
type Checks struct {
	Found    bool
	Finished bool
	Checks   []Check
	Coverage *float64
}

// Change is one changed file of a merge request.
type Change struct {
	Path      string
	OldPath   string
	Additions int
	Deletions int
}

// Host is one repository on a Git host.
type Host interface {
	Issue(ctx context.Context, number int) (Issue, error)
	OpenIssues(ctx context.Context, search string) ([]Issue, error)
	// LabeledIssues lists up to 50 open issues that carry exactly this label.
	LabeledIssues(ctx context.Context, label string) ([]Issue, error)
	MergeRequest(ctx context.Context, number int) (MergeRequest, error)
	Checks(ctx context.Context, sha string) (Checks, error)
	Changes(ctx context.Context, number int) ([]Change, error)
	// Merge merges only when the head is still sha, so an approval can never
	// merge a commit that nobody approved.
	Merge(ctx context.Context, number int, sha string) error
}

// Repository names a repository on a host.
type Repository struct {
	Provider Provider
	// Origin is the web origin, such as https://gitlab.com:443.
	Origin string
	// Path is the repository path, such as odoo/addons.
	Path string
}

// APIHost returns the host name that receives API calls. A secret for the
// host must be scoped to this name.
func (r Repository) APIHost() (string, error) {
	u, err := url.Parse(r.Origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || (u.Port() != "" && u.Port() != "443") {
		return "", fmt.Errorf("%w: invalid origin", ErrRejected)
	}
	if r.Provider == GitHub {
		if u.Hostname() != "github.com" {
			return "", fmt.Errorf("%w: only github.com is supported", ErrRejected)
		}
		return "api.github.com", nil
	}
	return u.Hostname(), nil
}

// New returns the host for a repository. client must refuse private
// addresses in production; tests pass their own.
func New(repo Repository, token string, client *http.Client) (Host, error) {
	host, err := repo.APIHost()
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, ErrUnauthorized
	}
	c := api{client: client, base: "https://" + host, token: token}
	switch repo.Provider {
	case GitLab:
		c.base += "/api/v4"
		c.auth = func(r *http.Request) { r.Header.Set("PRIVATE-TOKEN", token) }
		return gitlab{api: c, project: "/projects/" + url.PathEscape(repo.Path)}, nil
	case GitHub:
		c.auth = func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Accept", "application/vnd.github+json")
			r.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		}
		return github{api: c, repo: "/repos/" + repo.Path}, nil
	case Gitea:
		c.base += "/api/v1"
		c.auth = func(r *http.Request) { r.Header.Set("Authorization", "token "+token) }
		return gitea{api: c, repo: "/repos/" + repo.Path}, nil
	}
	return nil, fmt.Errorf("%w: unknown provider", ErrRejected)
}

// WithBase points a host at another API base URL. Tests use it with an
// httptest server.
func WithBase(h Host, base string) Host {
	switch v := h.(type) {
	case gitlab:
		v.base = base
		return v
	case github:
		v.base = base
		return v
	case gitea:
		v.base = base
		return v
	}
	return h
}

// PublicClient dials public addresses on port 443 only, so a registered
// origin cannot reach bot.Box infrastructure (ADR-0019).
func PublicClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return netguard.DialPublic(ctx, net.DefaultResolver, dialer.DialContext, network, addr)
		},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConnsPerHost:   4,
	}
	return &http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: noRedirect}
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

const maxBody = 4 << 20

type api struct {
	client *http.Client
	base   string
	token  string
	auth   func(*http.Request)
}

// call sends one request and decodes a JSON answer into out. Errors never
// carry the token or the response body.
func (a api) call(ctx context.Context, method, path string, body, out any) (http.Header, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, reader)
	if err != nil {
		return nil, fmt.Errorf("%w: build request", ErrRejected)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "botbox-build-lines")
	a.auth(req)
	client := a.client
	if client == nil {
		client = PublicClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %s %s", ErrUnavailable, method, redactPath(path))
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read answer", ErrUnavailable)
	}
	if err := statusError(resp.StatusCode); err != nil {
		return nil, fmt.Errorf("%w: %s %s answered %d", err, method, redactPath(path), resp.StatusCode)
	}
	if len(data) > maxBody {
		return nil, fmt.Errorf("%w: answer too large", ErrRejected)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, fmt.Errorf("%w: unexpected answer", ErrUnavailable)
		}
	}
	return resp.Header, nil
}

func statusError(code int) error {
	switch {
	case code >= 200 && code < 300:
		return nil
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return ErrUnauthorized
	case code == http.StatusNotFound:
		return ErrNotFound
	case code == http.StatusConflict || code == http.StatusMethodNotAllowed || code == http.StatusNotAcceptable || code == http.StatusUnprocessableEntity:
		return ErrConflict
	case code == http.StatusTooManyRequests || code >= 500 || code == http.StatusRequestTimeout:
		return ErrUnavailable
	}
	return ErrRejected
}

func redactPath(path string) string {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		return path[:i]
	}
	return path
}

// diffStat counts added and removed lines of a unified diff hunk.
func diffStat(diff string) (add, del int) {
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "+"):
			add++
		case strings.HasPrefix(line, "-"):
			del++
		}
	}
	return add, del
}

const maxPages = 10

// withLabel keeps the open issues that really carry the label. The filter of
// the Git host is not enough: GitLab reads "Any" and "None" as wildcards, and
// Gitea ignores a label it does not know and then returns every open issue.
func withLabel(issues []Issue, label string, same func(a, b string) bool) []Issue {
	out := make([]Issue, 0, len(issues))
	for _, i := range issues {
		if i.Open && slices.ContainsFunc(i.Labels, func(l string) bool { return same(l, label) }) {
			out = append(out, i)
		}
	}
	return out
}

func sameLabel(a, b string) bool { return a == b }
