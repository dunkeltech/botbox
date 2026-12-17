// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/roletemplates"
	"github.com/google/uuid"
)

func (k *knowledgeHarness) roleTemplate(name, content string) apigen.RoleTemplate {
	k.t.Helper()
	var out apigen.RoleTemplate
	k.call(http.StatusCreated, http.MethodPost, k.base+"/role-templates", map[string]any{"name": name, "content": content}, k.owner, &out)
	return out
}

func (k *knowledgeHarness) wantRole(bot uuid.UUID, description string, template *uuid.UUID, addition string) {
	k.t.Helper()
	var got apigen.Bot
	k.call(http.StatusOK, http.MethodGet, k.base+"/bots/"+bot.String(), nil, k.view, &got)
	if got.Description != description || got.RoleAddition == nil || *got.RoleAddition != addition {
		k.t.Errorf("role = %q, addition %v, want %q, %q", got.Description, got.RoleAddition, description, addition)
	}
	if (got.RoleTemplateId == nil) != (template == nil) || (template != nil && *got.RoleTemplateId != *template) {
		k.t.Errorf("template = %v, want %v", got.RoleTemplateId, template)
	}
}

func TestRoleTemplatesAPI(t *testing.T) {
	k := newKnowledgeHarness(t)
	list := k.base + "/role-templates"
	odoo := k.roleTemplate(" Odoo developer ", "Build modules.\n")
	if odoo.Name != "Odoo developer" || odoo.Content != "Build modules." || odoo.Version != 1 || odoo.UpdatedByName == nil || *odoo.UpdatedByName != "Olga" || len(odoo.Bots) != 0 {
		t.Fatalf("created template = %+v", odoo)
	}
	one := list + "/" + odoo.Id.String()
	bot := k.base + "/bots/" + k.atlas.Id.String()

	// Assigning replaces the bot's own text.
	k.call(http.StatusOK, http.MethodPatch, bot, map[string]any{"description": "My own text"}, k.owner, nil)
	k.call(http.StatusNoContent, http.MethodPost, one+"/assignments", map[string]any{"assign": []any{k.atlas.Id}}, k.admin, nil)
	k.wantRole(k.atlas.Id, "Build modules.", &odoo.Id, "")
	k.call(http.StatusOK, http.MethodPatch, bot, map[string]any{"roleAddition": " Own IMAP. "}, k.owner, nil)
	k.wantRole(k.atlas.Id, "Build modules.\n\nOwn IMAP.", &odoo.Id, "Own IMAP.")

	// An edit reaches the bot and keeps its addition.
	edit := map[string]any{"version": 1, "name": "Odoo developer", "content": "Test first."}
	var updated apigen.RoleTemplate
	k.call(http.StatusOK, http.MethodPatch, one, edit, k.admin, &updated)
	if updated.Version != 2 || len(updated.Bots) != 1 || updated.Bots[0].Id != k.atlas.Id || updated.Bots[0].RoleAddition != "Own IMAP." {
		t.Fatalf("updated template = %+v", updated)
	}
	k.wantRole(k.atlas.Id, "Test first.\n\nOwn IMAP.", &odoo.Id, "Own IMAP.")
	k.wantCode(http.StatusConflict, "role_template.version_conflict", http.MethodPatch, one, edit, k.owner)

	// Changing an unrelated field keeps the link.
	k.call(http.StatusOK, http.MethodPatch, bot, map[string]any{"name": "Atlas II"}, k.owner, nil)
	k.wantRole(k.atlas.Id, "Test first.\n\nOwn IMAP.", &odoo.Id, "Own IMAP.")

	// Too long together: neither the template nor the bot may change.
	k.wantCode(http.StatusConflict, "role_template.role_too_long", http.MethodPatch, one, map[string]any{"version": 2, "name": "Odoo developer", "content": strings.Repeat("t", 4000)}, k.owner)
	k.wantCode(http.StatusConflict, "role_template.role_too_long", http.MethodPatch, bot, map[string]any{"roleAddition": strings.Repeat("t", 3999)}, k.owner)
	k.wantRole(k.atlas.Id, "Test first.\n\nOwn IMAP.", &odoo.Id, "Own IMAP.")

	// Switching templates keeps the addition.
	ops := k.roleTemplate("Ops", "Watch servers.")
	k.call(http.StatusNoContent, http.MethodPost, list+"/"+ops.Id.String()+"/assignments", map[string]any{"assign": []any{k.atlas.Id}}, k.owner, nil)
	k.wantRole(k.atlas.Id, "Watch servers.\n\nOwn IMAP.", &ops.Id, "Own IMAP.")
	// A stale dialog must not take the new template away.
	k.call(http.StatusNoContent, http.MethodPost, one+"/assignments", map[string]any{"unassign": []any{k.atlas.Id}}, k.owner, nil)
	k.wantRole(k.atlas.Id, "Watch servers.\n\nOwn IMAP.", &ops.Id, "Own IMAP.")

	// Deleting keeps the complete text as the bot's own role.
	k.call(http.StatusNoContent, http.MethodDelete, list+"/"+ops.Id.String(), nil, k.owner, nil)
	k.wantRole(k.atlas.Id, "Watch servers.\n\nOwn IMAP.", nil, "")
	k.call(http.StatusOK, http.MethodPatch, bot, map[string]any{"roleTemplateId": odoo.Id}, k.owner, nil)
	k.call(http.StatusNoContent, http.MethodPost, one+"/assignments", map[string]any{"unassign": []any{k.atlas.Id}}, k.owner, nil)
	k.wantRole(k.atlas.Id, "", nil, "")

	var leaked int
	if err := k.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action LIKE 'role_template.%' AND (metadata::text LIKE '%Odoo%' OR metadata::text LIKE '%Test first%')`).Scan(&leaked); err != nil || leaked != 0 {
		t.Errorf("audit entries with template text = %d %v, want 0", leaked, err)
	}
}

func TestBotRoleTemplateFields(t *testing.T) {
	k := newKnowledgeHarness(t)
	odoo := k.roleTemplate("Odoo developer", "Build modules.")
	create := func(extra map[string]any) map[string]any {
		body := map[string]any{"name": "Nimbus", "avatarSeed": "nimbus-k", "llmMode": "cli", "llmProvider": "openrouter", "llmModel": "openrouter/fixture"}
		for key, value := range extra {
			body[key] = value
		}
		return body
	}
	var nimbus apigen.Bot
	k.call(http.StatusCreated, http.MethodPost, k.base+"/bots", create(map[string]any{"roleTemplateId": odoo.Id, "roleAddition": "Own mail."}), k.member, &nimbus)
	k.wantRole(nimbus.Id, "Build modules.\n\nOwn mail.", &odoo.Id, "Own mail.")

	linked, own := k.base+"/bots/"+nimbus.Id.String(), k.base+"/bots/"+k.atlas.Id.String()
	for name, tc := range map[string]struct {
		status             int
		code, method, path string
		body               map[string]any
	}{
		"create: description and template":    {400, "validation_error", http.MethodPost, k.base + "/bots", create(map[string]any{"roleTemplateId": odoo.Id, "description": "x"})},
		"create: addition without template":   {400, "validation_error", http.MethodPost, k.base + "/bots", create(map[string]any{"roleAddition": "x"})},
		"create: unknown template":            {404, "role_template.not_found", http.MethodPost, k.base + "/bots", create(map[string]any{"roleTemplateId": uuid.New()})},
		"create: long description":            {400, "validation_error", http.MethodPost, k.base + "/bots", create(map[string]any{"description": strings.Repeat("ä", 4001)})},
		"update: description of a linked bot": {400, "validation_error", http.MethodPatch, linked, map[string]any{"description": "Build modules."}},
		"update: clear and template":          {400, "validation_error", http.MethodPatch, linked, map[string]any{"clearRoleTemplate": true, "roleTemplateId": odoo.Id}},
		"update: clear and addition":          {400, "validation_error", http.MethodPatch, linked, map[string]any{"clearRoleTemplate": true, "roleAddition": "x"}},
		"update: secret in addition":          {400, "role_template.secret_rejected", http.MethodPatch, linked, map[string]any{"roleAddition": "ghp_1234567890abcdefghij"}},
		"update: NUL in addition":             {400, "validation_error", http.MethodPatch, linked, map[string]any{"roleAddition": "a\x00b"}},
		"update: addition without template":   {400, "validation_error", http.MethodPatch, own, map[string]any{"roleAddition": "x"}},
		"update: unknown template":            {404, "role_template.not_found", http.MethodPatch, own, map[string]any{"roleTemplateId": uuid.New()}},
	} {
		t.Run(name, func(t *testing.T) { k.wantCode(tc.status, tc.code, tc.method, tc.path, tc.body, k.owner) })
	}
	k.wantRole(nimbus.Id, "Build modules.\n\nOwn mail.", &odoo.Id, "Own mail.")

	// Detaching keeps the text, and 4000 characters may take more than 4000 bytes.
	k.call(http.StatusOK, http.MethodPatch, linked, map[string]any{"clearRoleTemplate": true}, k.member, nil)
	k.wantRole(nimbus.Id, "Build modules.\n\nOwn mail.", nil, "")
	k.call(http.StatusOK, http.MethodPatch, linked, map[string]any{"roleTemplateId": odoo.Id}, k.member, nil)
	long := strings.Repeat("ä", 4000)
	k.call(http.StatusOK, http.MethodPatch, linked, map[string]any{"clearRoleTemplate": true, "description": long}, k.member, nil)
	k.wantRole(nimbus.Id, long, nil, "")
}

func TestRoleTemplateRejections(t *testing.T) {
	k := newKnowledgeHarness(t)
	list := k.base + "/role-templates"
	odoo := k.roleTemplate("Odoo developer", "Build modules.")
	k.roleTemplate("Ops", "Watch servers.")
	one := list + "/" + odoo.Id.String()
	assign := one + "/assignments"
	valid := map[string]any{"name": "Reviewer", "content": "Review."}
	edit := map[string]any{"version": 1, "name": "Reviewer", "content": "Review."}

	for name, body := range map[string]map[string]any{
		"empty body": {}, "blank name": {"name": " ", "content": "x"}, "long name": {"name": strings.Repeat("n", 81), "content": "x"},
		"blank content": {"name": "x", "content": " "}, "long content": {"name": "x", "content": strings.Repeat("t", 4001)},
		"wrong type": {"name": 1, "content": "x"},
	} {
		if r := k.request(http.MethodPost, list, body, k.owner, nil, true); r.status != http.StatusBadRequest {
			t.Errorf("create with %s = %d, want 400", name, r.status)
		}
	}
	k.wantCode(400, "role_template.secret_rejected", http.MethodPost, list, map[string]any{"name": "x", "content": "Use ghp_1234567890abcdefghij"}, k.owner)
	k.wantCode(409, "role_template.name_taken", http.MethodPost, list, map[string]any{"name": "ODOO Developer", "content": "x"}, k.owner)
	k.wantCode(409, "role_template.name_taken", http.MethodPatch, one, map[string]any{"version": 1, "name": "ops", "content": "x"}, k.owner)
	k.wantCode(400, "validation_error", http.MethodPatch, one, valid, k.owner)
	k.wantCode(400, "validation_error", http.MethodDelete, list+"/nope", nil, k.owner)
	missing := list + "/" + uuid.NewString()
	k.wantCode(404, "role_template.not_found", http.MethodPatch, missing, edit, k.owner)
	k.wantCode(404, "role_template.not_found", http.MethodDelete, missing, nil, k.owner)
	k.wantCode(404, "role_template.not_found", http.MethodPost, missing+"/assignments", map[string]any{"assign": []any{k.atlas.Id}}, k.owner)

	// Members and viewers read; only owners and admins change templates.
	for _, token := range []string{k.member, k.view} {
		k.call(http.StatusOK, http.MethodGet, list, nil, token, nil)
		k.wantCode(403, "auth.forbidden", http.MethodPost, list, valid, token)
		k.wantCode(403, "auth.forbidden", http.MethodPatch, one, edit, token)
		k.wantCode(403, "auth.forbidden", http.MethodDelete, one, nil, token)
	}

	// Members assign templates to their own bots only, and all or nothing.
	own := createPiBot(t, k.testHarness, k.base, k.member, "Own", "own-k")
	k.wantCode(403, "auth.forbidden", http.MethodPost, assign, map[string]any{"assign": []any{own.Id, k.atlas.Id}}, k.member)
	k.wantRole(own.Id, "", nil, "")
	k.call(http.StatusNoContent, http.MethodPost, assign, map[string]any{"assign": []any{own.Id}}, k.member, nil)
	k.wantRole(own.Id, "Build modules.", &odoo.Id, "")
	k.wantCode(403, "auth.forbidden", http.MethodPost, assign, map[string]any{"unassign": []any{own.Id}}, k.outsider)
	k.wantCode(403, "auth.forbidden", http.MethodPost, assign, map[string]any{"unassign": []any{own.Id}}, k.view)
	tooMany := make([]uuid.UUID, roletemplates.MaxAssignBots+1)
	for i := range tooMany {
		tooMany[i] = uuid.New()
	}
	for name, body := range map[string]map[string]any{
		"nothing": {}, "a bot twice": {"assign": []any{own.Id}, "unassign": []any{own.Id}}, "too many bots": {"assign": tooMany}, "no uuid": {"assign": []any{"Atlas"}},
	} {
		if r := k.request(http.MethodPost, assign, body, k.owner, nil, true); r.status != http.StatusBadRequest {
			t.Errorf("assign %s = %d, want 400", name, r.status)
		}
	}
	k.wantCode(404, "bot.not_found", http.MethodPost, assign, map[string]any{"assign": []any{uuid.New()}}, k.owner)

	// The owner belongs to both workspaces, so only the workspace filter protects
	// the template and the bot here.
	var other uuid.UUID
	if err := k.pool.QueryRow(context.Background(), `SELECT id FROM workspaces WHERE slug = 'k-other'`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	foreign := "/api/workspaces/" + other.String()
	foreignBot := createPiBot(t, k.testHarness, foreign, k.owner, "Foreign", "foreign-k")
	k.wantCode(404, "bot.not_found", http.MethodPost, assign, map[string]any{"assign": []any{foreignBot.Id}}, k.owner)
	k.wantCode(404, "role_template.not_found", http.MethodPatch, foreign+"/bots/"+foreignBot.Id.String(), map[string]any{"roleTemplateId": odoo.Id}, k.owner)
	k.wantCode(404, "role_template.not_found", http.MethodPatch, foreign+"/role-templates/"+odoo.Id.String(), edit, k.owner)
	k.wantCode(404, "role_template.not_found", http.MethodDelete, foreign+"/role-templates/"+odoo.Id.String(), nil, k.owner)
	k.wantCode(404, "workspace.not_found", http.MethodGet, list, nil, k.stranger)
	var none apigen.RoleTemplateList
	k.call(http.StatusOK, http.MethodGet, foreign+"/role-templates", nil, k.owner, &none)
	if len(none.Templates) != 0 {
		t.Errorf("other workspace sees %d templates, want 0", len(none.Templates))
	}

	if _, err := k.pool.Exec(context.Background(), `INSERT INTO role_templates (workspace_id, name, content) SELECT $1, 'T' || n, 'x' FROM generate_series(3, $2::int) n`, k.ws, roletemplates.MaxTemplates); err != nil {
		t.Fatal(err)
	}
	k.wantCode(409, "role_template.limit_reached", http.MethodPost, list, valid, k.owner)
}

// Template edits lock the bots, and bot edits read the template. Run in
// parallel, they must neither deadlock nor leave a bot with an old text.
func TestRoleTemplateParallelChanges(t *testing.T) {
	k := newKnowledgeHarness(t)
	odoo := k.roleTemplate("Odoo developer", "Version 1")
	one := k.base + "/role-templates/" + odoo.Id.String()
	k.call(http.StatusNoContent, http.MethodPost, one+"/assignments", map[string]any{"assign": []any{k.atlas.Id}}, k.owner, nil)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			r := k.request(http.MethodPatch, k.base+"/bots/"+k.atlas.Id.String(), map[string]any{"roleTemplateId": odoo.Id, "roleAddition": fmt.Sprintf("Addition %d", i)}, k.owner, nil, true)
			if r.status != http.StatusOK {
				t.Errorf("bot edit = %d %s", r.status, r.body)
			}
		}()
		go func() {
			defer wg.Done()
			r := k.request(http.MethodPatch, one, map[string]any{"version": i + 1, "name": "Odoo developer", "content": fmt.Sprintf("Version %d", i+2)}, k.admin, nil, true)
			if r.status != http.StatusOK && r.status != http.StatusConflict {
				t.Errorf("template edit = %d %s", r.status, r.body)
			}
		}()
	}
	wg.Wait()
	var role, content, addition string
	if err := k.pool.QueryRow(context.Background(), `SELECT b.description, t.content, b.role_addition FROM bots b JOIN role_templates t ON t.id = b.role_template_id WHERE b.id = $1`, k.atlas.Id).Scan(&role, &content, &addition); err != nil {
		t.Fatal(err)
	}
	if role != roletemplates.Compose(content, addition) {
		t.Errorf("role = %q, want template %q with addition %q", role, content, addition)
	}
}
