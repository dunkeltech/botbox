// SPDX-License-Identifier: AGPL-3.0-only

package mitmproxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	oidA   = "1111111111111111111111111111111111111111"
	oidB   = "2222222222222222222222222222222222222222"
	oidZ   = "0000000000000000000000000000000000000000"
	oid256 = "3333333333333333333333333333333333333333333333333333333333333333"
)

func pkt(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

func TestReadGitCommands(t *testing.T) {
	gz := func(s string) string {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		_, _ = w.Write([]byte(s))
		_ = w.Close()
		return b.String()
	}
	main := pkt(oidA+" "+oidB+" refs/heads/main\x00report-status side-band-64k agent=git/2") + "0000PACK"
	for _, tc := range []struct {
		name     string
		body     string
		encoding string
		want     []GitRefUpdate
		report   bool
		sideBand int
		bad      bool
	}{
		{name: "single", body: main, want: []GitRefUpdate{{"refs/heads/main", oidA, oidB}}, report: true, sideBand: gitPktMax},
		{name: "several with LF", body: pkt(oidA+" "+oidB+" refs/heads/main\x00report-status-v2 side-band\n") + pkt(oidZ+" "+oidB+" refs/heads/new\n") + pkt(oidA+" "+oidZ+" refs/heads/old") + "0000", want: []GitRefUpdate{{"refs/heads/main", oidA, oidB}, {"refs/heads/new", oidZ, oidB}, {"refs/heads/old", oidA, oidZ}}, report: true, sideBand: 1000},
		{name: "shallow first", body: pkt("shallow "+oidA) + pkt(oidA+" "+oidB+" refs/heads/main\x00") + "0000", want: []GitRefUpdate{{"refs/heads/main", oidA, oidB}}},
		{name: "no capabilities", body: pkt(oidA+" "+oidB+" refs/heads/main") + "0000", want: []GitRefUpdate{{"refs/heads/main", oidA, oidB}}},
		{name: "sha256", body: pkt(oid256+" "+oid256+" refs/heads/main\x00report-status") + "0000", want: []GitRefUpdate{{"refs/heads/main", oid256, oid256}}, report: true},
		{name: "upper hex", body: pkt(strings.ToUpper("abcdef1111111111111111111111111111111111")+" "+oidB+" refs/heads/main\x00") + "0000", want: []GitRefUpdate{{"refs/heads/main", "abcdef1111111111111111111111111111111111", oidB}}},
		{name: "probe", body: "0000"},
		{name: "gzip", body: gz(main), encoding: "gzip", want: []GitRefUpdate{{"refs/heads/main", oidA, oidB}}, report: true, sideBand: gitPktMax},
		{name: "bad gzip", body: main, encoding: "gzip", bad: true},
		{name: "unknown encoding", body: main, encoding: "br", bad: true},
		{name: "empty", body: "", bad: true},
		{name: "no flush", body: pkt(oidA + " " + oidB + " refs/heads/main\x00report-status"), bad: true},
		{name: "truncated packet", body: "00a4" + oidA, bad: true},
		{name: "non-hex length", body: "zzzz0000", bad: true},
		{name: "v2 delimiter", body: "0001", bad: true},
		{name: "empty packet", body: "0004" + "0000", bad: true},
		{name: "push cert", body: pkt("push-cert\x00report-status\n") + pkt("certificate version 0.1\n") + "0000", bad: true},
		{name: "short oid", body: pkt("1111 "+oidB+" refs/heads/main\x00") + "0000", bad: true},
		{name: "non-hex oid", body: pkt(strings.Repeat("g", 40)+" "+oidB+" refs/heads/main\x00") + "0000", bad: true},
		{name: "mixed oid length", body: pkt(oidA+" "+oid256+" refs/heads/main\x00") + "0000", bad: true},
		{name: "mixed between commands", body: pkt(oidA+" "+oidB+" refs/heads/main\x00") + pkt(oid256+" "+oid256+" refs/heads/x") + "0000", bad: true},
		{name: "missing ref", body: pkt(oidA+" "+oidB+"\x00") + "0000", bad: true},
		{name: "ref outside refs", body: pkt(oidA+" "+oidB+" HEAD\x00") + "0000", bad: true},
		{name: "space in ref", body: pkt(oidA+" "+oidB+" refs/heads/a b\x00") + "0000", bad: true},
		{name: "control in ref", body: pkt(oidA+" "+oidB+" refs/heads/a\tb\x00") + "0000", bad: true},
		{name: "bad shallow", body: pkt("shallow xyz") + "0000", bad: true},
		{name: "oversized command list", body: strings.Repeat(pkt(oidA+" "+oidB+" refs/heads/"+strings.Repeat("x", 900)), 1200) + "0000", bad: true},
		{name: "too many commands", body: pkt(oidA+" "+oidB+" refs/heads/0\x00") + strings.Repeat(pkt(oidA+" "+oidB+" refs/heads/x"), maxGitCommands) + "0000", bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readGitCommands(strings.NewReader(tc.body), tc.encoding)
			if tc.bad {
				if err == nil {
					t.Fatalf("accepted malformed body: %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got.updates) != fmt.Sprint(tc.want) || got.reportStatus != tc.report || got.sideBand != tc.sideBand {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestIsGitReceivePackAndRepositoryKey(t *testing.T) {
	for _, tc := range []struct {
		method, path, contentType string
		want                      bool
	}{
		{http.MethodPost, "/team/app.git/git-receive-pack", "", true},
		{http.MethodPost, "/team/app/git-receive-pack", "", true},
		{http.MethodPost, "/Team/App.git/GIT-RECEIVE-PACK/", "", true},
		{http.MethodPost, "/team/app.git/./git-receive-pack", "", true},
		{http.MethodPost, "/any/path", "application/x-git-receive-pack-request; charset=x", true},
		{http.MethodPost, "/team/app.git/git-upload-pack", "application/x-git-upload-pack-request", false},
		{http.MethodGet, "/team/app.git/git-receive-pack", "", false},
		{http.MethodPost, "/team/app.git/git-receive-pack-notes", "", false},
	} {
		r := httptest.NewRequest(tc.method, "https://git.example.org"+tc.path, nil)
		if tc.contentType != "" {
			r.Header.Set("Content-Type", tc.contentType)
		}
		if got := isGitReceivePack(r); got != tc.want {
			t.Errorf("%s %s %q: got %v", tc.method, tc.path, tc.contentType, got)
		}
	}
	for path, want := range map[string]string{
		"/team/app.git/git-receive-pack":  "git.example.org/team/app",
		"/Team/App/git-receive-pack":      "git.example.org/team/app",
		"/team/app.git/git-receive-pack/": "git.example.org/team/app",
	} {
		if got := gitRepositoryKey("Git.Example.Org.", path); got != want {
			t.Errorf("%s: got %q want %q", path, got, want)
		}
	}
}

type pushGateFixture struct {
	t       *testing.T
	client  *http.Client
	mu      sync.Mutex
	reached [][]byte
	pushes  []GitPush
	gate    GitPushGate
}

// newPushGateFixture puts a credential-bound Git host behind the proxy, so its
// connections are intercepted like a reviewed Git adapter.
func newPushGateFixture(t *testing.T, gate GitPushGate) *pushGateFixture {
	t.Helper()
	f := &pushGateFixture{t: t, gate: gate}
	upstreamCA, err := NewBotCA("push-gate-upstream")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := upstreamCA.LeafCertificate("git.example.org")
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reached = append(f.reached, body)
		f.mu.Unlock()
		// A generic credential mediates responses as text; the held answers
		// under test are written by the proxy itself.
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, pkt("unpack ok\n")+"0000")
	}))
	upstream.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*cert}}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)

	botCA, err := NewBotCA("push-gate-bot")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		CA:              botCA,
		UpstreamRootCAs: upstreamCA.CertPool(),
		Policy:          PolicyAllowlist,
		AllowedHosts:    map[string]bool{"git.example.org": true},
		Rules: []SecretRule{{
			ID: "git", Scope: "bot", Name: "git", DomainMatch: "git.example.org",
			HeaderName: "Authorization", Scheme: SchemeBasic, Username: "bot", Value: "fixture-git-token",
		}},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(upstream.URL, "https://"))
		},
	}
	if gate != nil {
		cfg.GitPushGate = func(ctx context.Context, push GitPush) (GitPushDecision, error) {
			f.mu.Lock()
			f.pushes = append(f.pushes, push)
			f.mu.Unlock()
			return f.gate(ctx, push)
		}
	}
	handler, err := NewHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(handler)
	t.Cleanup(proxy.Close)
	proxyURL, _ := url.Parse(proxy.URL)
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: botCA.CertPool()}}
	t.Cleanup(transport.CloseIdleConnections)
	f.client = &http.Client{Transport: transport, Timeout: 10 * time.Second}
	return f
}

// postResult keeps what the tests check after post has closed the body.
type postResult struct {
	StatusCode int
	Header     http.Header
}

func (f *pushGateFixture) post(path string, body io.Reader, header map[string]string) (postResult, []byte) {
	f.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://git.example.org"+path, body)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return postResult{StatusCode: resp.StatusCode, Header: resp.Header}, out
}

func (f *pushGateFixture) reachedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reached)
}

func (f *pushGateFixture) reachedBody(i int) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reached[i]
}

func (f *pushGateFixture) gated() []GitPush {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]GitPush(nil), f.pushes...)
}

func holdMain(_ context.Context, push GitPush) (GitPushDecision, error) {
	for _, update := range push.Updates {
		if update.Ref == "refs/heads/main" {
			return GitPushDecision{Reason: "held with main", Refs: map[string]string{"refs/heads/main": "needs approval"}}, nil
		}
	}
	return GitPushDecision{Allow: !push.Unreadable, Reason: "unreadable"}, nil
}

func TestPushGateHoldsProtectedRefs(t *testing.T) {
	f := newPushGateFixture(t, holdMain)
	const path = "/team/app.git/git-receive-pack"

	// Plain report-status: one ng line per ref, nothing forwarded.
	resp, body := f.post(path, strings.NewReader(pkt(oidA+" "+oidB+" refs/heads/main\x00report-status")+pkt(oidA+" "+oidB+" refs/heads/dev")+"0000PACK"), nil)
	want := pkt("unpack ok\n") + pkt("ng refs/heads/main needs approval\n") + pkt("ng refs/heads/dev held with main\n") + "0000"
	if resp.StatusCode != http.StatusOK || string(body) != want || resp.Header.Get("Content-Type") != "application/x-git-receive-pack-result" {
		t.Fatalf("report: %d %q", resp.StatusCode, body)
	}
	if f.reachedCount() != 0 {
		t.Fatal("held push reached the Git host")
	}
	if got := f.gated()[0]; got.Host != "git.example.org" || got.Repository != "git.example.org/team/app" || len(got.Updates) != 2 || got.Unreadable {
		t.Fatalf("gate saw %+v", got)
	}

	// Side-band: a remote: line on band 2, then the report on band 1.
	for _, tc := range []struct {
		capability string
	}{{"side-band-64k"}, {"side-band"}} {
		resp, body = f.post(path, strings.NewReader(pkt(oidA+" "+oidB+" refs/heads/main\x00report-status "+tc.capability)+"0000"), nil)
		report := pkt("unpack ok\n") + pkt("ng refs/heads/main needs approval\n") + "0000"
		want = pkt("\x02needs approval\n") + pkt("\x01"+report) + "0000"
		if resp.StatusCode != http.StatusOK || string(body) != want {
			t.Fatalf("%s: %d %q", tc.capability, resp.StatusCode, body)
		}
	}

	// A client without report-status gets a plain 403 with the reason.
	resp, body = f.post(path, strings.NewReader(pkt(oidA+" "+oidB+" refs/heads/main\x00side-band-64k")+"0000"), nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "needs approval") || resp.Header.Get("X-Botbox-Error") != "git_push.held" {
		t.Fatalf("no report-status: %d %q", resp.StatusCode, body)
	}

	// Unreadable: the gate decides with Unreadable set; held means 403.
	resp, body = f.post(path, strings.NewReader("zzzz"), nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "unreadable") || !f.gated()[len(f.gated())-1].Unreadable {
		t.Fatalf("unreadable: %d %q", resp.StatusCode, body)
	}

	// Routing variants are gated too.
	for _, p := range []string{"/team/app/git-receive-pack", "/TEAM/APP.GIT/GIT-RECEIVE-PACK"} {
		if resp, _ = f.post(p, strings.NewReader(pkt(oidA+" "+oidB+" refs/heads/main\x00report-status")+"0000"), nil); resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", p, resp.StatusCode)
		}
	}
	if f.reachedCount() != 0 {
		t.Fatalf("held pushes reached the Git host: %d", f.reachedCount())
	}
}

func TestPushGateForwardsAllowedBodyUnchanged(t *testing.T) {
	f := newPushGateFixture(t, holdMain)
	pack := make([]byte, 3<<20)
	if _, err := rand.Read(pack); err != nil {
		t.Fatal(err)
	}
	commands := pkt(oidA+" "+oidB+" refs/heads/dev\x00report-status side-band-64k") + "0000"
	body := append([]byte(commands), pack...)

	// Content-Length body, and a chunked body as git sends large pushes.
	for _, reader := range []io.Reader{bytes.NewReader(body), io.MultiReader(bytes.NewReader(body))} {
		resp, out := f.post("/team/app.git/git-receive-pack", reader, nil)
		if resp.StatusCode != http.StatusOK || string(out) != pkt("unpack ok\n")+"0000" {
			t.Fatalf("allowed push: %d %q", resp.StatusCode, out)
		}
	}
	// gzip-encoded commands are read and the encoded bytes forwarded as sent.
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(body)
	_ = zw.Close()
	if resp, _ := f.post("/team/app.git/git-receive-pack", bytes.NewReader(gz.Bytes()), map[string]string{"Content-Encoding": "gzip"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("gzip push: %d", resp.StatusCode)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reached) != 3 || !bytes.Equal(f.reached[0], body) || !bytes.Equal(f.reached[1], body) || !bytes.Equal(f.reached[2], gz.Bytes()) {
		t.Fatalf("forwarded bodies changed: %d", len(f.reached))
	}
	if got := f.pushes[2].Updates; len(got) != 1 || got[0].Ref != "refs/heads/dev" {
		t.Fatalf("gzip updates=%+v", got)
	}
}

func TestPushGateForwardsUnreadableBodyWhenAllowed(t *testing.T) {
	// A bot without a push_protected rule keeps pushes the parser does not
	// understand, such as signed pushes, byte for byte.
	f := newPushGateFixture(t, func(context.Context, GitPush) (GitPushDecision, error) {
		return GitPushDecision{Allow: true}, nil
	})
	body := []byte(pkt("push-cert\x00report-status\n") + pkt("certificate version 0.1\n") + "0000" + strings.Repeat("x", 2<<20))
	if resp, _ := f.post("/team/app.git/git-receive-pack", bytes.NewReader(body), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if f.reachedCount() != 1 || !bytes.Equal(f.reachedBody(0), body) || !f.gated()[0].Unreadable {
		t.Fatal("unreadable push was not forwarded unchanged")
	}
}

func TestPushGateFailsClosed(t *testing.T) {
	f := newPushGateFixture(t, func(ctx context.Context, _ GitPush) (GitPushDecision, error) {
		// A slow database must not hang the push: the proxy bounds the call.
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > gitPushGateTimeout {
			return GitPushDecision{Allow: true}, nil
		}
		return GitPushDecision{}, errors.New("database unavailable")
	})
	resp, body := f.post("/team/app.git/git-receive-pack", strings.NewReader(pkt(oidA+" "+oidB+" refs/heads/dev\x00report-status")+"0000PACK"), nil)
	if resp.StatusCode != http.StatusServiceUnavailable || strings.Contains(string(body), "database") {
		t.Fatalf("gate error: %d %q", resp.StatusCode, body)
	}
	if f.reachedCount() != 0 || len(f.gated()) != 1 {
		t.Fatal("push reached the Git host while the gate failed")
	}

	// A flush-only probe updates nothing and needs no gate.
	if resp, _ = f.post("/team/app.git/git-receive-pack", strings.NewReader("0000"), nil); resp.StatusCode != http.StatusOK || len(f.gated()) != 1 {
		t.Fatalf("probe: %d calls=%d", resp.StatusCode, len(f.gated()))
	}
	// Fetches are not pushes.
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://git.example.org/team/app.git/git-upload-pack", strings.NewReader("0000"))
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	upload, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = upload.Body.Close()
	if upload.StatusCode != http.StatusOK || len(f.gated()) != 1 || f.reachedCount() != 2 {
		t.Fatalf("upload-pack: %d calls=%d", upload.StatusCode, len(f.gated()))
	}
}

func TestPushGateNilForwardsUnchanged(t *testing.T) {
	f := newPushGateFixture(t, nil)
	body := pkt(oidA+" "+oidB+" refs/heads/main\x00report-status") + "0000PACK"
	if resp, _ := f.post("/team/app.git/git-receive-pack", strings.NewReader(body), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if f.reachedCount() != 1 || string(f.reachedBody(0)) != body {
		t.Fatal("push without a gate changed")
	}
}

func TestWriteSideBandSplitsPackets(t *testing.T) {
	var buf bytes.Buffer
	writeSideBand(&buf, 1, bytes.Repeat([]byte("a"), 2500), 1000)
	if got := buf.String(); got != pkt("\x01"+strings.Repeat("a", 995))+pkt("\x01"+strings.Repeat("a", 995))+pkt("\x01"+strings.Repeat("a", 510)) {
		t.Fatalf("packets=%q", got[:40])
	}
	if got := gitReason("a\nb\x00c"); got != "a b c" {
		t.Fatalf("reason=%q", got)
	}
	if got := gitReason(" "); got == "" {
		t.Fatal("empty reason")
	}
	if got := gitReason(strings.Repeat("x", 900)); len(got) != 500 {
		t.Fatalf("reason length %d", len(got))
	}
}
