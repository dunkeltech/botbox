// SPDX-License-Identifier: AGPL-3.0-only

package authbroker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

func TestGiteaWaitForSubmitLanding(t *testing.T) {
	for _, tt := range []struct {
		name    string
		delay   time.Duration
		cancel  bool
		wantErr error
	}{
		{name: "slow successful redirect", delay: 4 * time.Second},
		{name: "redirect times out", delay: time.Minute, wantErr: ErrLoginTimeout},
		{name: "parent request canceled", delay: time.Minute, cancel: true, wantErr: context.Canceled},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				before := TargetBinding{DocumentID: "login", PageURL: "https://gitea.example.org/user/login"}
				landing := TargetBinding{DocumentID: "repository", PageURL: "https://gitea.example.org/team/private"}
				readyAt := time.Now().Add(tt.delay)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				binding, err := waitForSubmitLanding(ctx, before, func(context.Context) (TargetBinding, error) {
					if tt.cancel {
						cancel()
					}
					if time.Now().Before(readyAt) {
						return before, nil
					}
					return landing, nil
				})
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("landing error = %v, want %v", err, tt.wantErr)
				}
				if err != nil && binding != (TargetBinding{}) || err == nil && binding != landing {
					t.Fatalf("unexpected landing binding: %+v", binding)
				}
			})
		})
	}
}

func TestGiteaCDPSubmitsStandardLoginForm(t *testing.T) {
	const origin = "https://gitea.example.org"
	for _, tt := range []struct {
		name       string
		button     bool
		landing    string
		requireMFA bool
	}{
		{"implicit submit button", true, "/team/private-repo", false},
		{"login form reload", true, "/user/login", true},
		{"missing submit button", false, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var submitted, insertedPassword atomic.Bool
			var landingChecks atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/json/version" {
					_ = json.NewEncoder(w).Encode(map[string]string{"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools/browser"})
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
				for {
					_, raw, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					var msg struct {
						ID     int64
						Method string
						Params map[string]any
					}
					if err = json.Unmarshal(raw, &msg); err != nil {
						return
					}
					result := map[string]any{}
					switch msg.Method {
					case "Target.createBrowserContext":
						result["browserContextId"] = "context-1"
					case "Target.createTarget":
						result["targetId"] = "target-1"
					case "Target.attachToTarget":
						result["sessionId"] = "session-1"
					case "Page.getFrameTree":
						page, loader := origin+"/user/login", "loader-1"
						if submitted.Load() && landingChecks.Add(1) > 1 {
							page, loader = origin+tt.landing, "loader-2"
						}
						result["frameTree"] = map[string]any{"frame": map[string]string{"id": "frame-1", "loaderId": loader, "url": page}}
					case "Runtime.evaluate":
						// Chromium can commit the new document between the frame and runtime calls.
						token, formAction := "document-1", "/user/login"
						if submitted.Load() {
							token = "document-2"
							if tt.landing != "/user/login" {
								formAction = ""
							}
						}
						meta, _ := json.Marshal(map[string]string{"token": token, "formAction": formAction})
						result["result"] = map[string]string{"value": string(meta)}
					case "DOM.getDocument":
						result["root"] = map[string]int{"nodeId": 1}
					case "DOM.querySelector":
						selector, _ := msg.Params["selector"].(string)
						nodeID := 0
						switch selector {
						case "input[name='user_name']":
							nodeID = 2
						case "input[name='password']":
							nodeID = 3
						default:
							// The stock Gitea button has no type attribute.
							if tt.button && strings.Contains(selector, "button:not([type])") {
								nodeID = 4
							}
						}
						result["nodeId"] = nodeID
					case "Input.insertText":
						if msg.Params["text"] == "fixture-password" {
							insertedPassword.Store(true)
						}
					case "Input.dispatchKeyEvent":
						if msg.Params["type"] == "keyDown" && msg.Params["key"] == "Enter" {
							submitted.Store(true)
						}
					}
					reply, _ := json.Marshal(map[string]any{"id": msg.ID, "result": result})
					if conn.Write(r.Context(), websocket.MessageText, reply) != nil {
						return
					}
				}
			}))
			defer srv.Close()
			engine := NewCDPBrowsingEngine(srv.URL)
			adapter, err := ResolveLoginAdapter("gitea_web", origin)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			id := uuid.New()
			binding, err := engine.OpenTarget(ctx, uuid.New(), uuid.New(), id, adapter)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = engine.CloseSession(ctx, id) }()
			outcome, err := engine.AtomicBindAndFill(ctx, id, binding, adapter, "alice", "fixture-password")
			if tt.button {
				if err != nil || !insertedPassword.Load() || !outcome.Submitted || outcome.RequiresMFA != tt.requireMFA ||
					outcome.Binding.PageURL != origin+tt.landing || outcome.Binding.DocumentID != "loader-2:document-2" {
					t.Fatalf("login form returned an unexpected landing: %+v, %v", outcome, err)
				}
			} else if !errors.Is(err, ErrBindingMismatch) || outcome.Submitted || insertedPassword.Load() {
				t.Fatalf("missing submit control did not fail before password entry: %+v, %v", outcome, err)
			}
		})
	}
}
