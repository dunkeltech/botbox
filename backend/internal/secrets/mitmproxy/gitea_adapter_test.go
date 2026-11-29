// SPDX-License-Identifier: AGPL-3.0-only

package mitmproxy

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

type giteaTestPublicResolver struct{}

func (giteaTestPublicResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}

func TestGiteaAdapterRequiresAndBindsExplicitOrigin(t *testing.T) {
	for _, id := range []string{"gitea_api", "gitea_git"} {
		if _, err := ResolveAdapter(id, ""); err == nil {
			t.Fatalf("%s accepted empty origin", id)
		}
		for _, rawOrigin := range []string{"https://gitea.example.org", "https://gitea.com"} {
			adapter, err := ResolveAdapter(id, rawOrigin)
			if err != nil {
				t.Fatalf("%s(%s): %v", id, rawOrigin, err)
			}
			if adapter.Port != "443" {
				t.Fatalf("unexpected port: %+v", adapter)
			}
			path, method := "/api/v1/repos/team/repo/issues", http.MethodGet
			if id == "gitea_git" {
				path = "/team/repo.git/info/refs"
			}
			if !adapter.MatchesRequest(adapter.Host, "443", method, path) {
				t.Fatalf("%s rejected valid route %s", id, path)
			}
			if adapter.MatchesRequest("other.example.org", "443", method, path) {
				t.Fatalf("%s allowed cross-instance host", id)
			}
			if adapter.MatchesRequest(adapter.Host, "443", http.MethodGet, "/api/v1evil/user") {
				t.Fatalf("%s accepted invalid API prefix", id)
			}
		}
	}
	for _, origin := range []string{
		"http://gitea.example.org",
		"https://127.0.0.1",
		"https://gitea.example.org:3000",
		"https://gitea.example.org/gitea",
		"https://gitea.example.org?x=1",
		"https://user:pw@gitea.example.org",
	} {
		if _, err := ResolveAdapter("gitea_api", origin); err == nil {
			t.Fatalf("unsafe origin accepted: %s", origin)
		}
	}
}

func TestGiteaAdapterEncodedPaths(t *testing.T) {
	adapter, err := ResolveAdapter("gitea_api", "https://gitea.example.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		path  string
		valid bool
	}{
		{"/api/v1/repos/team/repo/pulls", true},
		{"/api/v1/%2e%2e/%2e%2e/admin", false},
		{"/api/v1/%252e%252e/%252e%252e/admin", false},
		{"/api/v1evil/user", false},
		{"/api/v4/user", false},
	} {
		if adapter.MatchesEscapedRequest(adapter.Host, "443", http.MethodGet, tt.path) != tt.valid {
			t.Fatalf("wrong path decision for %s", tt.path)
		}
	}
}

func TestGiteaGitAdapterMatchesOnlySmartHTTPRoutes(t *testing.T) {
	adapter, err := ResolveAdapter("gitea_git", "https://gitea.example.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, "/team/repo.git/info/refs", true},
		{http.MethodPost, "/team/repo.git/git-upload-pack", true},
		{http.MethodPost, "/team/repo.git/git-receive-pack", true},
		{http.MethodGet, "/team/repo.git/git-upload-pack", false},
		{http.MethodPost, "/team/repo.git/info/refs", false},
		{http.MethodGet, "/team/.git/info/refs", false},
		{http.MethodGet, "/team/nested/repo.git/info/refs", false},
		{http.MethodGet, "/api/v1/repos/team/repo/contents/fixture.git/info/refs", false},
		{http.MethodGet, "/team/nested%2Frepo.git/info/refs", false},
	} {
		if got := adapter.MatchesEscapedRequest(adapter.Host, "443", tt.method, tt.path); got != tt.want {
			t.Errorf("%s %s: matched=%v, want %v", tt.method, tt.path, got, tt.want)
		}
	}
}

func TestGiteaAuthFormattingAndScrubbing(t *testing.T) {
	const token = "gitea-pat-secret-value-12345"
	apiAd, err := ResolveAdapter("gitea_api", "https://gitea.example.org")
	if err != nil {
		t.Fatal(err)
	}
	if apiAd.Scheme != SchemeToken || apiAd.HeaderName != "Authorization" || apiAd.DefaultEnvName != "GITEA_TOKEN" {
		t.Fatalf("unexpected gitea_api adapter: %+v", apiAd)
	}

	// Verify token scheme formatting and fallback Basic formatting for gitea_git.
	apiRule := SecretRule{AdapterID: "gitea_api", HeaderName: "Authorization", Scheme: SchemeToken, Value: token}
	hdrName, hdrVal := formatSecretHeader(apiRule)
	if hdrName != "Authorization" || hdrVal != "token "+token {
		t.Fatalf("unexpected gitea_api header: %s: %s", hdrName, hdrVal)
	}
	gitFallback := SecretRule{AdapterID: "gitea_git", HeaderName: "Authorization", Scheme: SchemeBasic, Value: token}
	_, gitHdr := formatSecretHeader(gitFallback)
	wantFallback := "Basic " + base64.StdEncoding.EncodeToString([]byte(token+":x-oauth-basic"))
	if gitHdr != wantFallback {
		t.Fatalf("unexpected gitea_git fallback header: %q want %q", gitHdr, wantFallback)
	}
	gitNamed := SecretRule{AdapterID: "gitea_git", HeaderName: "Authorization", Scheme: SchemeBasic, Username: "alice", Value: token}
	_, gitNamedHdr := formatSecretHeader(gitNamed)
	wantNamed := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:"+token))
	if gitNamedHdr != wantNamed {
		t.Fatalf("unexpected gitea_git named header: %q want %q", gitNamedHdr, wantNamed)
	}

	// Verify proxy injects Authorization: token and scrubs echoes end-to-end.
	ca, err := NewBotCA("gitea-upstream")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.LeafCertificate("gitea.example.org")
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"echo": token, "auth": r.Header.Get("Authorization")})
	}))
	upstream.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*cert}}
	upstream.StartTLS()
	defer upstream.Close()

	botCA, err := NewBotCA("gitea-bot")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{
		CA:              botCA,
		UpstreamRootCAs: ca.CertPool(),
		PublicResolver:  giteaTestPublicResolver{},
		Policy:          PolicyAllowlist,
		AllowedHosts:    map[string]bool{"gitea.example.org": true},
		Rules: []SecretRule{{
			ID:          "r1",
			Scope:       "lease",
			Name:        "gitea-api",
			AdapterID:   "gitea_api",
			DomainMatch: "gitea.example.org",
			Port:        "443",
			HeaderName:  "Authorization",
			Scheme:      SchemeToken,
			Value:       token,
		}},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(upstream.URL, "https://"))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	proxySrv := httptest.NewServer(handler)
	defer proxySrv.Close()
	proxyURL, _ := url.Parse(proxySrv.URL)
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: botCA.CertPool()},
		},
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://gitea.example.org/api/v1/user", nil)
	req.Header.Set("Authorization", "token botbox-placeholder-123456")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), token) {
		t.Fatalf("secret leaked in response body: %s", body)
	}
}
