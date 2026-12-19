// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/google/uuid"
)

func addMembersBody(members ...any) map[string]any { return map[string]any{"members": members} }

func TestAddGroupMembersAuthorization(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova")
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	outsider, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "other@example.com", "admin", "Other", "CorrectHorse123!")
	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)

	for _, tc := range []struct {
		name, token string
		status      int
		csrf        bool
	}{
		{"unauthenticated", "", http.StatusUnauthorized, true},
		{"csrf", owner.AccessToken, http.StatusForbidden, false},
		{"viewer", viewer.AccessToken, http.StatusForbidden, true},
		// Workspace admins cannot let themselves into a group they are not in.
		{"non-member admin", outsider.AccessToken, http.StatusNotFound, true},
		{"member", member.AccessToken, http.StatusOK, true},
		{"admin", admin.AccessToken, http.StatusOK, true},
		{"owner", owner.AccessToken, http.StatusOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := createGroup(t, h, base, owner.AccessToken, groupSettings{name: "Launch", lead: atlas.Id, turnLimit: 20, members: []any{
				groupBot(atlas.Id, "lead"), groupUser(admin.User.Id, ""), groupUser(member.User.Id, ""), groupUser(viewer.User.Id, ""),
			}})
			path := "/groups/" + group.Id.String() + "/members"
			body := addMembersBody(groupBot(nova.Id, "reviewer"), groupUser(outsider.User.Id, ""))
			if r := h.request(http.MethodPost, "/api/workspaces/"+otherWS.Id.String()+path, body, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
				t.Fatalf("cross workspace=%d %s", r.status, r.body)
			}
			r := h.request(http.MethodPost, base+path, body, tc.token, nil, tc.csrf)
			if r.status != tc.status {
				t.Fatalf("add=%d want=%d %s", r.status, tc.status, r.body)
			}
			want := 5
			if tc.status == http.StatusOK {
				want = 7
			}
			if got := getGroup(t, h, base, owner.AccessToken, group.Id); len(got.Members) != want {
				t.Fatalf("members=%d want=%d", len(got.Members), want)
			}
		})
	}
	for _, tc := range []struct {
		id     string
		status int
	}{
		{"invalid", http.StatusBadRequest},
		{uuid.NewString(), http.StatusNotFound},
	} {
		if r := h.request(http.MethodPost, base+"/groups/"+tc.id+"/members", addMembersBody(groupBot(nova.Id, "")), owner.AccessToken, nil, true); r.status != tc.status {
			t.Fatalf("id=%s status=%d want=%d", tc.id, r.status, tc.status)
		}
	}
	opened := h.request(http.MethodPost, base+"/bots/"+atlas.Id.String()+"/dm", nil, owner.AccessToken, nil, true)
	var dm apigen.ChatConversation
	opened.decode(t, &dm)
	if r := h.request(http.MethodPost, base+"/groups/"+dm.Id.String()+"/members", addMembersBody(groupBot(nova.Id, "")), owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Fatalf("dm through group route=%d %s", r.status, r.body)
	}
}

func TestAddedGroupMembersTakePartInTheChat(t *testing.T) {
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova")
	late, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "late@example.com", "member", "Late", "CorrectHorse123!")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{name: "Launch", lead: atlas.Id, turnLimit: 20, members: []any{groupBot(atlas.Id, "lead")}})
	path := base + "/groups/" + group.Id.String()

	postGroup(t, h, base, owner.AccessToken, group.Id, "before they joined")
	postGroup(t, h, base, owner.AccessToken, group.Id, "@Nova are you here?")
	for _, job := range queue.jobs {
		if job.BotID == nova.Id {
			t.Fatal("a bot outside the group was queued")
		}
	}

	body := addMembersBody(groupBot(nova.Id, "reviewer"), groupUser(late.User.Id, "writer"))
	r := h.request(http.MethodPost, path+"/members", body, owner.AccessToken, nil, true)
	if r.status != http.StatusOK {
		t.Fatalf("add=%d %s", r.status, r.body)
	}
	var updated apigen.Group
	r.decode(t, &updated)
	if len(updated.Members) != 4 || findGroupMember(t, updated.Members, nova.Id).RoleText != "reviewer" || findGroupMember(t, updated.Members, late.User.Id).RoleText != "writer" {
		t.Fatalf("members=%s", r.body)
	}
	if updated.LeadBotId == nil || *updated.LeadBotId != atlas.Id || findGroupMember(t, updated.Members, atlas.Id).RoleText != "lead" {
		t.Fatalf("adding changed the lead: %s", r.body)
	}

	if !historyHas(groupHistory(t, h, base, late.AccessToken, group.Id), "before they joined") {
		t.Fatal("new member cannot read the history")
	}
	if got := getGroup(t, h, base, late.AccessToken, group.Id); got.Unread != 0 {
		t.Fatalf("old messages are unread for the new member: %d", got.Unread)
	}
	postGroup(t, h, base, owner.AccessToken, group.Id, "@Nova please review")
	if last := queue.jobs[len(queue.jobs)-1]; last.BotID != nova.Id {
		t.Fatalf("mentioned new bot was not queued: %#v", queue.jobs)
	}
	if got := getGroup(t, h, base, late.AccessToken, group.Id); got.Unread != 1 {
		t.Fatalf("unread after joining=%d", got.Unread)
	}

	// A repeated request must not change roles, read cursors or the audit log.
	again := addMembersBody(groupBot(nova.Id, "changed"), groupUser(late.User.Id, "changed"), groupUser(owner.User.Id, "changed"))
	if r = h.request(http.MethodPost, path+"/members", again, late.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("repeat=%d %s", r.status, r.body)
	}
	r.decode(t, &updated)
	if len(updated.Members) != 4 || findGroupMember(t, updated.Members, nova.Id).RoleText != "reviewer" || updated.Unread != 1 {
		t.Fatalf("repeat changed the group: %s", r.body)
	}
	var audits int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE workspace_id=$1 AND target_id=$2 AND action='group.members_added'
		AND actor_user_id=$3 AND jsonb_array_length(metadata->'members')=2`, ws, group.Id, owner.User.Id).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audits=%d err=%v", audits, err)
	}
}

func TestAddGroupMembersRejectsInvalidInput(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova")
	other := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	var otherWS apigen.WorkspaceSummary
	other.decode(t, &otherWS)
	foreignBot := createPiBot(t, h, "/api/workspaces/"+otherWS.Id.String(), owner.AccessToken, "Foreign", "foreign")
	foreignUser, _ := h.inviteAndAcceptNewUser(owner.AccessToken, otherWS.Id, "eve@other.com", "member", "Eve", "CorrectHorse123!")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{name: "Launch", lead: atlas.Id, turnLimit: 20, members: []any{groupBot(atlas.Id, "lead")}})
	path := base + "/groups/" + group.Id.String() + "/members"
	tooMany := make([]any, 51)
	for i := range tooMany {
		tooMany[i] = groupBot(uuid.New(), "")
	}

	for name, body := range map[string]any{
		"missing":        map[string]any{},
		"null":           map[string]any{"members": nil},
		"empty":          addMembersBody(),
		"wrong shape":    map[string]any{"members": "Nova"},
		"unknown type":   addMembersBody(map[string]any{"type": "team", "id": nova.Id, "roleText": ""}),
		"missing id":     addMembersBody(map[string]any{"type": "bot", "roleText": ""}),
		"name as id":     addMembersBody(map[string]any{"type": "bot", "id": "Nova", "roleText": ""}),
		"long role":      addMembersBody(groupBot(nova.Id, strings.Repeat("r", 101))),
		"duplicate":      addMembersBody(groupBot(nova.Id, ""), groupBot(nova.Id, "")),
		"too many":       addMembersBody(tooMany...),
		"unknown bot":    addMembersBody(groupBot(uuid.New(), "")),
		"foreign bot":    addMembersBody(groupBot(foreignBot.Id, "")),
		"foreign user":   addMembersBody(groupUser(foreignUser.User.Id, "")),
		"bot id as user": addMembersBody(groupUser(nova.Id, "")),
		// One bad entry must not leave the valid ones behind.
		"partly valid": addMembersBody(groupBot(nova.Id, ""), groupBot(foreignBot.Id, "")),
	} {
		if r := h.request(http.MethodPost, path, body, owner.AccessToken, nil, true); r.status != http.StatusBadRequest {
			t.Errorf("%s=%d %s", name, r.status, r.body)
		}
	}
	if got := getGroup(t, h, base, owner.AccessToken, group.Id); len(got.Members) != 2 {
		t.Fatalf("a rejected request added members: %s", mustJSON(got))
	}
}

func TestAddGroupMembersLimitAndStorageFailure(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova")
	scout := createPiBot(t, h, base, owner.AccessToken, "Scout", "scout")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{name: "Launch", lead: atlas.Id, turnLimit: 20, members: []any{groupBot(atlas.Id, "lead")}})
	path := base + "/groups/" + group.Id.String() + "/members"
	ctx := context.Background()

	if _, err := h.pool.Exec(ctx, `CREATE FUNCTION reject_group_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'private dependency detail'; END $$;
		CREATE TRIGGER reject_group_audit BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION reject_group_audit()`); err != nil {
		t.Fatal(err)
	}
	failed := h.request(http.MethodPost, path, addMembersBody(groupBot(nova.Id, "")), owner.AccessToken, nil, true)
	if failed.status != http.StatusServiceUnavailable || strings.Contains(string(failed.body), "private dependency detail") {
		t.Fatalf("failure=%d %s", failed.status, failed.body)
	}
	if got := getGroup(t, h, base, owner.AccessToken, group.Id); len(got.Members) != 2 {
		t.Fatalf("member added without an audit entry: %s", mustJSON(got))
	}
	if _, err := h.pool.Exec(ctx, `DROP TRIGGER reject_group_audit ON audit_log`); err != nil {
		t.Fatal(err)
	}

	// Fill the group to 49 of 50 members.
	if _, err := h.pool.Exec(ctx, `WITH people AS (
			INSERT INTO users(email, password_hash, display_name)
			SELECT 'person' || n || '@example.com', 'fixture', 'Person ' || n FROM generate_series(1, 47) n RETURNING id
		) INSERT INTO workspace_members(workspace_id, user_id, role) SELECT $1, id, 'member' FROM people`, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(ctx, `INSERT INTO conversation_members(workspace_id, conversation_id, member_type, member_id)
		SELECT $1, $2, 'user', user_id FROM workspace_members WHERE workspace_id=$1 AND user_id <> $3`, ws, group.Id, owner.User.Id); err != nil {
		t.Fatal(err)
	}
	r := h.request(http.MethodPost, path, addMembersBody(groupBot(nova.Id, ""), groupBot(scout.Id, "")), owner.AccessToken, nil, true)
	if r.status != http.StatusConflict || r.errorCode(t) != "group.member_limit" {
		t.Fatalf("over the limit=%d %s", r.status, r.body)
	}
	if got := getGroup(t, h, base, owner.AccessToken, group.Id); len(got.Members) != 49 {
		t.Fatalf("members after rejected add=%d", len(got.Members))
	}
	for range 2 {
		// The second call names an existing member, so a full group accepts it.
		if r = h.request(http.MethodPost, path, addMembersBody(groupBot(nova.Id, "")), owner.AccessToken, nil, true); r.status != http.StatusOK {
			t.Fatalf("last seat=%d %s", r.status, r.body)
		}
	}
	if r = h.request(http.MethodPost, path, addMembersBody(groupBot(scout.Id, "")), owner.AccessToken, nil, true); r.status != http.StatusConflict {
		t.Fatalf("full group=%d %s", r.status, r.body)
	}
}

func TestGroupSettingsKeepMembersAddedMeanwhile(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{name: "Launch", lead: atlas.Id, turnLimit: 20, members: []any{groupBot(atlas.Id, "lead")}})
	path := base + "/groups/" + group.Id.String()

	settings := newGroupBody(group.Id, "Launch", nova.Id, nil)
	delete(settings, "id")
	delete(settings, "members")
	if r := h.request(http.MethodPatch, path, settings, owner.AccessToken, nil, true); r.status != http.StatusBadRequest {
		t.Fatalf("lead outside the group=%d %s", r.status, r.body)
	}
	if r := h.request(http.MethodPost, path+"/members", addMembersBody(groupBot(nova.Id, "reviewer")), owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("add=%d %s", r.status, r.body)
	}
	settings["turnLimit"] = 7
	if r := h.request(http.MethodPatch, path, settings, owner.AccessToken, nil, true); r.status != http.StatusOK {
		t.Fatalf("settings=%d %s", r.status, r.body)
	}
	got := getGroup(t, h, base, owner.AccessToken, group.Id)
	if got.TurnLimit != 7 || got.LeadBotId == nil || *got.LeadBotId != nova.Id || len(got.Members) != 3 || findGroupMember(t, got.Members, nova.Id).RoleText != "reviewer" {
		t.Fatalf("group=%s", mustJSON(got))
	}
	delete(settings, "leadBotId")
	if r := h.request(http.MethodPatch, path, settings, owner.AccessToken, nil, true); r.status != http.StatusBadRequest {
		t.Fatalf("missing lead=%d %s", r.status, r.body)
	}
}

func TestAddGroupMembersAfterCallerWasRemoved(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{name: "Launch", lead: atlas.Id, turnLimit: 20, members: []any{groupBot(atlas.Id, "lead"), groupUser(member.User.Id, "")}})

	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(ctx, `SELECT id FROM conversations WHERE workspace_id=$1 AND id=$2 FOR UPDATE`, ws, group.Id); err != nil {
		t.Fatal(err)
	}
	done := make(chan apiResponse, 1)
	go func() {
		done <- h.request(http.MethodPost, base+"/groups/"+group.Id.String()+"/members", addMembersBody(groupBot(nova.Id, "")), member.AccessToken, nil, true)
	}()
	// Wait for the actual database lock, not for an assumed execution delay.
	for waiting := false; !waiting; {
		if err = h.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '-- name: GetGroupForUpdate%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = tx.Exec(ctx, `DELETE FROM conversation_members WHERE workspace_id=$1 AND conversation_id=$2 AND member_id=$3`, ws, group.Id, member.User.Id); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.status != http.StatusNotFound {
			t.Fatalf("removed caller=%d %s", r.status, r.body)
		}
	case <-ctx.Done():
		t.Fatal("request did not finish")
	}
	if got := getGroup(t, h, base, owner.AccessToken, group.Id); len(got.Members) != 2 {
		t.Fatalf("removed caller added a member: %s", mustJSON(got))
	}
}
