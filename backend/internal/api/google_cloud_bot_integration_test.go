// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"strings"
	"testing"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/google/uuid"
)

func generateTestServiceAccountJSON(t *testing.T, projectID string, pretty bool) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pemText := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	payload := map[string]string{ //nolint:gosec // synthetic test fixture
		"type":           "service_account",
		"project_id":     projectID,
		"private_key_id": "fixture-key-id",
		"private_key":    pemText,
		"client_email":   "bot@" + projectID + ".iam.gserviceaccount.com",
		"token_uri":      "https://oauth2.googleapis.com/token",
	}
	var raw []byte
	if pretty {
		raw, err = json.MarshalIndent(payload, "", "  ")
	} else {
		raw, err = json.Marshal(payload)
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestGoogleCloudBotCRUDValidationRBACAndIsolation(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{turnQueue: &fakeTurnQueue{}})
	owner, _ := h.completeSetup("owner@dunkel.tech", "CorrectHorse123!", "Owner", "Cloud Alpha", "cloud-alpha")
	ws := owner.ActiveWorkspace.Id

	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@dunkel.tech", "admin", "Admin", "CorrectHorse123!")
	member1, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member1@dunkel.tech", "member", "Member One", "CorrectHorse123!")
	member2, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member2@dunkel.tech", "member", "Member Two", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@dunkel.tech", "viewer", "Viewer", "CorrectHorse123!")

	otherWSResp := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Cloud Beta", "slug": "cloud-beta"}, owner.AccessToken, nil, true)
	if otherWSResp.status != http.StatusCreated {
		t.Fatalf("create beta=%d %s", otherWSResp.status, otherWSResp.body)
	}
	var otherWS apigen.WorkspaceSummary
	otherWSResp.decode(t, &otherWS)

	createBot := func(token string, wsID uuid.UUID, body map[string]any) apiResponse {
		return h.request(http.MethodPost, "/api/workspaces/"+wsID.String()+"/bots", body, token, nil, true)
	}
	updateBot := func(token string, wsID, botID uuid.UUID, body map[string]any) apiResponse {
		return h.request(http.MethodPatch, "/api/workspaces/"+wsID.String()+"/bots/"+botID.String(), body, token, nil, true)
	}

	// Negative validation cases.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{
			name: "missing googleCloudProject",
			body: map[string]any{
				"name": "Vertex", "avatarSeed": "vtx", "llmMode": "cli",
				"llmProvider": "google-cloud", "llmModel": "gemini-2.5-pro",
			},
		},
		{
			name: "uppercase googleCloudProject",
			body: map[string]any{
				"name": "Vertex", "avatarSeed": "vtx", "llmMode": "cli",
				"llmProvider": "google-cloud", "llmModel": "gemini-2.5-pro",
				"googleCloudProject": "My-Bad-Project",
			},
		},
		{
			name: "too short googleCloudProject",
			body: map[string]any{
				"name": "Vertex", "avatarSeed": "vtx", "llmMode": "cli",
				"llmProvider": "google-cloud", "llmModel": "gemini-2.5-pro",
				"googleCloudProject": "short",
			},
		},
		{
			name: "trailing hyphen googleCloudProject",
			body: map[string]any{
				"name": "Vertex", "avatarSeed": "vtx", "llmMode": "cli",
				"llmProvider": "google-cloud", "llmModel": "gemini-2.5-pro",
				"googleCloudProject": "my-project-",
			},
		},
		{
			name: "googleCloudProject set on non-google-cloud provider",
			body: map[string]any{
				"name": "Gem", "avatarSeed": "gem", "llmMode": "cli",
				"llmProvider": "google", "llmModel": "gemini-2.5-pro",
				"googleCloudProject": "fixture-gcp-project",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := createBot(owner.AccessToken, ws, tc.body)
			if res.status != http.StatusBadRequest {
				t.Fatalf("got status=%d (%s), want 400", res.status, res.body)
			}
		})
	}

	// Unauthenticated and viewer rejected on create.
	validCreate := map[string]any{
		"name":               "CloudBot",
		"avatarSeed":         "cloud-bot",
		"llmMode":            "cli",
		"llmProvider":        "google-cloud",
		"llmModel":           "gemini-2.5-pro",
		"googleCloudProject": "Fixture-ignored",
	}
	validCreate["googleCloudProject"] = "fixture-gcp-project"
	if res := createBot("", ws, validCreate); res.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create=%d, want 401", res.status)
	}
	if res := createBot(viewer.AccessToken, ws, validCreate); res.status != http.StatusForbidden {
		t.Fatalf("viewer create=%d, want 403", res.status)
	}

	// Member creates their own google-cloud bot.
	res := createBot(member1.AccessToken, ws, validCreate)
	if res.status != http.StatusCreated {
		t.Fatalf("member1 create=%d %s", res.status, res.body)
	}
	var bot apigen.Bot
	res.decode(t, &bot)
	if bot.LlmProvider != "google-cloud" || bot.GoogleCloudProject == nil || *bot.GoogleCloudProject != "fixture-gcp-project" {
		t.Fatalf("created bot mismatch: %+v", bot)
	}

	// Cross-workspace get/update returns 404.
	if r := h.request(http.MethodGet, "/api/workspaces/"+otherWS.Id.String()+"/bots/"+bot.Id.String(), nil, owner.AccessToken, nil, false); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace get=%d, want 404", r.status)
	}
	if r := updateBot(owner.AccessToken, otherWS.Id, bot.Id, map[string]any{"googleCloudProject": "another-gcp-proj"}); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace patch=%d, want 404", r.status)
	}

	// Another member or viewer cannot update member1's bot.
	if r := updateBot(member2.AccessToken, ws, bot.Id, map[string]any{"googleCloudProject": "another-gcp-proj"}); r.status != http.StatusForbidden {
		t.Fatalf("other member patch=%d, want 403", r.status)
	}
	if r := updateBot(viewer.AccessToken, ws, bot.Id, map[string]any{"googleCloudProject": "another-gcp-proj"}); r.status != http.StatusForbidden {
		t.Fatalf("viewer patch=%d, want 403", r.status)
	}

	// Admin updates googleCloudProject; explicit project on switched provider returns 400.
	if r := updateBot(admin.AccessToken, ws, bot.Id, map[string]any{"googleCloudProject": "updated-gcp-project"}); r.status != http.StatusOK {
		t.Fatalf("admin patch project=%d %s", r.status, r.body)
	} else {
		var updated apigen.Bot
		r.decode(t, &updated)
		if updated.GoogleCloudProject == nil || *updated.GoogleCloudProject != "updated-gcp-project" {
			t.Fatalf("updated project=%v, want updated-gcp-project", updated.GoogleCloudProject)
		}
	}

	if r := updateBot(member1.AccessToken, ws, bot.Id, map[string]any{"llmProvider": "google", "googleCloudProject": "still-set"}); r.status != http.StatusBadRequest {
		t.Fatalf("explicit project on google provider=%d, want 400", r.status)
	}

	// Switching away from google-cloud clears googleCloudProject in DB & API response.
	r := updateBot(member1.AccessToken, ws, bot.Id, map[string]any{"llmProvider": "google"})
	if r.status != http.StatusOK {
		t.Fatalf("switch provider=%d %s", r.status, r.body)
	}
	var switched apigen.Bot
	r.decode(t, &switched)
	if switched.LlmProvider != "google" || (switched.GoogleCloudProject != nil && *switched.GoogleCloudProject != "") {
		t.Fatalf("expected googleCloudProject cleared after switch, got %+v", switched.GoogleCloudProject)
	}
}

func TestGoogleCloudServiceAccountSecretValidationAndLifecycle(t *testing.T) {
	h := newTestHarness(t, nil, harnessOpts{turnQueue: &fakeTurnQueue{}})
	owner, _ := h.completeSetup("owner@dunkel.tech", "CorrectHorse123!", "Owner", "Secret Lab", "secret-lab")
	ws := owner.ActiveWorkspace.Id

	admin, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "admin@dunkel.tech", "admin", "Admin", "CorrectHorse123!")
	member1, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member1@dunkel.tech", "member", "Member One", "CorrectHorse123!")
	member2, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member2@dunkel.tech", "member", "Member Two", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@dunkel.tech", "viewer", "Viewer", "CorrectHorse123!")

	otherWSResp := h.request(http.MethodPost, "/api/workspaces", map[string]any{"name": "Other Secret Lab", "slug": "other-secret-lab"}, owner.AccessToken, nil, true)
	if otherWSResp.status != http.StatusCreated {
		t.Fatalf("create beta=%d %s", otherWSResp.status, otherWSResp.body)
	}
	var otherWS apigen.WorkspaceSummary
	otherWSResp.decode(t, &otherWS)

	botResp := h.request(http.MethodPost, "/api/workspaces/"+ws.String()+"/bots", map[string]any{
		"name":               "VertexBot",
		"avatarSeed":         "vtx-bot",
		"llmMode":            "cli",
		"llmProvider":        "google-cloud",
		"llmModel":           "gemini-2.5-pro",
		"googleCloudProject": "fixture-gcp-project",
	}, member1.AccessToken, nil, true)
	if botResp.status != http.StatusCreated {
		t.Fatalf("create bot=%d %s", botResp.status, botResp.body)
	}
	var bot apigen.Bot
	botResp.decode(t, &bot)

	prettySA := generateTestServiceAccountJSON(t, "fixture-gcp-project", true)
	wsSecretsURL := "/api/workspaces/" + ws.String() + "/secrets"
	botSecretsURL := "/api/workspaces/" + ws.String() + "/bots/" + bot.Id.String() + "/secrets"

	// Validation errors on workspace llm-google-cloud creation.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{
			name: "invalid JSON value",
			body: map[string]any{
				"name": "llm-google-cloud", "domainMatch": "aiplatform.googleapis.com",
				"matchSubdomains": false, "authScheme": "bearer", "value": "not-json",
			},
		},
		{
			name: "wrong domainMatch",
			body: map[string]any{
				"name": "llm-google-cloud", "domainMatch": "api.openai.com",
				"matchSubdomains": false, "authScheme": "bearer", "value": prettySA,
			},
		},
		{
			name: "matchSubdomains enabled",
			body: map[string]any{
				"name": "llm-google-cloud", "domainMatch": "aiplatform.googleapis.com",
				"matchSubdomains": true, "authScheme": "bearer", "value": prettySA,
			},
		},
		{
			name: "wrong authScheme",
			body: map[string]any{
				"name": "llm-google-cloud", "domainMatch": "aiplatform.googleapis.com",
				"matchSubdomains": false, "authScheme": "basic", "username": "u", "value": prettySA,
			},
		},
		{
			name: "non-empty pathPrefix",
			body: map[string]any{
				"name": "llm-google-cloud", "domainMatch": "aiplatform.googleapis.com",
				"matchSubdomains": false, "pathPrefix": "/v1", "authScheme": "bearer", "value": prettySA,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := h.request(http.MethodPost, wsSecretsURL, tc.body, admin.AccessToken, nil, true)
			if res.status != http.StatusBadRequest {
				t.Fatalf("got status=%d (%s), want 400", res.status, res.body)
			}
		})
	}

	// RBAC & auth boundaries on secrets.
	validSecret := map[string]any{
		"name":            "llm-google-cloud",
		"domainMatch":     "aiplatform.googleapis.com",
		"matchSubdomains": false,
		"authScheme":      "bearer",
		"value":           prettySA,
	}
	if res := h.request(http.MethodPost, wsSecretsURL, validSecret, "", nil, true); res.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated workspace secret=%d, want 401", res.status)
	}
	if res := h.request(http.MethodPost, wsSecretsURL, validSecret, member1.AccessToken, nil, true); res.status != http.StatusForbidden {
		t.Fatalf("member workspace secret=%d, want 403", res.status)
	}
	if res := h.request(http.MethodPost, wsSecretsURL, validSecret, viewer.AccessToken, nil, true); res.status != http.StatusForbidden {
		t.Fatalf("viewer workspace secret=%d, want 403", res.status)
	}
	if res := h.request(http.MethodPost, botSecretsURL, validSecret, member2.AccessToken, nil, true); res.status != http.StatusForbidden {
		t.Fatalf("other member bot secret=%d, want 403", res.status)
	}

	// Happy path: pretty multiline Service Account JSON is canonicalized and write-only.
	wsCreate := h.request(http.MethodPost, wsSecretsURL, validSecret, admin.AccessToken, nil, true)
	if wsCreate.status != http.StatusCreated {
		t.Fatalf("create ws llm-google-cloud=%d %s", wsCreate.status, wsCreate.body)
	}
	bodyText := string(wsCreate.body)
	if strings.Contains(bodyText, "BEGIN PRIVATE KEY") || strings.Contains(bodyText, "private_key") {
		t.Fatalf("secret creation leaked private key material: %s", bodyText)
	}
	var created apigen.SecretMetadata
	wsCreate.decode(t, &created)
	if created.AuthScheme != apigen.SecretAuthSchemeBearer || created.DomainMatch != "aiplatform.googleapis.com" || created.MatchSubdomains {
		t.Fatalf("unexpected created workspace secret: %+v", created)
	}

	var storedAuthKind string
	if err := h.pool.QueryRow(context.Background(), "SELECT auth_kind FROM workspace_secrets WHERE id = $1", created.Id).Scan(&storedAuthKind); err != nil {
		t.Fatal(err)
	}
	if storedAuthKind != "google_cloud_sa" {
		t.Fatalf("DB auth_kind = %q, want google_cloud_sa", storedAuthKind)
	}

	// Updating metadata without sending a new value keeps google_cloud_sa.
	wsPatch := h.request(http.MethodPut, wsSecretsURL+"/"+created.Id.String(), map[string]any{
		"name":            "llm-google-cloud",
		"domainMatch":     "aiplatform.googleapis.com",
		"matchSubdomains": false,
		"authScheme":      "bearer",
	}, admin.AccessToken, nil, true)
	if wsPatch.status != http.StatusOK {
		t.Fatalf("put ws secret=%d %s", wsPatch.status, wsPatch.body)
	}

	// Rotating an existing llm-google-cloud workspace secret with valid multiline SA JSON updates maskedPreview and keeps google_cloud_sa.
	rotatedSA := generateTestServiceAccountJSON(t, "fixture-gcp-rotated", true)
	wsRotate := h.request(http.MethodPut, wsSecretsURL+"/"+created.Id.String(), map[string]any{
		"name":            "llm-google-cloud",
		"domainMatch":     "aiplatform.googleapis.com",
		"matchSubdomains": false,
		"authScheme":      "bearer",
		"value":           rotatedSA,
	}, admin.AccessToken, nil, true)
	if wsRotate.status != http.StatusOK {
		t.Fatalf("rotate ws llm-google-cloud=%d %s", wsRotate.status, wsRotate.body)
	}
	if strings.Contains(string(wsRotate.body), "BEGIN PRIVATE KEY") || strings.Contains(string(wsRotate.body), "private_key") {
		t.Fatalf("rotated secret response leaked private key material: %s", wsRotate.body)
	}
	var rotatedMeta apigen.SecretMetadata
	wsRotate.decode(t, &rotatedMeta)
	if rotatedMeta.MaskedPreview != "bot...@fixture-gcp-rotated.iam.gserviceaccount.com" {
		t.Fatalf("rotated maskedPreview = %q, want bot...@fixture-gcp-rotated.iam.gserviceaccount.com", rotatedMeta.MaskedPreview)
	}
	if err := h.pool.QueryRow(context.Background(), "SELECT auth_kind FROM workspace_secrets WHERE id = $1", created.Id).Scan(&storedAuthKind); err != nil {
		t.Fatal(err)
	}
	if storedAuthKind != "google_cloud_sa" {
		t.Fatalf("DB auth_kind after rotation = %q, want google_cloud_sa", storedAuthKind)
	}
	if badRotate := h.request(http.MethodPut, wsSecretsURL+"/"+created.Id.String(), map[string]any{
		"name":            "llm-google-cloud",
		"domainMatch":     "aiplatform.googleapis.com",
		"matchSubdomains": false,
		"authScheme":      "bearer",
		"value":           "{not-valid-sa-json",
	}, admin.AccessToken, nil, true); badRotate.status != http.StatusBadRequest {
		t.Fatalf("invalid SA JSON on PUT = %d, want 400", badRotate.status)
	}
	if strings.Contains(h.logs.String(), "BEGIN PRIVATE KEY") {
		t.Fatal("API logs leaked rotated private key material")
	}

	// Cross-workspace put returns 404.
	if res := h.request(http.MethodPut, "/api/workspaces/"+otherWS.Id.String()+"/secrets/"+created.Id.String(), map[string]any{
		"name": "llm-google-cloud", "domainMatch": "aiplatform.googleapis.com", "matchSubdomains": false, "authScheme": "bearer",
	}, owner.AccessToken, nil, true); res.status != http.StatusNotFound {
		t.Fatalf("cross-workspace secret put=%d, want 404", res.status)
	}

	// Renaming away clears auth_kind, and renaming back without SA JSON fails 400.
	renameAway := h.request(http.MethodPut, wsSecretsURL+"/"+created.Id.String(), map[string]any{
		"name":            "custom-api-secret",
		"domainMatch":     "api.example.com",
		"matchSubdomains": false,
		"authScheme":      "bearer",
	}, admin.AccessToken, nil, true)
	if renameAway.status != http.StatusOK {
		t.Fatalf("rename away=%d %s", renameAway.status, renameAway.body)
	}
	if err := h.pool.QueryRow(context.Background(), "SELECT auth_kind FROM workspace_secrets WHERE id = $1", created.Id).Scan(&storedAuthKind); err != nil {
		t.Fatal(err)
	}
	if storedAuthKind != "" {
		t.Fatalf("DB auth_kind after rename = %q, want empty", storedAuthKind)
	}
	renameBack := h.request(http.MethodPut, wsSecretsURL+"/"+created.Id.String(), map[string]any{
		"name":            "llm-google-cloud",
		"domainMatch":     "aiplatform.googleapis.com",
		"matchSubdomains": false,
		"authScheme":      "bearer",
	}, admin.AccessToken, nil, true)
	if renameBack.status != http.StatusBadRequest {
		t.Fatalf("rename back without SA JSON=%d, want 400", renameBack.status)
	}

	// Bot owner can create a bot-scoped llm-google-cloud secret.
	botCreate := h.request(http.MethodPost, botSecretsURL, validSecret, member1.AccessToken, nil, true)
	if botCreate.status != http.StatusCreated {
		t.Fatalf("member1 bot secret create=%d %s", botCreate.status, botCreate.body)
	}
	if strings.Contains(string(botCreate.body), "BEGIN PRIVATE KEY") {
		t.Fatal("bot secret creation leaked private key material")
	}
}
