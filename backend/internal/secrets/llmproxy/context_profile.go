// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"context"
	"net/http"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/contextprofile"
)

type contextProfileKey struct{}

type requestProfile struct {
	profile  contextprofile.Profile
	extended bool
}

// RequestContextProfile returns the structural profile of the model request
// being admitted, and whether it asked for Claude's extended context window.
// Admission stores it next to the request's usage record (ADR-0060).
func RequestContextProfile(ctx context.Context) (profile contextprofile.Profile, extendedContext, ok bool) {
	value, ok := ctx.Value(contextProfileKey{}).(requestProfile)
	return value.profile, value.extended, ok
}

// withContextProfile profiles the body exactly as it is forwarded, after
// guardrail redaction and plan rewriting. Token counting calls are not model
// turns, so they get no profile and stay out of the context timeline.
func withContextProfile(ctx context.Context, path string, body []byte, header http.Header) context.Context {
	if strings.HasSuffix(path, "/count_tokens") {
		return ctx
	}
	return context.WithValue(ctx, contextProfileKey{}, requestProfile{
		profile:  contextprofile.Analyze(path, body),
		extended: strings.Contains(header.Get("anthropic-beta"), "context-1m"),
	})
}
