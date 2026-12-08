// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/dunkeltech/botbox/backend/internal/secrets/mitmproxy"
)

const googleCloudUpstreamHost = "aiplatform.googleapis.com"

func isGoogleCloudHost(host string) bool {
	return strings.TrimSuffix(strings.ToLower(host), ".") == googleCloudUpstreamHost
}

func newGoogleCloudConnect(
	connect *mitmproxy.Handler,
	projectForBot func(context.Context) (string, bool, error),
	serve func(http.ResponseWriter, *http.Request, string, http.RoundTripper),
) http.Handler {
	allowed := func(ctx context.Context) bool {
		if projectForBot == nil {
			return false
		}
		project, ok, err := projectForBot(ctx)
		return err == nil && ok && project != ""
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, port, err := net.SplitHostPort(strings.ToLower(r.Host))
		if err != nil || port != "443" || !isGoogleCloudHost(host) || !allowed(r.Context()) || connect == nil || serve == nil {
			http.Error(w, "metered LLM endpoint required", http.StatusForbidden)
			return
		}
		connect.ServeInspected(w, r, func(iw http.ResponseWriter, ir *http.Request, host string, transport http.RoundTripper) {
			if !allowed(ir.Context()) {
				http.Error(iw, "Google Cloud access denied", http.StatusForbidden)
				return
			}
			serve(iw, ir, host, transport)
		})
	})
}

func serveGoogleCloudMetadata(w http.ResponseWriter, r *http.Request, projectForBot func(context.Context) (string, bool, error)) {
	if r.Header.Get("Metadata-Flavor") != "Google" || projectForBot == nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	project, ok, err := projectForBot(r.Context())
	if err != nil || !ok || project == "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Metadata-Flavor", "Google")
	w.Header().Set("Cache-Control", "no-store")
	switch r.URL.Path {
	case "/computeMetadata/v1/project/project-id":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, project)
	case "/computeMetadata/v1/instance/service-accounts/default/token":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": llmproxy.GoogleCloudPlaceholderToken,
			"expires_in":   3600,
			"token_type":   "Bearer",
		})
	case "/computeMetadata/v1/":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "instance/\nproject/\n")
	case "/computeMetadata/v1/instance/service-accounts/":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "default/\n")
	case "/computeMetadata/v1/instance/service-accounts/default/":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "token\nemail\nscopes\n")
	case "/computeMetadata/v1/instance/service-accounts/default/email":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "default\n")
	case "/computeMetadata/v1/instance/service-accounts/default/scopes":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "https://www.googleapis.com/auth/cloud-platform\n")
	default:
		http.NotFound(w, r)
	}
}
