// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"net/http"
	"testing"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/google/uuid"
)

func TestBotLlmEffortAPI(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	create := func(extra map[string]any) apiResponse {
		body := map[string]any{"name": "Yoda", "avatarSeed": "yoda", "llmMode": "cli", "llmProvider": "anthropic", "llmModel": "claude-opus-5-5"}
		for key, value := range extra {
			body[key] = value
		}
		return h.request(http.MethodPost, base+"/bots", body, owner.AccessToken, nil, true)
	}
	wantEffort := func(r apiResponse, status int, want apigen.LlmEffort) apigen.Bot {
		t.Helper()
		if r.status != status {
			t.Fatalf("status=%d want=%d %s", r.status, status, r.body)
		}
		var bot apigen.Bot
		r.decode(t, &bot)
		if bot.LlmEffort == nil || *bot.LlmEffort != want {
			t.Fatalf("effort=%v want=%q", bot.LlmEffort, want)
		}
		return bot
	}
	wantEffort(create(nil), http.StatusCreated, "default")
	bot := wantEffort(create(map[string]any{"llmEffort": "max"}), http.StatusCreated, "max")
	for name, extra := range map[string]map[string]any{
		"unknown":    {"llmEffort": "minimal"},
		"empty":      {"llmEffort": ""},
		"wrong type": {"llmEffort": 3},
		"google-acp": {"llmProvider": "google-acp", "llmModel": "gemini", "llmEffort": "low"},
	} {
		if r := create(extra); r.status != http.StatusBadRequest {
			t.Errorf("create %s: status=%d %s", name, r.status, r.body)
		}
	}

	path := base + "/bots/" + bot.Id.String()
	patch := func(body map[string]any) apiResponse {
		return h.request(http.MethodPatch, path, body, owner.AccessToken, nil, true)
	}
	for name, body := range map[string]map[string]any{
		"unknown":             {"llmEffort": "turbo"},
		"wrong type":          {"llmEffort": true},
		"unsupported by next": {"llmProvider": "google-acp", "llmModel": "gemini", "llmEffort": "high"},
	} {
		if r := patch(body); r.status != http.StatusBadRequest {
			t.Errorf("update %s: status=%d %s", name, r.status, r.body)
		}
	}
	// Other settings and another model of the provider keep the effort.
	wantEffort(patch(map[string]any{"name": "Master Yoda"}), http.StatusOK, "max")
	wantEffort(patch(map[string]any{"llmModel": "claude-haiku-5-5"}), http.StatusOK, "max")
	wantEffort(patch(map[string]any{"llmEffort": "default"}), http.StatusOK, "default")
	wantEffort(patch(map[string]any{"llmEffort": "xhigh"}), http.StatusOK, "xhigh")
	// Another provider resets it, also one that has no effort at all.
	wantEffort(patch(map[string]any{"llmProvider": "openai", "llmModel": "gpt-5"}), http.StatusOK, "default")
	wantEffort(patch(map[string]any{"llmProvider": "anthropic", "llmModel": "claude-opus-5-5", "llmEffort": "high"}), http.StatusOK, "high")
	wantEffort(patch(map[string]any{"llmProvider": "google-acp", "llmModel": "gemini"}), http.StatusOK, "default")
	wantEffort(patch(map[string]any{"llmProvider": "anthropic", "llmModel": "claude-opus-5-5", "llmEffort": "low"}), http.StatusOK, "low")

	// Only bot managers may change the setting (docs/overview.md).
	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@example.com", "admin", "Admin", "CorrectHorse123!")
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	change := map[string]any{"llmEffort": "medium"}
	r := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	if r.status != http.StatusCreated {
		t.Fatalf("create other workspace=%d %s", r.status, r.body)
	}
	var other apigen.WorkspaceSummary
	r.decode(t, &other)
	outsider, _ := h.inviteAndAcceptNewUser(owner.AccessToken, other.Id, "outsider@example.com", "owner", "Outsider", "CorrectHorse123!")
	for name, tt := range map[string]struct {
		path, token string
		want        int
	}{
		"member on another's bot":     {path, member.AccessToken, http.StatusForbidden},
		"viewer":                      {path, viewer.AccessToken, http.StatusForbidden},
		"unauthenticated":             {path, "", http.StatusUnauthorized},
		"workspace of a non-member":   {path, outsider.AccessToken, http.StatusNotFound},
		"bot through other workspace": {"/api/workspaces/" + other.Id.String() + "/bots/" + bot.Id.String(), outsider.AccessToken, http.StatusNotFound},
		"unknown bot":                 {base + "/bots/" + uuid.NewString(), owner.AccessToken, http.StatusNotFound},
	} {
		if r := h.request(http.MethodPatch, tt.path, change, tt.token, nil, true); r.status != tt.want {
			t.Errorf("%s: status=%d want=%d", name, r.status, tt.want)
		}
	}
	wantEffort(h.request(http.MethodGet, path, nil, viewer.AccessToken, nil, true), http.StatusOK, "low")
	wantEffort(h.request(http.MethodPatch, path, change, admin.AccessToken, nil, true), http.StatusOK, "medium")
}
