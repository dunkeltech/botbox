// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/events"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gitdiff"
	"github.com/google/uuid"
)

type gitTestComputeDriver struct {
	*compute.MemoryDriver
	homeDir string
	mu      sync.Mutex
	failErr error
}

func (d *gitTestComputeDriver) setFailErr(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failErr = err
}

func (d *gitTestComputeDriver) ExecCommand(ctx context.Context, id compute.EnvID, workdir string, cmd []string) (compute.ExecResult, error) {
	d.mu.Lock()
	failErr := d.failErr
	d.mu.Unlock()
	if failErr != nil {
		return compute.ExecResult{}, failErr
	}
	if len(cmd) == 0 {
		return d.MemoryDriver.ExecCommand(ctx, id, workdir, cmd)
	}
	mappedCmd := make([]string, len(cmd))
	for i, arg := range cmd {
		mappedCmd[i] = d.mapPath(arg)
	}
	mappedDir := d.mapPath(workdir)

	// #nosec G204 -- Test driver runs git/find strictly inside isolated t.TempDir().
	c := exec.CommandContext(ctx, mappedCmd[0], mappedCmd[1:]...)
	c.Dir = mappedDir
	c.Env = []string{
		"HOME=" + d.homeDir,
		"PATH=" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME=Atlas",
		"GIT_AUTHOR_EMAIL=atlas@botbox.test",
		"GIT_COMMITTER_NAME=Atlas",
		"GIT_COMMITTER_EMAIL=atlas@botbox.test",
		"GIT_AUTHOR_DATE=2026-12-07T14:00:00Z",
		"GIT_COMMITTER_DATE=2026-12-07T14:00:00Z",
	}
	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	c.Stderr = &stderr
	err := c.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return compute.ExecResult{}, err
		}
	}
	return compute.ExecResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: exitCode}, nil
}

func (d *gitTestComputeDriver) mapPath(p string) string {
	if p == gitdiff.SandboxHomeDir {
		return d.homeDir
	}
	if strings.HasPrefix(p, gitdiff.SandboxHomeDir+"/") {
		return filepath.Join(d.homeDir, strings.TrimPrefix(p, gitdiff.SandboxHomeDir+"/"))
	}
	return p
}

func runGitFixture(t *testing.T, dir string, args ...string) {
	t.Helper()
	// #nosec G204 -- Test fixture setup runs fixed git commands in t.TempDir().
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	c.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME=Atlas",
		"GIT_AUTHOR_EMAIL=atlas@botbox.test",
		"GIT_COMMITTER_NAME=Atlas",
		"GIT_COMMITTER_EMAIL=atlas@botbox.test",
		"GIT_AUTHOR_DATE=2026-12-07T14:00:00Z",
		"GIT_COMMITTER_DATE=2026-12-07T14:00:00Z",
	}
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func TestGitChangesTurnSnapshotsLiveDiffsRBACAndSecurity(t *testing.T) {
	homeDir := t.TempDir()
	repoDir := filepath.Join(homeDir, "dt_cron")
	if err := os.MkdirAll(filepath.Join(repoDir, "models"), 0o750); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runGitFixture(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "models", "fetchmail.py"), []byte("def _fetch_mail():\n    return []\n"), 0o600); err != nil {
		t.Fatalf("write initial file: %v", err)
	}
	runGitFixture(t, repoDir, "add", ".")
	runGitFixture(t, repoDir, "commit", "-m", "initial")

	var drv *gitTestComputeDriver
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{
		turnQueue: queue,
		decorateCompute: func(mem *compute.MemoryDriver) compute.Driver {
			drv = &gitTestComputeDriver{MemoryDriver: mem, homeDir: homeDir}
			return drv
		},
	})

	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")

	var otherWS apigen.WorkspaceSummary
	h.request(http.MethodPost, "/api/workspaces", map[string]string{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true).decode(t, &otherWS)

	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-git-diff")
	botPath := base + "/bots/" + atlas.Id.String()

	// Before starting sandbox, live endpoints must return 409 environment.not_running.
	if res := h.request(http.MethodGet, botPath+"/git/repos", nil, owner.AccessToken, nil, false); res.status != http.StatusConflict {
		t.Fatalf("stopped repos status=%d %s, want 409", res.status, res.body)
	}
	if res := h.request(http.MethodGet, botPath+"/git/changes?scope=working_tree", nil, owner.AccessToken, nil, false); res.status != http.StatusConflict {
		t.Fatalf("stopped working_tree status=%d %s, want 409", res.status, res.body)
	}

	// Configure model price, start sandbox, and add a bot secret to test redaction invariant.
	if res := h.request(http.MethodPut, base+"/model-prices", apigen.ModelPriceRequest{
		Provider: "openrouter",
		Model:    "openrouter/fixture",
	}, owner.AccessToken, nil, true); res.status != http.StatusOK {
		t.Fatalf("set model price=%d %s", res.status, res.body)
	}
	if res := h.request(http.MethodPost, botPath+"/environment/start", nil, owner.AccessToken, nil, true); res.status != http.StatusOK {
		t.Fatalf("start env=%d %s", res.status, res.body)
	}
	// #nosec G101 -- Synthetic test fixture secret used to verify redaction invariant.
	const secretValue = "ghp_secretTokenMustNeverLeak12345"
	if res := h.request(http.MethodPost, botPath+"/secrets", map[string]any{
		"name":            "git-token",
		"domainMatch":     "github.com",
		"matchSubdomains": false,
		"pathPrefix":      "/",
		"authScheme":      "bearer",
		"value":           secretValue,
	}, owner.AccessToken, nil, true); res.status != http.StatusCreated {
		t.Fatalf("create bot secret=%d %s", res.status, res.body)
	}

	// Open owner's private DM and trigger a turn that commits on a feature branch and leaves an untracked file.
	var dm apigen.ChatConversation
	h.request(http.MethodPost, botPath+"/dm", nil, owner.AccessToken, nil, true).decode(t, &dm)
	if res := h.request(http.MethodPost, base+"/conversations/"+dm.Id.String()+"/messages", map[string]string{
		"id":      uuid.NewString(),
		"content": "Add backoff retry",
	}, owner.AccessToken, nil, true); res.status != http.StatusAccepted {
		t.Fatalf("send DM=%d %s", res.status, res.body)
	}
	if len(queue.jobs) != 1 {
		t.Fatalf("expected 1 queued job, got %d", len(queue.jobs))
	}
	job := queue.jobs[0]

	worker := &engine.Worker{
		Pool:    h.pool,
		KeyRing: h.keyRing,
		Compute: drv,
		Now:     h.clock.Now,
		Execute: func(_ context.Context, _ engine.Session, emit func(engine.Event) error) error {
			runGitFixture(t, repoDir, "checkout", "-b", "fix/imap-retry")
			content := "API_TOKEN = '" + secretValue + "'\ndef _fetch_mail():\n    return ['retried']\n"
			if err := os.WriteFile(filepath.Join(repoDir, "models", "fetchmail.py"), []byte(content), 0o600); err != nil {
				return err
			}
			runGitFixture(t, repoDir, "add", "models/fetchmail.py")
			runGitFixture(t, repoDir, "commit", "-m", "add retry")
			if err := os.MkdirAll(filepath.Join(repoDir, "tests"), 0o750); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(repoDir, "tests", "test_imap.py"), []byte("def test_ok():\n    assert True\n"), 0o600); err != nil {
				return err
			}
			return emit(engine.Event{Kind: engine.EventKindMessage, Text: "Updated fetchmail and added tests."})
		},
	}
	if err := worker.Process(context.Background(), events.TurnNotification{
		WorkspaceID: job.WorkspaceID, BotID: job.BotID, TurnID: job.TurnID,
	}); err != nil {
		t.Fatalf("worker.Process: %v", err)
	}

	// Verify git_changes card appears in owner's DM transcript without leaking secrets.
	var hist apigen.ChatHistory
	h.request(http.MethodGet, base+"/conversations/"+dm.Id.String()+"/messages", nil, owner.AccessToken, nil, false).decode(t, &hist)
	var snapID uuid.UUID
	for _, msg := range hist.Messages {
		if msg.Kind == apigen.ChatMessageKind("git_changes") && msg.GitChanges != nil {
			snapID = msg.GitChanges.SnapshotId
			if msg.GitChanges.RepoName != "dt_cron" || msg.GitChanges.Branch != "fix/imap-retry" || msg.GitChanges.FilesChanged != 2 {
				t.Fatalf("unexpected gitChanges card: %+v", msg.GitChanges)
			}
		}
	}
	if snapID == uuid.Nil {
		t.Fatalf("expected git_changes message in DM history, got %+v", hist.Messages)
	}

	// Verify GET /git/repos, turn snapshot, working_tree, branch, and file filter.
	var reposResp apigen.GitRepoListResponse
	h.request(http.MethodGet, botPath+"/git/repos", nil, owner.AccessToken, nil, false).decode(t, &reposResp)
	if len(reposResp.Repos) != 1 || reposResp.Repos[0].Path != "/home/bot/dt_cron" {
		t.Fatalf("unexpected reposResp: %+v", reposResp)
	}

	turnRes := h.request(http.MethodGet, botPath+"/git/changes?scope=turn&snapshotId="+snapID.String(), nil, owner.AccessToken, nil, false)
	if turnRes.status != http.StatusOK {
		t.Fatalf("turn diff status=%d %s", turnRes.status, turnRes.body)
	}
	if strings.Contains(string(turnRes.body), secretValue) {
		t.Fatalf("secret leaked in turn diff HTTP response")
	}
	var turnChanges apigen.GitChangesResponse
	turnRes.decode(t, &turnChanges)
	if turnChanges.FilesChanged != 2 || !turnChanges.SandboxRunning || !strings.Contains(turnChanges.DiffText, "[REDACTED]") {
		t.Fatalf("unexpected turnChanges: %+v", turnChanges)
	}

	// Filtered file view only includes tests/test_imap.py.
	var filteredResp apigen.GitChangesResponse
	h.request(http.MethodGet, botPath+"/git/changes?scope=turn&snapshotId="+snapID.String()+"&file=tests/test_imap.py", nil, owner.AccessToken, nil, false).decode(t, &filteredResp)
	if filteredResp.FilesChanged != 1 || filteredResp.Files[0].Path != "tests/test_imap.py" || strings.Contains(filteredResp.DiffText, "fetchmail.py") {
		t.Fatalf("unexpected filteredResp: %+v", filteredResp)
	}

	// Branch scope compares against main and also redacts secrets.
	branchRes := h.request(http.MethodGet, botPath+"/git/changes?scope=branch&repo=/home/bot/dt_cron", nil, viewer.AccessToken, nil, false)
	if branchRes.status != http.StatusOK {
		t.Fatalf("viewer branch diff status=%d %s", branchRes.status, branchRes.body)
	}
	if strings.Contains(string(branchRes.body), secretValue) {
		t.Fatalf("secret leaked in branch diff HTTP response")
	}
	var branchChanges apigen.GitChangesResponse
	branchRes.decode(t, &branchChanges)
	if branchChanges.BaseRef == nil || *branchChanges.BaseRef != "main" {
		t.Fatalf("expected BaseRef=main, got %+v", branchChanges.BaseRef)
	}

	// Create branch odoo-20 at the first feature commit and add another commit on HEAD so
	// ?scope=branch&baseRef=odoo-20 isolates only the post-odoo-20 file and GET /git/repos lists odoo-20.
	runGitFixture(t, repoDir, "branch", "odoo-20", "HEAD")
	if err := os.MkdirAll(filepath.Join(repoDir, "addons"), 0o750); err != nil {
		t.Fatalf("mkdir addons: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "addons", "mail_retry.py"), []byte("RETRY = True\n"), 0o600); err != nil {
		t.Fatalf("write mail_retry.py: %v", err)
	}
	runGitFixture(t, repoDir, "add", "addons/mail_retry.py")
	runGitFixture(t, repoDir, "commit", "-m", "add addon file")

	var reposWithOdoo apigen.GitRepoListResponse
	h.request(http.MethodGet, botPath+"/git/repos", nil, owner.AccessToken, nil, false).decode(t, &reposWithOdoo)
	if len(reposWithOdoo.Repos) != 1 || !strings.Contains(strings.Join(reposWithOdoo.Repos[0].Branches, ","), "odoo-20") {
		t.Fatalf("expected odoo-20 in repo branches, got %+v", reposWithOdoo.Repos)
	}

	odooBranchRes := h.request(http.MethodGet, botPath+"/git/changes?scope=branch&repo=/home/bot/dt_cron&baseRef=odoo-20", nil, viewer.AccessToken, nil, false)
	if odooBranchRes.status != http.StatusOK {
		t.Fatalf("custom baseRef branch diff status=%d %s", odooBranchRes.status, odooBranchRes.body)
	}
	var odooChanges apigen.GitChangesResponse
	odooBranchRes.decode(t, &odooChanges)
	if odooChanges.BaseRef == nil || *odooChanges.BaseRef != "odoo-20" {
		t.Fatalf("expected BaseRef=odoo-20, got %+v", odooChanges.BaseRef)
	}
	if odooChanges.AvailableBaseRefs == nil || !strings.Contains(strings.Join(*odooChanges.AvailableBaseRefs, ","), "odoo-20") {
		t.Fatalf("expected AvailableBaseRefs containing odoo-20, got %+v", odooChanges.AvailableBaseRefs)
	}
	if !strings.Contains(odooChanges.DiffText, "addons/mail_retry.py") || strings.Contains(odooChanges.DiffText, "models/fetchmail.py") {
		t.Fatalf("expected diff vs odoo-20 to isolate addons/mail_retry.py, got:\n%s", odooChanges.DiffText)
	}

	// Working tree scope succeeds for admin/member/viewer.
	for _, tok := range []string{owner.AccessToken, admin.AccessToken, member.AccessToken, viewer.AccessToken} {
		if r := h.request(http.MethodGet, botPath+"/git/changes?scope=working_tree", nil, tok, nil, false); r.status != http.StatusOK {
			t.Fatalf("working_tree role check status=%d %s", r.status, r.body)
		}
	}

	// Create a private group with only owner + Atlas to test group snapshot isolation.
	groupID := uuid.New()
	if res := h.request(http.MethodPost, base+"/groups", newGroupBody(groupID, "Private Repo Group", atlas.Id, []any{
		map[string]any{"type": "user", "id": owner.User.Id},
		map[string]any{"type": "bot", "id": atlas.Id},
	}), owner.AccessToken, nil, true); res.status != http.StatusCreated {
		t.Fatalf("create group=%d %s", res.status, res.body)
	}
	if res := h.request(http.MethodPost, base+"/groups/"+groupID.String()+"/messages", map[string]string{
		"id":      uuid.NewString(),
		"content": "@Atlas update README",
	}, owner.AccessToken, nil, true); res.status != http.StatusAccepted {
		t.Fatalf("send group=%d %s", res.status, res.body)
	}
	groupJob := queue.jobs[len(queue.jobs)-1]
	workerGroup := &engine.Worker{
		Pool:    h.pool,
		KeyRing: h.keyRing,
		Compute: drv,
		Now:     h.clock.Now,
		Execute: func(_ context.Context, _ engine.Session, emit func(engine.Event) error) error {
			if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# group edit\n"), 0o600); err != nil {
				return err
			}
			return emit(engine.Event{Kind: engine.EventKindMessage, Text: "Added README"})
		},
	}
	if err := workerGroup.Process(context.Background(), events.TurnNotification{
		WorkspaceID: groupJob.WorkspaceID, BotID: groupJob.BotID, TurnID: groupJob.TurnID,
	}); err != nil {
		t.Fatalf("workerGroup.Process: %v", err)
	}
	var groupHist apigen.ChatHistory
	h.request(http.MethodGet, base+"/groups/"+groupID.String()+"/messages", nil, owner.AccessToken, nil, false).decode(t, &groupHist)
	var groupSnapID uuid.UUID
	for _, msg := range groupHist.Messages {
		if msg.Kind == apigen.ChatMessageKind("git_changes") && msg.GitChanges != nil {
			groupSnapID = msg.GitChanges.SnapshotId
		}
	}
	if groupSnapID == uuid.Nil {
		t.Fatalf("expected group git_changes message")
	}

	// Negative & security test table.
	otherWSBotPath := "/api/workspaces/" + otherWS.Id.String() + "/bots/" + atlas.Id.String()
	for _, tc := range []struct {
		name   string
		path   string
		token  string
		status int
	}{
		{"unauthenticated repos", botPath + "/git/repos", "", 401},
		{"unauthenticated changes", botPath + "/git/changes?scope=working_tree", "", 401},
		{"cross-workspace repos", otherWSBotPath + "/git/repos", owner.AccessToken, 404},
		{"cross-workspace snapshot", otherWSBotPath + "/git/changes?scope=turn&snapshotId=" + snapID.String(), owner.AccessToken, 404},
		{"admin cannot read owner private DM snapshot", botPath + "/git/changes?scope=turn&snapshotId=" + snapID.String(), admin.AccessToken, 404},
		{"member cannot read owner private DM snapshot", botPath + "/git/changes?scope=turn&snapshotId=" + snapID.String(), member.AccessToken, 404},
		{"viewer cannot read owner private DM snapshot", botPath + "/git/changes?scope=turn&snapshotId=" + snapID.String(), viewer.AccessToken, 404},
		{"non-member cannot read private group snapshot", botPath + "/git/changes?scope=turn&snapshotId=" + groupSnapID.String(), member.AccessToken, 404},
		{"missing snapshotId for turn scope", botPath + "/git/changes?scope=turn", owner.AccessToken, 400},
		{"invalid snapshotId", botPath + "/git/changes?scope=turn&snapshotId=not-a-uuid", owner.AccessToken, 400},
		{"invalid scope", botPath + "/git/changes?scope=everything", owner.AccessToken, 400},
		{"repo traversal rejected", botPath + "/git/changes?scope=working_tree&repo=/home/bot/../etc", owner.AccessToken, 400},
		{"file traversal rejected", botPath + "/git/changes?scope=working_tree&file=../secret", owner.AccessToken, 400},
		{"file flag injection rejected", botPath + "/git/changes?scope=working_tree&file=--output=/tmp/pwn", owner.AccessToken, 400},
		{"baseRef flag injection rejected", botPath + "/git/changes?scope=branch&baseRef=--upload-pack=id", owner.AccessToken, 400},
		{"unknown baseRef rejected", botPath + "/git/changes?scope=branch&baseRef=does-not-exist", owner.AccessToken, 400},
		{"baseRef on working_tree scope rejected", botPath + "/git/changes?scope=working_tree&baseRef=odoo-20", owner.AccessToken, 400},
		{"unknown snapshot returns 404", botPath + "/git/changes?scope=turn&snapshotId=" + uuid.NewString(), owner.AccessToken, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := h.request(http.MethodGet, tc.path, nil, tc.token, nil, false)
			if r.status != tc.status {
				t.Fatalf("got %d %s, want %d", r.status, r.body, tc.status)
			}
		})
	}

	// Verify compute failure maps cleanly without leaking internal errors.
	drv.setFailErr(errors.New("internal docker socket secret xyz"))
	failRes := h.request(http.MethodGet, botPath+"/git/repos", nil, owner.AccessToken, nil, false)
	if failRes.status != http.StatusBadGateway || strings.Contains(string(failRes.body), "docker socket") {
		t.Fatalf("unexpected compute failure response: %d %s", failRes.status, failRes.body)
	}
	drv.setFailErr(nil)

	// Stop sandbox and verify persisted turn snapshot remains readable (200, sandboxRunning: false)
	// while live working_tree returns 409.
	if res := h.request(http.MethodPost, botPath+"/environment/stop", nil, owner.AccessToken, nil, true); res.status != http.StatusOK {
		t.Fatalf("stop env=%d %s", res.status, res.body)
	}
	if res := h.request(http.MethodGet, botPath+"/git/changes?scope=working_tree", nil, owner.AccessToken, nil, false); res.status != http.StatusConflict {
		t.Fatalf("stopped working_tree status=%d %s, want 409", res.status, res.body)
	}
	stoppedTurnRes := h.request(http.MethodGet, botPath+"/git/changes?scope=turn&snapshotId="+snapID.String(), nil, owner.AccessToken, nil, false)
	if stoppedTurnRes.status != http.StatusOK {
		t.Fatalf("stopped turn snapshot status=%d %s, want 200", stoppedTurnRes.status, stoppedTurnRes.body)
	}
	var stoppedTurn apigen.GitChangesResponse
	stoppedTurnRes.decode(t, &stoppedTurn)
	if stoppedTurn.SandboxRunning {
		t.Fatalf("expected SandboxRunning=false after stopping sandbox")
	}
}
