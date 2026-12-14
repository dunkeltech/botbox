// SPDX-License-Identifier: AGPL-3.0-only

package llmendpoints

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/bots"
)

// DefaultAuthHeader sends the endpoint token as "Authorization: Bearer <token>".
const DefaultAuthHeader = "authorization"

// TokenExpiringWithin marks a token as expiring soon. Gateway tokens often
// live for a working day, so an hour leaves time to replace one before
// running turns fail.
const TokenExpiringWithin = time.Hour

// Token states reported to the UI. Values never reveal the token.
const (
	TokenStatusNone     = "none"
	TokenStatusUnknown  = "unknown"
	TokenStatusValid    = "valid"
	TokenStatusExpiring = "expiring"
	TokenStatusExpired  = "expired"
)

var authHeaderName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// reservedHeaders carry routing, framing or the CLI's own protocol. A token
// in one of them would break the request or let the gateway token replace a
// header that the proxy or the provider relies on.
var reservedHeaders = map[string]bool{
	"host": true, "cookie": true, "content-length": true, "content-type": true, "content-encoding": true,
	"transfer-encoding": true, "connection": true, "upgrade": true, "te": true, "trailer": true,
	"keep-alive": true, "accept": true, "accept-encoding": true, "user-agent": true, "x-botbox-bot-id": true,
}

var reservedHeaderPrefixes = []string{"proxy-", "x-forwarded-", "sec-", "anthropic-", "openai-", "x-stainless-"}

// NormalizeAuthHeader validates the header that carries an AI gateway token.
// An empty value selects DefaultAuthHeader. Names are lower case because
// HTTP header names are case-insensitive and the database stores one form.
func NormalizeAuthHeader(raw string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return DefaultAuthHeader, true
	}
	if !authHeaderName.MatchString(name) || reservedHeaders[name] {
		return "", false
	}
	for _, prefix := range reservedHeaderPrefixes {
		if strings.HasPrefix(name, prefix) {
			return "", false
		}
	}
	return name, true
}

// Protocols lists where an endpoint serves each protocol. ChatBaseURL is the
// registered base URL; OpenAI Responses shares it because both use the same
// OPENAI_BASE_URL convention.
type Protocols struct {
	ChatBaseURL      string
	AnthropicBaseURL string
	GeminiBaseURL    string
	Responses        bool
}

// BaseURL returns the upstream base for protocol and whether the endpoint
// serves it. The base follows the variable a CLI would use directly:
// ANTHROPIC_BASE_URL, OPENAI_BASE_URL or GOOGLE_GEMINI_BASE_URL.
func (p Protocols) BaseURL(protocol string) (string, bool) {
	switch protocol {
	case bots.GatewayProtocolOpenAIChat:
		return p.ChatBaseURL, p.ChatBaseURL != ""
	case bots.GatewayProtocolOpenAIResponses:
		return p.ChatBaseURL, p.Responses && p.ChatBaseURL != ""
	case bots.GatewayProtocolAnthropic:
		return p.AnthropicBaseURL, p.AnthropicBaseURL != ""
	case bots.GatewayProtocolGemini:
		return p.GeminiBaseURL, p.GeminiBaseURL != ""
	default:
		return "", false
	}
}

// TokenStatus summarizes a token's lifetime for the UI. Without a token the
// status is none; without a known expiry it is unknown.
func TokenStatus(hasToken bool, expiresAt time.Time, now time.Time) string {
	switch {
	case !hasToken:
		return TokenStatusNone
	case expiresAt.IsZero():
		return TokenStatusUnknown
	case !now.Before(expiresAt):
		return TokenStatusExpired
	case expiresAt.Sub(now) <= TokenExpiringWithin:
		return TokenStatusExpiring
	default:
		return TokenStatusValid
	}
}

// SetToken puts an endpoint token into header: a bearer token for the
// default Authorization header, the raw token for any other header name.
func SetToken(h http.Header, header, token string) {
	if header == "" || header == DefaultAuthHeader {
		h.Set("Authorization", "Bearer "+token)
		return
	}
	h.Set(header, token)
}
