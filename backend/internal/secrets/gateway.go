// SPDX-License-Identifier: AGPL-3.0-only

package secrets

import (
	"context"
	"errors"
	"fmt"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/llmendpoints"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// claudeOAuthSecretName is the Claude subscription token from ADR-0011.
const claudeOAuthSecretName = "llm-anthropic-oauth" //nolint:gosec // secret name, not a credential

// routeProtocol maps a proxy route to the protocol it needs from a bound
// endpoint. Routes without a protocol never reach a gateway.
func routeProtocol(provider string) string {
	switch provider {
	case llmproxy.ProviderOpenAICompatible:
		return bots.GatewayProtocolOpenAIChat
	case llmproxy.ProviderAnthropic:
		return bots.GatewayProtocolAnthropic
	case llmproxy.ProviderOpenAI:
		return bots.GatewayProtocolOpenAIResponses
	case llmproxy.ProviderGoogle:
		return bots.GatewayProtocolGemini
	default:
		return ""
	}
}

// GatewayConfig resolves provider for a bot that is bound to a workspace LLM
// endpoint (ADR-0059, ADR-0064). bound is false when the bot has no endpoint,
// so the caller uses its vendor credentials. A bound bot never falls back to
// vendor credentials: a protocol that the endpoint does not serve is
// ErrSecretNotFound, so company traffic cannot bypass the gateway.
//
// The base URL is returned as registered; callers inside containers translate
// loopback hosts.
func GatewayConfig(ctx context.Context, q *db.Queries, ring *KeyRing, workspaceID, botID uuid.UUID, provider string) (cfg *llmproxy.SecretConfig, bound bool, err error) {
	if q == nil || ring == nil {
		return nil, false, nil
	}
	ws := pgtype.UUID{Bytes: workspaceID, Valid: true}
	bot := pgtype.UUID{Bytes: botID, Valid: true}
	row, err := q.GetBotLLMEndpoint(ctx, db.GetBotLLMEndpointParams{WorkspaceID: ws, ID: bot})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errors.New("LLM endpoint unavailable")
	}
	protocols := llmendpoints.Protocols{
		ChatBaseURL:      row.BaseUrl,
		AnthropicBaseURL: row.AnthropicBaseUrl.String,
		GeminiBaseURL:    row.GeminiBaseUrl.String,
		Responses:        row.OpenaiResponses,
	}
	base, ok := protocols.BaseURL(routeProtocol(provider))
	if !ok {
		return nil, true, llmproxy.ErrSecretNotFound
	}
	token := ""
	if len(row.EncryptedValue) > 0 {
		plaintext, decErr := ring.Decrypt(EnvelopeCiphertext{KeyID: row.KekID, WrappedDEK: row.WrappedDek, Ciphertext: row.EncryptedValue},
			SecretAAD(workspaceID, LLMEndpointAADScope, uuid.UUID(row.ID.Bytes)))
		if decErr != nil {
			return nil, true, errors.New("LLM endpoint credential cannot be decrypted")
		}
		token = string(plaintext)
	}
	cfg = &llmproxy.SecretConfig{
		UpstreamURL: base,
		Gateway:     true,
		AuthHeader:  row.AuthHeader,
		AuthKind:    llmproxy.AuthKindNone,
	}
	if row.TokenExpiresAt.Valid {
		cfg.TokenExpiresAt = row.TokenExpiresAt.Time
	}
	if provider == llmproxy.ProviderAnthropic && row.AnthropicSubscriptionHeader.Valid {
		oauth, found, oauthErr := claudeOAuthToken(ctx, q, ring, workspaceID, botID)
		if oauthErr != nil {
			return nil, true, oauthErr
		}
		if found {
			// The gateway attributes subscription traffic by its own token, so
			// a subscription without one would be rejected upstream anyway.
			if token == "" {
				return nil, true, llmproxy.ErrSecretNotFound
			}
			cfg.AuthKind, cfg.SecretValue, cfg.GatewayToken = llmproxy.AuthKindClaudeOAuth, oauth, token
			// Authorization carries the subscription, so the gateway token
			// moves to the header the gateway expects for subscriptions.
			cfg.AuthHeader = row.AnthropicSubscriptionHeader.String
			return cfg, true, nil
		}
	}
	if token != "" {
		cfg.AuthKind, cfg.SecretValue = llmproxy.AuthKindGatewayToken, token
	}
	return cfg, true, nil
}

// claudeOAuthToken returns the bot's Claude subscription token, preferring
// the bot secret over the inherited workspace secret as in ADR-0011. The
// secret's api.anthropic.com domain binding is deliberately not checked here:
// an owner or admin allowed this endpoint to receive subscription tokens
// (anthropic_subscription_header), and that setting is checked on every request.
func claudeOAuthToken(ctx context.Context, q *db.Queries, ring *KeyRing, workspaceID, botID uuid.UUID) (string, bool, error) {
	ws := pgtype.UUID{Bytes: workspaceID, Valid: true}
	bot := pgtype.UUID{Bytes: botID, Valid: true}
	decrypt := func(scope string, id pgtype.UUID, key string, wrapped, value []byte) (string, bool, error) {
		aad := fmt.Appendf(nil, "workspace:%s/scope:%s/id:%s", workspaceID, scope, uuid.UUID(id.Bytes))
		plaintext, err := ring.Decrypt(EnvelopeCiphertext{KeyID: key, WrappedDEK: wrapped, Ciphertext: value}, aad)
		if err != nil {
			return "", false, errors.New("provider credential cannot be decrypted")
		}
		return string(plaintext), len(plaintext) > 0, nil
	}
	botSecrets, err := q.ListBotSecretsByWorkspaceAndBot(ctx, db.ListBotSecretsByWorkspaceAndBotParams{WorkspaceID: ws, BotID: bot})
	if err != nil {
		return "", false, errors.New("provider credentials unavailable")
	}
	for _, s := range botSecrets {
		if s.Name == claudeOAuthSecretName {
			return decrypt("bot", s.ID, s.KekID, s.WrappedDek, s.EncryptedValue)
		}
	}
	inherited, err := q.ListWorkspaceSecretsByWorkspace(ctx, ws)
	if err != nil {
		return "", false, errors.New("provider credentials unavailable")
	}
	for _, s := range inherited {
		if s.Name == claudeOAuthSecretName {
			return decrypt("workspace", s.ID, s.KekID, s.WrappedDek, s.EncryptedValue)
		}
	}
	return "", false, nil
}
