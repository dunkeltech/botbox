// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"net/http"
	"testing"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/google/uuid"
)

func TestBotSummarySettingsAPI(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Owner", "Workspace", "workspace")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()
	r := h.request(http.MethodPost, base+"/bots", map[string]any{
		"name": "Yoda", "avatarSeed": "yoda", "llmMode": "cli", "llmProvider": "anthropic", "llmModel": "claude-opus-5-5",
		"summaryModel": "claude-haiku-5-5", "summaryEffort": "low",
	}, owner.AccessToken, nil, true)
	if r.status != http.StatusCreated {
		t.Fatalf("create=%d %s", r.status, r.body)
	}
	var bot apigen.Bot
	r.decode(t, &bot)
	if bot.SummaryModel == nil || *bot.SummaryModel != "claude-haiku-5-5" || bot.SummaryEffort == nil || *bot.SummaryEffort != "low" {
		t.Fatalf("created summary settings=%v %v", bot.SummaryModel, bot.SummaryEffort)
	}
	path := base + "/bots/" + bot.Id.String()

	for name, body := range map[string]map[string]any{
		"unknown effort":         {"summaryEffort": "max"},
		"control characters":     {"summaryModel": "haiku\u0007"},
		"effort without support": {"llmProvider": "google-acp", "llmModel": "gemini", "summaryModel": "gemini-flash", "summaryEffort": "low"},
		"too long":               {"summaryModel": string(make([]rune, 101))},
		"effort without a model": {"summaryModel": "", "summaryEffort": "high"},
	} {
		if r = h.request(http.MethodPatch, path, body, owner.AccessToken, nil, true); r.status != http.StatusBadRequest {
			t.Errorf("%s: status=%d %s", name, r.status, r.body)
		}
	}
	if r = h.request(http.MethodPatch, path, map[string]any{"summaryEffort": 3}, owner.AccessToken, nil, true); r.status != http.StatusBadRequest {
		t.Errorf("wrong type: status=%d", r.status)
	}

	// Switching the provider drops a summary model of the old provider.
	r = h.request(http.MethodPatch, path, map[string]any{"llmProvider": "openrouter", "llmModel": "anthropic/claude-opus-5-5"}, owner.AccessToken, nil, true)
	if r.status != http.StatusOK {
		t.Fatalf("provider switch=%d %s", r.status, r.body)
	}
	r.decode(t, &bot)
	if *bot.SummaryModel != "" || *bot.SummaryEffort != "default" {
		t.Fatalf("summary settings survived a provider switch: %q %q", *bot.SummaryModel, *bot.SummaryEffort)
	}
	r = h.request(http.MethodPatch, path, map[string]any{"summaryModel": "anthropic/claude-haiku-5-5", "summaryEffort": "medium"}, owner.AccessToken, nil, true)
	if r.status != http.StatusOK {
		t.Fatalf("set=%d %s", r.status, r.body)
	}
	r.decode(t, &bot)
	if *bot.SummaryModel != "anthropic/claude-haiku-5-5" || *bot.SummaryEffort != "medium" {
		t.Fatalf("summary settings=%q %q", *bot.SummaryModel, *bot.SummaryEffort)
	}
	r = h.request(http.MethodPatch, path, map[string]any{"summaryModel": ""}, owner.AccessToken, nil, true)
	r.decode(t, &bot)
	if r.status != http.StatusOK || *bot.SummaryModel != "" || *bot.SummaryEffort != "default" {
		t.Fatalf("turn off=%d %q %q", r.status, *bot.SummaryModel, *bot.SummaryEffort)
	}

	// Only bot managers may change the setting (docs/overview.md).
	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Member", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Viewer", "CorrectHorse123!")
	change := map[string]any{"summaryModel": "anthropic/claude-haiku-5-5"}
	for name, token := range map[string]string{"member on another's bot": member.AccessToken, "viewer": viewer.AccessToken} {
		if r = h.request(http.MethodPatch, path, change, token, nil, true); r.status != http.StatusForbidden {
			t.Errorf("%s: status=%d", name, r.status)
		}
	}
	if r = h.request(http.MethodPatch, path, change, "", nil, true); r.status != http.StatusUnauthorized {
		t.Errorf("unauthenticated: status=%d", r.status)
	}
	r = h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true)
	if r.status != http.StatusCreated {
		t.Fatalf("create other workspace=%d %s", r.status, r.body)
	}
	var other apigen.WorkspaceSummary
	r.decode(t, &other)
	outsider, _ := h.inviteAndAcceptNewUser(owner.AccessToken, other.Id, "outsider@example.com", "owner", "Outsider", "CorrectHorse123!")
	for name, target := range map[string]string{
		"bot through the other workspace": "/api/workspaces/" + other.Id.String() + "/bots/" + bot.Id.String(),
		"workspace of a non-member":       path,
	} {
		if r = h.request(http.MethodPatch, target, change, outsider.AccessToken, nil, true); r.status != http.StatusNotFound {
			t.Errorf("cross-workspace %s: status=%d", name, r.status)
		}
	}
	if r = h.request(http.MethodPatch, base+"/bots/"+uuid.NewString(), change, owner.AccessToken, nil, true); r.status != http.StatusNotFound {
		t.Errorf("unknown bot: status=%d", r.status)
	}
	r = h.request(http.MethodGet, path, nil, viewer.AccessToken, nil, true)
	r.decode(t, &bot)
	if r.status != http.StatusOK || *bot.SummaryModel != "" {
		t.Fatalf("viewer read=%d %v", r.status, bot.SummaryModel)
	}
}
