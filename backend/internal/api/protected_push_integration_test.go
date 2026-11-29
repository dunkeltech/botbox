// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/api"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/secrets/mitmproxy"
	"github.com/google/uuid"
)

// pushGateHost is a fake Gitea that accepts unauthenticated pushes, like the
// screencast host whose main branch was not protected on the Gitea side. Only
// the bot.Box proxy can stop a push to it.
type pushGateHost struct {
	origin   string
	bare     string
	ca       *mitmproxy.BotCA
	dial     func(ctx context.Context, network, address string) (net.Conn, error)
	receives atomic.Int64
}

func newPushGateHost(t *testing.T) *pushGateHost {
	t.Helper()
	host := &pushGateHost{origin: "https://gitea.example.org", bare: initBareGiteaRepo(t)}
	ca, err := mitmproxy.NewBotCA("push-gate-upstream")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.LeafCertificate("gitea.example.org")
	if err != nil {
		t.Fatal(err)
	}
	host.ca = ca
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			host.receives.Add(1)
		}
		serveGitSmartHTTP(t, host.bare, w, r)
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*cert}}
	server.StartTLS()
	t.Cleanup(server.Close)
	address := strings.TrimPrefix(server.URL, "https://")
	host.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	return host
}

// branch returns the commit of a branch in the upstream repository, or "".
func (g *pushGateHost) branch(t *testing.T, name string) string {
	t.Helper()
	// #nosec G204 -- git is a declared devenv binary reading the test bare repository.
	out, err := exec.CommandContext(context.Background(), "git", "--git-dir", g.bare, "rev-parse", "--verify", "--quiet", "refs/heads/"+name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// proxy starts a new egress proxy for bot. A second call for the same bot
// stands for a proxy restart: it shares nothing with the first one except
// Postgres.
func (g *pushGateHost) proxy(t *testing.T, h *testHarness, ws, bot uuid.UUID) pushGateProxy {
	t.Helper()
	botCA, err := mitmproxy.NewBotCA(bot.String())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := api.NewBotEgressProxyHandler(api.BotEgressProxyDeps{
		Pool:            h.pool,
		KeyRing:         h.keyRing,
		WorkspaceID:     ws,
		BotID:           bot,
		CA:              botCA,
		UpstreamRootCAs: g.ca.CertPool(),
		Now:             h.clock.Now,
		PublicResolver:  giteaPublicResolver{},
		DialContext:     g.dial,
		Logger:          h.logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	caFile := filepath.Join(t.TempDir(), "bot-ca.pem")
	if err := os.WriteFile(caFile, botCA.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	proxyURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{
		Proxy:             http.ProxyURL(proxyURL),
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: botCA.CertPool()},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return pushGateProxy{url: server.URL, caFile: caFile, client: &http.Client{Transport: transport, Timeout: 10 * time.Second}}
}

type pushGateProxy struct {
	url    string
	caFile string
	client *http.Client
}

// raw sends a hand-built receive-pack request, for shapes git itself never sends.
func (p pushGateProxy) raw(t *testing.T, url string, body []byte) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	resp, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// gitWork is a clone that talks to the Git host only through one bot proxy.
type gitWork struct {
	t   *testing.T
	dir string
	env []string
}

func newGitWork(t *testing.T, origin string, proxy pushGateProxy) *gitWork {
	t.Helper()
	work := &gitWork{t: t, dir: filepath.Join(t.TempDir(), "work")}
	work.use(proxy)
	if out, err := work.git(t.TempDir(), "clone", origin+"/team/app.git", work.dir); err != nil {
		t.Fatalf("clone: %v %s", err, out)
	}
	work.must("config", "user.name", "Atlas")
	work.must("config", "user.email", "atlas@example.org")
	return work
}

func (g *gitWork) use(proxy pushGateProxy) {
	home := g.t.TempDir()
	g.env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"HTTPS_PROXY=" + proxy.url,
		"NO_PROXY=",
		"GIT_SSL_CAINFO=" + proxy.caFile,
	}
}

func (g *gitWork) git(dir string, args ...string) (string, error) {
	g.t.Helper()
	// #nosec G204 -- git is a declared devenv binary talking only to the local fake Gitea through the test proxy.
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = g.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (g *gitWork) must(args ...string) string {
	g.t.Helper()
	out, err := g.git(g.dir, args...)
	if err != nil {
		g.t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func (g *gitWork) commit(name string) string {
	g.t.Helper()
	if err := os.WriteFile(filepath.Join(g.dir, name), []byte(name+"\n"), 0o600); err != nil {
		g.t.Fatal(err)
	}
	g.must("add", name)
	g.must("commit", "-m", "add "+name)
	return g.must("rev-parse", "HEAD")
}

// held runs a push that the proxy must stop and returns git's output.
func (g *gitWork) held(want string, args ...string) string {
	g.t.Helper()
	out, err := g.git(g.dir, append([]string{"push"}, args...)...)
	if err == nil {
		g.t.Fatalf("git push %v reached the Git host: %s", args, out)
	}
	if !strings.Contains(out, "[remote rejected]") || !strings.Contains(strings.ToLower(out), want) {
		g.t.Fatalf("git push %v: want a remote rejection mentioning %q, got %s", args, want, out)
	}
	return out
}

func pktLine(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

// receivePack builds the command list git sends, followed by a dummy pack.
func receivePack(updates ...[3]string) []byte {
	var b strings.Builder
	for i, u := range updates {
		line := u[0] + " " + u[1] + " " + u[2]
		if i == 0 {
			line += "\x00report-status side-band-64k agent=git/2.56.0"
		}
		b.WriteString(pktLine(line))
	}
	b.WriteString("0000PACK\x00\x00\x00\x02\x00\x00\x00\x00")
	return []byte(b.String())
}

func enableGiteaForBot(t *testing.T, h *testHarness, base, token, origin string, bot uuid.UUID, register bool) {
	t.Helper()
	must := func(method, path string, body any, status int) {
		t.Helper()
		if r := h.request(method, path, body, token, nil, true); r.status != status {
			t.Fatalf("%s %s: %d %s", method, path, r.status, r.body)
		}
	}
	if register {
		must(http.MethodPost, base+"/gitea-instances", map[string]any{"name": "Company Gitea", "origin": origin}, http.StatusCreated)
	}
	must(http.MethodPatch, base+"/bots/"+bot.String()+"/egress", map[string]any{"policy": "allowlist", "allowedHosts": []string{"gitea.example.org"}, "expectedRevision": 0}, http.StatusOK)
	must(http.MethodPut, base+"/bots/"+bot.String()+"/gitea-instances", map[string]any{"origins": []string{origin}}, http.StatusOK)
}

func pushCards(list apigen.ApprovalList, status apigen.ApprovalStatus) []apigen.Approval {
	var out []apigen.Approval
	for _, row := range list.Approvals {
		if row.Kind == apigen.ApprovalKindPushProtected && row.Status == status {
			out = append(out, row)
		}
	}
	return out
}

// TestProtectedPushHeldByEgressProxy is the screencast bug: a group asks before
// pushes to protected branches, the Git host does not protect main, and the
// bot runs git push origin main. The push must not reach the host until a
// human approves it (ADR-0047).
func TestProtectedPushHeldByEgressProxy(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is required; run tests inside devenv shell")
	}
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 500})
	owner, _ := h.completeSetup("push-owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "push-gate")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "push-member@example.com", "member", "Member", "CorrectHorse123!")
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-push")
	host := newPushGateHost(t)
	enableGiteaForBot(t, h, base, owner.AccessToken, host.origin, atlas.Id, true)
	protect := []any{map[string]any{"kind": "push_protected", "label": ""}}
	release := askGroup(t, h, base, owner.AccessToken, "Release", atlas.Id, false, 20, protect, []any{groupUser(member.User.Id, "reviewer"), groupBot(atlas.Id, "lead")})
	hotfix := askGroup(t, h, base, owner.AccessToken, "Hotfix", atlas.Id, false, 20, protect, []any{groupUser(member.User.Id, "reviewer"), groupBot(atlas.Id, "lead")})

	// The turn blocks in Execute while the test goroutine pushes, so a failed
	// check can call t.Fatal and the bot's turn is really running meanwhile.
	var hold func()
	worker := &engine.Worker{Pool: h.pool, Now: h.clock.Now, Enqueue: queue.Enqueue, Execute: func(context.Context, engine.Session, func(engine.Event) error) error {
		hold()
		return nil
	}}
	runTurn := func(fn func()) {
		t.Helper()
		if len(queue.jobs) != 1 {
			t.Fatalf("want one queued turn, got %d", len(queue.jobs))
		}
		job := queue.jobs[0]
		queue.jobs = queue.jobs[1:]
		started, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		finish := func() { once.Do(func() { close(release) }) }
		t.Cleanup(finish)
		hold = func() {
			close(started)
			<-release
		}
		errCh := make(chan error, 1)
		go func() { errCh <- worker.Process(context.Background(), job) }()
		select {
		case <-started:
		case err := <-errCh:
			t.Fatalf("turn ended before it ran: %v", err)
		}
		fn()
		finish()
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
		if len(queue.jobs) != 0 {
			t.Fatalf("turn queued %d more turns", len(queue.jobs))
		}
	}
	decide := func(token string, card apigen.Approval, decision string) {
		t.Helper()
		if r := h.request(http.MethodPost, base+"/approvals/"+card.Id.String()+"/decision", map[string]any{"decision": decision}, token, nil, true); r.status != http.StatusNoContent {
			t.Fatalf("%s card=%d %s", decision, r.status, r.body)
		}
	}

	proxy := host.proxy(t, h, ws, atlas.Id)
	work := newGitWork(t, host.origin, proxy)
	seed := host.branch(t, "main")
	// master is protected by the default rule too, so the delete below is gated.
	// #nosec G204 -- git is a declared devenv binary writing the test bare repository.
	if out, err := exec.CommandContext(context.Background(), "git", "--git-dir", host.bare, "update-ref", "refs/heads/master", seed).CombinedOutput(); err != nil {
		t.Fatalf("seed master: %v %s", err, out)
	}
	first := work.commit("first.txt")
	repoURL := host.origin + "/team/app.git/git-receive-pack"

	// The screencast case first: the push is held while a turn runs.
	postGroup(t, h, base, member.AccessToken, release.Id, "@Atlas ship it")
	runTurn(func() {
		work.held("approval", "origin", "main")
		if host.receives.Load() != 0 || host.branch(t, "main") != seed {
			t.Fatal("push to protected main reached the Git host")
		}
		// Other branches are not protected and go through.
		work.must("push", "origin", "main:refs/heads/feature")
		if host.branch(t, "feature") != first || host.receives.Load() != 1 {
			t.Fatal("push to an unprotected branch was held")
		}
		// A retry while the card is pending neither pushes nor stacks a card.
		work.held("approval", "origin", "main")
		// One protected ref holds the whole push.
		work.must("branch", "other")
		out := work.held("approval", "origin", "main", "other")
		if !strings.Contains(out, "other -> other") || host.branch(t, "other") != "" {
			t.Fatalf("unprotected ref in a held push reached the host: %s", out)
		}
		// Force push and branch deletion are gated like any other update. The
		// forced update shares the pending main card instead of opening one.
		orphan := work.must("commit-tree", "HEAD^{tree}", "-m", "rewrite")
		work.held("approval", "--force", "origin", orphan+":refs/heads/main")
		work.held("approval", "origin", ":master")
		if host.branch(t, "master") != seed {
			t.Fatal("protected branch was deleted")
		}
		// Malformed command lists never reach the host while a rule applies.
		for name, body := range map[string][]byte{
			"truncated":   []byte("00a4" + seed),
			"bad length":  []byte("zzzz0000"),
			"no flush":    []byte(pktLine(seed + " " + first + " refs/heads/main\x00report-status")),
			"bad oid":     receivePack([3]string{"xyz", first, "refs/heads/main"}),
			"signed push": []byte(pktLine("push-cert\x00report-status\n") + "0000"),
			"empty":       nil,
		} {
			status, body := proxy.raw(t, repoURL, body)
			if status < 400 && !strings.Contains(body, "ng ") {
				t.Fatalf("%s: malformed push was not held: %d %q", name, status, body)
			}
		}
		if host.receives.Load() != 1 {
			t.Fatalf("held pushes reached the host: %d", host.receives.Load())
		}
	})

	pending := pushCards(listApprovals(t, h, base, member.AccessToken, "pending"), apigen.ApprovalStatusPending)
	if len(pending) != 2 {
		t.Fatalf("want one card for main and one for the master delete, got %d", len(pending))
	}
	var mainCard apigen.Approval
	for _, card := range pending {
		if card.Branch == nil || (*card.Branch != "main" && *card.Branch != "master") {
			t.Fatalf("card branch=%v", card.Branch)
		}
	}
	history := groupHistory(t, h, base, member.AccessToken, release.Id)
	want := "Protected push · main\ngitea.example.org/team/app · " + seed[:7] + " → " + first[:7]
	for _, message := range history.Messages {
		if message.Content == want {
			for _, card := range pending {
				if card.MessageId != nil && *card.MessageId == message.Id {
					mainCard = card
				}
			}
		}
	}
	if mainCard.Id == uuid.Nil {
		t.Fatalf("no card for %q in history", want)
	}
	if group := getGroup(t, h, base, member.AccessToken, release.Id); !group.Paused || group.PauseReason != "approval" {
		t.Fatalf("group not paused for approval: %+v", group)
	}

	// No running turn: nobody can be asked, so the push is refused without a
	// card. The proxy also restarts here; the decision lives in Postgres.
	proxy = host.proxy(t, h, ws, atlas.Id)
	work.use(proxy)
	work.held("chat turn", "origin", "main")
	if got := pushCards(listApprovals(t, h, base, member.AccessToken, "pending"), apigen.ApprovalStatusPending); len(got) != 2 {
		t.Fatalf("a push without a turn opened a card: %d", len(got))
	}

	// The approval is bound to its conversation: a Hotfix turn is still held.
	postGroup(t, h, base, member.AccessToken, hotfix.Id, "@Atlas hotfix")
	runTurn(func() {
		work.held("approval", "origin", "main")
	})
	if host.receives.Load() != 1 {
		t.Fatal("approval state leaked into another conversation")
	}

	// Approval resumes the bot, and the same push now goes through the
	// restarted proxy.
	decide(member.AccessToken, mainCard, "approved")
	if len(queue.jobs) != 1 {
		t.Fatalf("approval did not queue the bot: %d jobs", len(queue.jobs))
	}
	var second string
	runTurn(func() {
		work.must("push", "origin", "main")
		if host.branch(t, "main") != first {
			t.Fatal("approved push did not land")
		}
		// A new commit is a new update and needs its own approval.
		second = work.commit("second.txt")
		work.held("approval", "origin", "main")
		var card apigen.Approval
		for _, row := range pushCards(listApprovals(t, h, base, member.AccessToken, "pending"), apigen.ApprovalStatusPending) {
			if row.Branch != nil && *row.Branch == "main" && row.ConversationId != nil && *row.ConversationId == release.Id {
				card = row
			}
		}
		if card.Id == uuid.Nil {
			t.Fatal("no card for the second update")
		}
		decide(member.AccessToken, card, "denied")
		// A denial holds the same update for the rest of this turn.
		work.held("denied", "origin", "main")
	})
	if host.branch(t, "main") != first {
		t.Fatal("denied push landed")
	}

	// A later turn may ask again, and a turn opens at most three push cards.
	before := len(pushCards(listApprovals(t, h, base, member.AccessToken, ""), apigen.ApprovalStatusPending))
	postGroup(t, h, base, member.AccessToken, release.Id, "@Atlas try again")
	runTurn(func() {
		work.held("approval", "origin", "main")
		for _, repo := range []string{"a", "b"} {
			if status, body := proxy.raw(t, host.origin+"/team/"+repo+".git/git-receive-pack", receivePack([3]string{seed, second, "refs/heads/main"})); status != http.StatusOK || !strings.Contains(body, "ng refs/heads/main") {
				t.Fatalf("repo %s: %d %q", repo, status, body)
			}
		}
		status, body := proxy.raw(t, host.origin+"/team/c.git/git-receive-pack", receivePack([3]string{seed, second, "refs/heads/main"}))
		if status != http.StatusOK || !strings.Contains(body, "limit") {
			t.Fatalf("card limit: %d %q", status, body)
		}
	})
	if after := len(pushCards(listApprovals(t, h, base, member.AccessToken, ""), apigen.ApprovalStatusPending)); after != before+3 {
		t.Fatalf("pending push cards %d, want %d", after, before+3)
	}
	if host.branch(t, "main") != first || host.receives.Load() != 2 {
		t.Fatalf("held pushes reached the host: main=%s receives=%d", host.branch(t, "main"), host.receives.Load())
	}

	// Cross-workspace: an approval in this workspace does not let another
	// workspace's bot push the same update, and its card stays private.
	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other-push"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)
	eve, _ := h.inviteAndAcceptNewUser(owner.AccessToken, otherWS.Id, "push-eve@other.com", "owner", "Eve", "CorrectHorse123!")
	otherBase := "/api/workspaces/" + otherWS.Id.String()
	echo := createPiBot(t, h, otherBase, eve.AccessToken, "Echo", "echo-push")
	enableGiteaForBot(t, h, otherBase, eve.AccessToken, host.origin, echo.Id, true)
	echoGroup := askGroup(t, h, otherBase, eve.AccessToken, "Echo release", echo.Id, false, 20, protect, []any{groupBot(echo.Id, "lead")})
	echoProxy := host.proxy(t, h, otherWS.Id, echo.Id)
	postGroup(t, h, otherBase, eve.AccessToken, echoGroup.Id, "@Echo ship it")
	runTurn(func() {
		status, body := echoProxy.raw(t, repoURL, receivePack([3]string{seed, first, "refs/heads/main"}))
		if status != http.StatusOK || !strings.Contains(body, "ng refs/heads/main") {
			t.Fatalf("cross-workspace push: %d %q", status, body)
		}
	})
	if host.receives.Load() != 2 {
		t.Fatal("an approval from another workspace let the push through")
	}
	echoCards := pushCards(listApprovals(t, h, otherBase, eve.AccessToken, "pending"), apigen.ApprovalStatusPending)
	if len(echoCards) != 1 || echoCards[0].ConversationId == nil || *echoCards[0].ConversationId != echoGroup.Id {
		t.Fatalf("other workspace cards=%+v", echoCards)
	}
	if approvalIDs(listApprovals(t, h, base, member.AccessToken, ""))[echoCards[0].Id] {
		t.Fatal("card from another workspace is visible")
	}
	if r := h.request(http.MethodPost, base+"/approvals/"+echoCards[0].Id.String()+"/decision", map[string]any{"decision": "approved"}, member.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace decide=%d", r.status)
	}
	if bytes.Contains(mustListBody(t, h, base, member.AccessToken), []byte("turnId")) || bytes.Contains(mustListBody(t, h, base, member.AccessToken), []byte("triggerMessageId")) {
		t.Fatal("internal push card fields leaked into the approvals API")
	}

	// A direct message uses the bot's own rules. A label lists the protected
	// branches and replaces the main/master default.
	if r := h.request(http.MethodPatch, base+"/bots/"+atlas.Id.String(), map[string]any{
		"askBefore": []map[string]any{{"kind": "push_protected", "label": "release, hotfix"}},
	}, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("bot rules=%d %s", r.status, r.body)
	}
	dmResp := h.request(http.MethodPost, base+"/bots/"+atlas.Id.String()+"/dm", nil, member.AccessToken, nil, true)
	if dmResp.status != http.StatusOK {
		t.Fatalf("open dm=%d %s", dmResp.status, dmResp.body)
	}
	var dm apigen.ChatConversation
	dmResp.decode(t, &dm)
	if r := h.request(http.MethodPost, base+"/conversations/"+dm.Id.String()+"/messages", map[string]any{"id": uuid.New(), "content": "cut the release"}, member.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("post dm=%d %s", r.status, r.body)
	}
	runTurn(func() {
		work.held("approval", "origin", "main:refs/heads/release")
		work.must("push", "origin", "main:refs/heads/dm-notes")
	})
	if host.branch(t, "release") != "" || host.branch(t, "dm-notes") != second {
		t.Fatal("direct message rules were not applied")
	}
	var dmCard *apigen.Approval
	for _, row := range pushCards(listApprovals(t, h, base, member.AccessToken, "pending"), apigen.ApprovalStatusPending) {
		if row.ConversationId != nil && *row.ConversationId == dm.Id {
			dmCard = &row
		}
	}
	if dmCard == nil || dmCard.Branch == nil || *dmCard.Branch != "release" {
		t.Fatalf("direct message card=%+v", dmCard)
	}
}
