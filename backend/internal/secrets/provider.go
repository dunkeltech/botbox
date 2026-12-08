// SPDX-License-Identifier: AGPL-3.0-only

package secrets

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// CLIProviderResolver selects the encrypted credential for the scoped bot,
// preferring a bot secret over the inherited workspace secret. Claude may use
// a subscription token. Other CLI provider routes use API keys; Google uses
// a Gemini API key.
func CLIProviderResolver(q *db.Queries, ring *KeyRing, workspaceID, botID uuid.UUID) llmproxy.SecretResolver {
	return func(ctx context.Context, requestedBot, provider string) (*llmproxy.SecretConfig, error) {
		if q == nil || ring == nil || requestedBot != botID.String() {
			return nil, llmproxy.ErrSecretNotFound
		}
		if provider == llmproxy.ProviderOpenAICompatible {
			return LLMEndpointConfig(ctx, q, ring, workspaceID, botID)
		}
		target, auth := "", llmproxy.AuthKindBearer
		switch provider {
		case "openai":
			target = "https://api.openai.com"
		case "openrouter":
			target = "https://openrouter.ai/api"
		case "anthropic":
			target = "https://api.anthropic.com"
			auth = llmproxy.AuthKindAnthropicKey
		case "google":
			// A Gemini API key, never a Google account token (ADR-0040).
			target = llmproxy.GeminiUpstreamURL
			auth = llmproxy.AuthKindGoogleAPIKey
		case "google-cloud":
			target = "https://" + GoogleCloudUpstreamHost
			auth = llmproxy.AuthKindGoogleCloudSA
		default:
			return nil, llmproxy.ErrSecretNotFound
		}
		ws := pgtype.UUID{Bytes: workspaceID, Valid: true}
		bot := pgtype.UUID{Bytes: botID, Valid: true}
		if _, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: ws, ID: bot}); err != nil {
			return nil, llmproxy.ErrSecretNotFound
		}
		bots, err := q.ListBotSecretsByWorkspaceAndBot(ctx, db.ListBotSecretsByWorkspaceAndBotParams{WorkspaceID: ws, BotID: bot})
		if err != nil {
			return nil, errors.New("provider credentials unavailable")
		}
		decrypt := func(scope string, id pgtype.UUID, key string, wrapped, value []byte, domain string, subdomains bool, path, authKind string) (*llmproxy.SecretConfig, error) {
			upstream, _ := url.Parse(target)
			domain = strings.ToLower(domain)
			if domain != upstream.Hostname() && (!subdomains || !strings.HasSuffix(upstream.Hostname(), "."+domain)) {
				return nil, llmproxy.ErrSecretNotFound
			}
			if authKind == SecretAuthKindOpenAIPlanReconnect {
				return nil, llmproxy.ErrPlanReconnect
			}
			if provider == "google-cloud" && (subdomains || authKind != SecretAuthKindGoogleCloudSA) {
				return nil, llmproxy.ErrSecretNotFound
			}
			aad := fmt.Appendf(nil, "workspace:%s/scope:%s/id:%s", workspaceID, scope, uuid.UUID(id.Bytes))
			plaintext, err := ring.Decrypt(EnvelopeCiphertext{KeyID: key, WrappedDEK: wrapped, Ciphertext: value}, aad)
			if err != nil {
				return nil, errors.New("provider credential cannot be decrypted")
			}
			secretValue := string(plaintext)
			resolvedAuth := auth
			if provider == "google-cloud" {
				if _, _, saErr := ParseGoogleCloudServiceAccount(plaintext); saErr != nil {
					return nil, llmproxy.ErrSecretNotFound
				}
			}
			if authKind == SecretAuthKindOpenAIPlan {
				tokens, parseErr := UnmarshalOpenAIPlanTokens(plaintext)
				if parseErr != nil {
					return nil, llmproxy.ErrPlanReconnect
				}
				secretValue = tokens.Access
				resolvedAuth = llmproxy.AuthKindOpenAIPlan
			}
			return &llmproxy.SecretConfig{UpstreamURL: target, AuthKind: resolvedAuth, SecretValue: secretValue, PathPrefix: path}, nil
		}
		names := []string{"llm-" + provider}
		if provider == "anthropic" {
			names = []string{"llm-anthropic-oauth", "llm-anthropic"}
		}
		for _, name := range names {
			for _, s := range bots {
				if s.Name == name {
					if name == "llm-anthropic-oauth" {
						auth = llmproxy.AuthKindClaudeOAuth
					}
					return decrypt("bot", s.ID, s.KekID, s.WrappedDek, s.EncryptedValue, s.DomainMatch, s.MatchSubdomains, s.PathPrefix, s.AuthKind)
				}
			}
		}
		inherited, err := q.ListWorkspaceSecretsByWorkspace(ctx, ws)
		if err != nil {
			return nil, errors.New("provider credentials unavailable")
		}
		for _, name := range names {
			for _, s := range inherited {
				if s.Name == name {
					if name == "llm-anthropic-oauth" {
						auth = llmproxy.AuthKindClaudeOAuth
					}
					return decrypt("workspace", s.ID, s.KekID, s.WrappedDek, s.EncryptedValue, s.DomainMatch, s.MatchSubdomains, s.PathPrefix, s.AuthKind)
				}
			}
		}
		return nil, llmproxy.ErrSecretNotFound
	}
}

// LLMEndpointConfig resolves the workspace LLM endpoint bound to an
// openai-compatible bot (ADR-0059). The base URL is returned as registered;
// callers inside containers translate loopback hosts. A missing binding is
// ErrSecretNotFound, and an endpoint without an API key uses AuthKindNone.
func LLMEndpointConfig(ctx context.Context, q *db.Queries, ring *KeyRing, workspaceID, botID uuid.UUID) (*llmproxy.SecretConfig, error) {
	row, err := q.GetBotLLMEndpoint(ctx, db.GetBotLLMEndpointParams{
		WorkspaceID: pgtype.UUID{Bytes: workspaceID, Valid: true},
		ID:          pgtype.UUID{Bytes: botID, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, llmproxy.ErrSecretNotFound
	}
	if err != nil {
		return nil, errors.New("LLM endpoint unavailable")
	}
	cfg := &llmproxy.SecretConfig{UpstreamURL: row.BaseUrl, AuthKind: llmproxy.AuthKindNone}
	if len(row.EncryptedValue) == 0 {
		return cfg, nil
	}
	plaintext, err := ring.Decrypt(EnvelopeCiphertext{KeyID: row.KekID, WrappedDEK: row.WrappedDek, Ciphertext: row.EncryptedValue},
		SecretAAD(workspaceID, LLMEndpointAADScope, uuid.UUID(row.ID.Bytes)))
	if err != nil {
		return nil, errors.New("LLM endpoint credential cannot be decrypted")
	}
	cfg.AuthKind, cfg.SecretValue = llmproxy.AuthKindBearer, string(plaintext)
	return cfg, nil
}
