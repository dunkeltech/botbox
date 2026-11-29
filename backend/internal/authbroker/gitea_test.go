// SPDX-License-Identifier: AGPL-3.0-only

package authbroker

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestResolveLoginAdapterGitea(t *testing.T) {
	for _, tt := range []struct {
		name, origin string
		valid        bool
	}{
		{"self hosted", "https://gitea.example.org", true},
		{"gitea.com explicit", "https://gitea.com", true},
		{"empty origin rejected", "", false},
		{"http rejected", "http://gitea.example.org", false},
		{"port rejected", "https://gitea.example.org:3000", false},
		{"path rejected", "https://gitea.example.org/gitea", false},
		{"query rejected", "https://gitea.example.org?x=1", false},
		{"fragment rejected", "https://gitea.example.org#x", false},
		{"userinfo rejected", "https://user@gitea.example.org", false},
		{"ip rejected", "https://127.0.0.1", false},
		{"wildcard rejected", "https://*.example.org", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, err := ResolveLoginAdapter("gitea_web", tt.origin)
			if (err == nil) != tt.valid {
				t.Fatalf("valid=%v err=%v", tt.valid, err)
			}
			if err != nil {
				if !errors.Is(err, ErrNavigationForbidden) {
					t.Fatalf("invalid origin lost safe error: %v", err)
				}
				return
			}
			if a.LoginPath != "/user/login" || a.UsernameSelector != "input[name='user_name']" {
				t.Fatalf("unexpected gitea_web adapter config: %+v", a)
			}
			if !a.MatchesFormDestination(a.LoginURL(), "/user/login") {
				t.Fatal("own login form rejected")
			}
			if a.MatchesFormDestination(a.LoginURL(), "https://evil.example/user/login") {
				t.Fatal("foreign form allowed")
			}
			if _, err := a.PermitsNavigation("https://evil.example/"); err == nil {
				t.Fatal("foreign redirect allowed")
			}
		})
	}
}

func TestGiteaPolicyRequiredRecheckedAndMFADetection(t *testing.T) {
	ctx := context.Background()
	ws, bot := uuid.New(), uuid.New()
	in := OpenSessionInput{WorkspaceID: ws, BotID: bot, AdapterID: "gitea_web", TargetOrigin: "https://gitea.example.org"}
	svc := NewService(NewMemoryBrowserEngine())
	if _, err := svc.OpenSession(ctx, in); !errors.Is(err, ErrNavigationForbidden) {
		t.Fatalf("missing policy must fail closed: %v", err)
	}

	eng := NewMemoryBrowserEngine()
	svc = NewService(eng)
	allowed := true
	svc.SetGiteaPolicy(func(ctx context.Context, gotWS, gotBot, _ uuid.UUID, origin string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !allowed || gotWS != ws || gotBot != bot || origin != "https://gitea.example.org:443" {
			return ErrNavigationForbidden
		}
		return nil
	})
	sess, err := svc.OpenSession(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Binding.FormAction != "https://gitea.example.org:443/user/login" {
		t.Fatalf("wrong gitea form binding: %+v", sess.Binding)
	}
	allowed = false
	if _, err := svc.SubmitCredentials(ctx, SubmitCredentialsInput{
		WorkspaceID: ws,
		BotID:       bot,
		SessionID:   sess.SessionID,
		AdapterID:   "gitea_web",
		Expected:    sess.Binding,
		Secret:      "must-never-fill",
	}); !errors.Is(err, ErrNavigationForbidden) {
		t.Fatalf("revoked policy allowed submit: %v", err)
	}
	if !eng.StoredPasswordEmpty(sess.SessionID) {
		t.Fatal("password filled after revocation")
	}

	giteaAdapter, err := ResolveLoginAdapter("gitea_web", "https://gitea.example.org")
	if err != nil {
		t.Fatal(err)
	}
	before := TargetBinding{Origin: giteaAdapter.Origin, PageURL: "https://gitea.example.org:443/user/login"}
	for _, mfaURL := range []string{
		"https://gitea.example.org:443/user/login",
		"https://gitea.example.org:443/user/two_factor",
		"https://gitea.example.org:443/user/webauthn",
	} {
		if !requiresMFA(giteaAdapter, before, TargetBinding{Origin: giteaAdapter.Origin, PageURL: mfaURL}) {
			t.Fatalf("expected MFA detection for %s", mfaURL)
		}
	}
	if requiresMFA(giteaAdapter, before, TargetBinding{Origin: giteaAdapter.Origin, PageURL: "https://gitea.example.org:443/team/private-repo"}) {
		t.Fatal("authenticated repo landing erroneously flagged as MFA")
	}
}
