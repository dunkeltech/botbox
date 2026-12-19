// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/google/uuid"
)

// lineBody is the default line of the design with one bot per role.
func lineBody(name string, lead, dev, reviewer uuid.UUID) map[string]any {
	return map[string]any{
		"name": name, "gitProvider": "gitlab", "gitOrigin": buildlines.PublicGitLab, "projectPath": "odoo/addons", "leadBotId": lead,
		"runTimeLimitMinutes": 480, "maxParallelRuns": 2,
		"roles": []any{
			map[string]any{"key": "lead", "name": "Lead", "botIds": []any{lead}},
			map[string]any{"key": "dev", "name": "Developer", "botIds": []any{dev}},
			map[string]any{"key": "review", "name": "Reviewer", "botIds": []any{reviewer}},
		},
		"steps": []any{
			map[string]any{"key": "plan", "name": "Plan", "kind": "bot", "role": "lead", "instructions": "Write criteria.", "onFail": "plan", "maxAttempts": 2,
				"gates": []any{map[string]any{"type": "criteria_complete"}, map[string]any{"type": "human_approval"}}},
			map[string]any{"key": "build", "name": "Build", "kind": "bot", "role": "dev", "instructions": "Build it.", "onFail": "build", "maxAttempts": 3,
				"gates": []any{map[string]any{"type": "merge_request_open"}, map[string]any{"type": "ci_jobs", "jobs": []any{"test"}}, map[string]any{"type": "coverage", "minPercent": 80}}},
			map[string]any{"key": "review", "name": "Review", "kind": "bot", "role": "review", "instructions": "Check it.", "onFail": "build", "maxAttempts": 3,
				"gates": []any{map[string]any{"type": "bot_review"}}},
			map[string]any{"key": "merge", "name": "Merge", "kind": "merge", "instructions": "", "onFail": "build", "maxAttempts": 1,
				"gates": []any{map[string]any{"type": "human_approval"}}},
		},
	}
}

type lineHarness struct {
	*knowledgeHarness
	nimbus, kobold apigen.Bot
	memberBots     [3]apigen.Bot
	memberID       uuid.UUID
}

func newLineHarness(t *testing.T, opts ...harnessOpts) *lineHarness {
	k := newKnowledgeHarness(t, opts...)
	l := &lineHarness{knowledgeHarness: k}
	l.nimbus = createPiBot(t, k.testHarness, k.base, k.owner, "Nimbus", "nimbus-l")
	l.kobold = createPiBot(t, k.testHarness, k.base, k.owner, "Kobold", "kobold-l")
	for i, name := range []string{"Ferrit", "Tilda", "Quarz"} {
		l.memberBots[i] = createPiBot(t, k.testHarness, k.base, k.member, name, strings.ToLower(name)+"-l")
	}
	if err := k.pool.QueryRow(context.Background(), `SELECT id FROM users WHERE email = 'k-member@example.com'`).Scan(&l.memberID); err != nil {
		t.Fatal(err)
	}
	return l
}

func (l *lineHarness) create(token string, body map[string]any) apigen.BuildLine {
	l.t.Helper()
	var out apigen.BuildLine
	l.call(http.StatusCreated, http.MethodPost, l.base+"/build-lines", body, token, &out)
	return out
}

func (l *lineHarness) chatMembers(chat uuid.UUID) map[uuid.UUID]string {
	l.t.Helper()
	rows, err := l.pool.Query(context.Background(), `SELECT member_id, member_type || ':' || role_text FROM conversation_members WHERE conversation_id = $1`, chat)
	if err != nil {
		l.t.Fatal(err)
	}
	defer rows.Close()
	out := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var kind string
		if err := rows.Scan(&id, &kind); err != nil {
			l.t.Fatal(err)
		}
		out[id] = kind
	}
	return out
}

func TestBuildLinesAPI(t *testing.T) {
	l := newLineHarness(t)
	body := lineBody(" Feature delivery ", l.atlas.Id, l.nimbus.Id, l.kobold.Id)
	body["memberUserIds"] = []any{l.memberID}
	line := l.create(l.owner, body)
	// Without an access token bot.Box cannot check gates, so the line waits.
	if line.Name != "Feature delivery" || line.Version != 1 || line.Ready || line.LeadBotId == nil || *line.LeadBotId != l.atlas.Id ||
		len(line.Roles) != 3 || len(line.Roles[1].Bots) != 1 || line.Roles[1].Bots[0].Id != l.nimbus.Id || len(line.Steps) != 4 {
		t.Fatalf("created line = %+v", line)
	}
	if gates := line.Steps[1].Gates; gates[1].Jobs == nil || (*gates[1].Jobs)[0] != "test" || gates[2].MinPercent == nil || *gates[2].MinPercent != 80 {
		t.Errorf("build gates = %+v", gates)
	}

	// The chat holds all bots with their role, the caller and the named person,
	// and asks before protected pushes.
	members := l.chatMembers(line.ConversationId)
	if len(members) != 5 || members[l.nimbus.Id] != "bot:Developer" || members[l.memberID] != "user:" {
		t.Errorf("chat members = %v", members)
	}
	var name, ask string
	var talk bool
	if err := l.pool.QueryRow(context.Background(), `SELECT name, bot_talk, ask_before::text FROM conversations WHERE id = $1`, line.ConversationId).Scan(&name, &talk, &ask); err != nil ||
		name != "feature-delivery" || !talk || !strings.Contains(ask, "push_protected") {
		t.Errorf("chat = %q %v %q %v", name, talk, ask, err)
	}

	// Everyone in the workspace reads lines.
	var list apigen.BuildLineList
	l.call(http.StatusOK, http.MethodGet, l.base+"/build-lines", nil, l.view, &list)
	if len(list.Lines) != 1 || list.Lines[0].Id != line.Id {
		t.Errorf("list = %+v", list)
	}

	// An update replaces the team. A new bot joins the chat, a removed one stays.
	one := l.base + "/build-lines/" + line.Id.String()
	update := lineBody("Feature delivery", l.atlas.Id, l.kobold.Id, l.nimbus.Id)
	update["version"] = 1
	update["steps"].([]any)[1].(map[string]any)["split"] = true
	update["autoLabel"] = " bot-ready "
	var updated apigen.BuildLine
	l.call(http.StatusOK, http.MethodPut, one, update, l.admin, &updated)
	if updated.Version != 2 || updated.Roles[1].Bots[0].Id != l.kobold.Id || updated.Steps[1].Split == nil || !*updated.Steps[1].Split || updated.Steps[0].Split != nil {
		t.Errorf("updated line = %+v", updated)
	}
	if line.AutoLabel != nil || updated.AutoLabel == nil || *updated.AutoLabel != "bot-ready" {
		t.Errorf("label = %v, then %v", line.AutoLabel, updated.AutoLabel)
	}
	l.wantCode(http.StatusConflict, "build_line.version_conflict", http.MethodPut, one, update, l.owner)

	// The chat of a line keeps its bots and cannot be deleted.
	group := l.base + "/groups/" + line.ConversationId.String()
	l.wantCode(http.StatusConflict, "group.build_line", http.MethodDelete, group, nil, l.owner)
	shrink := newGroupBody(uuid.Nil, "feature-delivery", l.atlas.Id, []any{groupBot(l.atlas.Id, "lead")})
	delete(shrink, "id")
	l.wantCode(http.StatusConflict, "group.build_line_bots", http.MethodPatch, group, shrink, l.owner)

	// A deleted bot leaves the line, which is then not ready.
	l.call(http.StatusNoContent, http.MethodDelete, l.base+"/bots/"+l.kobold.Id.String(), nil, l.owner, nil)
	var after apigen.BuildLine
	l.call(http.StatusOK, http.MethodGet, one, nil, l.member, &after)
	if after.Ready || len(after.Roles[1].Bots) != 0 {
		t.Errorf("line after bot delete = %+v", after)
	}

	// Deleting the line keeps the chat.
	l.call(http.StatusNoContent, http.MethodDelete, one, nil, l.owner, nil)
	l.wantCode(http.StatusNotFound, "build_line.not_found", http.MethodGet, one, nil, l.owner)
	l.call(http.StatusOK, http.MethodGet, group, nil, l.owner, nil)
	l.call(http.StatusNoContent, http.MethodDelete, group, nil, l.owner, nil)

	var leaked int
	if err := l.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action LIKE 'build_line.%' AND metadata::text LIKE '%Feature%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Errorf("audit entries with the line name = %d %v, want 0", leaked, err)
	}
}

func TestBuildLinePermissions(t *testing.T) {
	l := newLineHarness(t)
	own := lineBody("Member line", l.memberBots[0].Id, l.memberBots[1].Id, l.memberBots[2].Id)
	list := l.base + "/build-lines"

	// Members use only bots they manage, viewers create nothing.
	l.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, list, lineBody("Foreign bots", l.memberBots[0].Id, l.memberBots[1].Id, l.nimbus.Id), l.member)
	l.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPost, list, own, l.view)
	line := l.create(l.member, own)
	one := list + "/" + line.Id.String()
	edit := lineBody("Member line", l.memberBots[0].Id, l.memberBots[1].Id, l.memberBots[2].Id)
	edit["version"] = 1

	// Another member may not change it, a viewer neither, an admin may.
	for _, token := range []string{l.outsider, l.view} {
		if r := l.request(http.MethodPut, one, edit, token, nil, true); r.status != http.StatusForbidden {
			t.Errorf("PUT by %s = %d %s, want 403", token[:8], r.status, r.body)
		}
		if r := l.request(http.MethodDelete, one, nil, token, nil, true); r.status != http.StatusForbidden {
			t.Errorf("DELETE = %d %s, want 403", r.status, r.body)
		}
	}
	// An admin may add an owner's bot; the member may then keep it but not add another.
	edit["roles"].([]any)[2].(map[string]any)["botIds"] = []any{l.memberBots[2].Id, l.nimbus.Id}
	l.call(http.StatusOK, http.MethodPut, one, edit, l.admin, nil)
	edit["version"] = 2
	l.call(http.StatusOK, http.MethodPut, one, edit, l.member, nil)
	edit["version"] = 3
	edit["roles"].([]any)[2].(map[string]any)["botIds"] = []any{l.memberBots[2].Id, l.nimbus.Id, l.kobold.Id}
	l.wantCode(http.StatusForbidden, "auth.forbidden", http.MethodPut, one, edit, l.member)

	// Other workspaces see nothing and cannot use foreign bots.
	l.wantCode(http.StatusNotFound, "workspace.not_found", http.MethodGet, one, nil, l.stranger)
	l.wantCode(http.StatusNotFound, "workspace.not_found", http.MethodDelete, one, nil, l.stranger)
	var other uuid.UUID
	if err := l.pool.QueryRow(context.Background(), `SELECT id FROM workspaces WHERE slug = 'k-other'`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	foreign := "/api/workspaces/" + other.String()
	l.wantCode(http.StatusNotFound, "build_line.not_found", http.MethodGet, foreign+"/build-lines/"+line.Id.String(), nil, l.owner)
	l.wantCode(http.StatusNotFound, "build_line.not_found", http.MethodDelete, foreign+"/build-lines/"+line.Id.String(), nil, l.owner)
	foreignBot := createPiBot(t, l.testHarness, foreign, l.owner, "Foreign", "foreign-l")
	l.wantCode(http.StatusNotFound, "bot.not_found", http.MethodPost, list, lineBody("Foreign", l.atlas.Id, l.nimbus.Id, foreignBot.Id), l.owner)
	var none apigen.BuildLineList
	l.call(http.StatusOK, http.MethodGet, foreign+"/build-lines", nil, l.owner, &none)
	if len(none.Lines) != 0 {
		t.Errorf("other workspace sees %d lines, want 0", len(none.Lines))
	}
}

func TestBuildLineRejections(t *testing.T) {
	l := newLineHarness(t)
	list := l.base + "/build-lines"
	valid := func() map[string]any { return lineBody("Line", l.atlas.Id, l.nimbus.Id, l.kobold.Id) }
	with := func(key string, value any) map[string]any {
		b := valid()
		b[key] = value
		return b
	}
	steps := func(change func([]any)) map[string]any {
		b := valid()
		change(b["steps"].([]any))
		return b
	}
	for name, tc := range map[string]struct {
		status int
		code   string
		body   map[string]any
	}{
		"empty body":            {400, "validation_error", map[string]any{}},
		"long name":             {400, "validation_error", with("name", strings.Repeat("n", 81))},
		"unknown GitLab":        {400, "validation_error", with("gitOrigin", "https://git.example.com:443")},
		"bad project path":      {400, "validation_error", with("projectPath", "addons")},
		"lead outside the line": {400, "validation_error", with("leadBotId", uuid.New())},
		"short time limit":      {400, "validation_error", with("runTimeLimitMinutes", 5)},
		"two labels":            {400, "validation_error", with("autoLabel", "bot,ready")},
		"blank label":           {400, "validation_error", with("autoLabel", " ")},
		"long label":            {400, "validation_error", with("autoLabel", strings.Repeat("l", 101))},
		"secret as label":       {400, "build_line.secret_rejected", with("autoLabel", "ghp_1234567890abcdefghij")},
		"wrong type":            {400, "validation_error", with("maxParallelRuns", "two")},
		"unknown bot":           {404, "bot.not_found", lineBody("Line", l.atlas.Id, uuid.New(), l.kobold.Id)},
		"unknown person":        {400, "validation_error", with("memberUserIds", []any{uuid.New()})},
		"self review":           {400, "validation_error", steps(func(s []any) { s[2].(map[string]any)["role"] = "dev" })},
		"split review":          {400, "validation_error", steps(func(s []any) { s[2].(map[string]any)["split"] = true })},
		"gate jumps forward":    {400, "validation_error", steps(func(s []any) { s[1].(map[string]any)["onFail"] = "review" })},
		"merge without person":  {400, "validation_error", steps(func(s []any) { s[3].(map[string]any)["gates"] = []any{} })},
		"secret in instruction": {400, "build_line.secret_rejected", steps(func(s []any) { s[1].(map[string]any)["instructions"] = "Push with ghp_1234567890abcdefghij" })},
	} {
		t.Run(name, func(t *testing.T) {
			r := l.request(http.MethodPost, list, tc.body, l.owner, nil, true)
			if r.status != tc.status || memErrCode(t, r.body) != tc.code {
				t.Errorf("POST = %d %s, want %d %s", r.status, r.body, tc.status, tc.code)
			}
		})
	}
	// An ACP bot cannot call the build tools.
	if _, err := l.pool.Exec(context.Background(), `UPDATE bots SET llm_provider = 'google-acp' WHERE id = $1`, l.kobold.Id); err != nil {
		t.Fatal(err)
	}
	l.wantCode(400, "validation_error", http.MethodPost, list, valid(), l.owner)
	if _, err := l.pool.Exec(context.Background(), `UPDATE bots SET llm_provider = 'openrouter' WHERE id = $1`, l.kobold.Id); err != nil {
		t.Fatal(err)
	}
	l.wantCode(400, "validation_error", http.MethodGet, list+"/nope", nil, l.owner)
	l.wantCode(404, "build_line.not_found", http.MethodPut, list+"/"+uuid.NewString(), with("version", 1), l.owner)

	// Nothing of a rejected line stays behind, not even its chat.
	var chats int
	if err := l.pool.QueryRow(context.Background(), `SELECT count(*) FROM conversations WHERE name = 'line'`).Scan(&chats); err != nil || chats != 0 {
		t.Errorf("chats of rejected lines = %d %v, want 0", chats, err)
	}

	l.create(l.owner, valid())
	l.wantCode(409, "build_line.name_taken", http.MethodPost, list, with("name", "LINE"), l.owner)
	if _, err := l.pool.Exec(context.Background(), `WITH c AS (
			INSERT INTO conversations (id, workspace_id, type, name)
			SELECT gen_random_uuid(), $1, 'group', 'filler' FROM generate_series(2, $2::int)
			RETURNING id, workspace_id
		)
		INSERT INTO build_lines (workspace_id, conversation_id, name, git_origin, project_path, definition, run_time_limit_minutes, max_parallel_runs)
		SELECT workspace_id, id, 'Filler ' || id, 'https://gitlab.com:443', 'a/b', '{"roles":[],"steps":[]}', 60, 1 FROM c`, l.ws, buildlines.MaxLines); err != nil {
		t.Fatal(err)
	}
	l.wantCode(409, "build_line.limit_reached", http.MethodPost, list, with("name", "One more"), l.owner)
}
