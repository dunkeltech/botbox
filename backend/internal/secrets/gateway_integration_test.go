// SPDX-License-Identifier: AGPL-3.0-only

package secrets_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	gatewayFixtureToken = "gw-fixture-token-51b"
	vendorFixtureKey    = "sk-ant-vendor-fixture"
	oauthFixtureToken   = "sk-ant-oat-fixture" //nolint:gosec // synthetic test fixture
)

type gatewaySeed struct {
	pool              *pgxpool.Pool
	q                 *db.Queries
	ring              *secrets.KeyRing
	ws, other         uuid.UUID
	claude, codex, pi uuid.UUID
	unbound, endpoint uuid.UUID
	foreign           uuid.UUID
}

func seedGateway(t *testing.T) gatewaySeed {
	t.Helper()
	ctx := context.Background()
	pool := pgtest.Open(t)
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	s := gatewaySeed{pool: pool, q: db.New(pool), ring: ring, ws: uuid.New(), other: uuid.New(),
		claude: uuid.New(), codex: uuid.New(), pi: uuid.New(), unbound: uuid.New(), endpoint: uuid.New(), foreign: uuid.New()}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for i, id := range []uuid.UUID{s.ws, s.other} {
		exec("INSERT INTO workspaces(id,name,slug) VALUES($1,$2,$2)", id, fmt.Sprintf("gw-ws-%d", i))
	}
	token, err := ring.Encrypt([]byte(gatewayFixtureToken), secrets.SecretAAD(s.ws, secrets.LLMEndpointAADScope, s.endpoint))
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO llm_endpoints(id,workspace_id,name,base_url,anthropic_base_url,auth_header,kek_id,wrapped_dek,encrypted_value)
		VALUES($1,$2,'Gateway','https://gateway.example/v1','https://gateway.example/v1','x-gateway-key',$3,$4,$5)`,
		s.endpoint, s.ws, token.KeyID, token.WrappedDEK, token.Ciphertext)
	exec("INSERT INTO llm_endpoints(id,workspace_id,name,base_url) VALUES($1,$2,'Foreign','https://foreign.example/v1')", s.foreign, s.other)
	for _, b := range []struct {
		id              uuid.UUID
		provider, model string
		endpoint        any
	}{
		{s.claude, "anthropic", "anthropic/claude-opus-5-5", s.endpoint},
		{s.codex, "openai", "openai/gpt-oss-120b", s.endpoint},
		{s.pi, "openai-compatible", "zai-org/GLM-5.3", s.endpoint},
		{s.unbound, "anthropic", "claude-opus-5-5", nil},
	} {
		exec(`INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model,llm_endpoint_id)
			VALUES($1,$2,'Bot','bot','cli',$3,$4,$5)`, b.id, s.ws, b.provider, b.model, b.endpoint)
	}
	// Vendor credentials exist for the whole workspace; a bound bot must
	// still never use them.
	s.addSecret(t, "workspace", uuid.Nil, "llm-anthropic", vendorFixtureKey)
	s.addSecret(t, "workspace", uuid.Nil, "llm-openai", "sk-openai-vendor-fixture")
	return s
}

func (s gatewaySeed) addSecret(t *testing.T, scope string, bot uuid.UUID, name, value string) {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	cipher, err := s.ring.Encrypt([]byte(value), fmt.Appendf(nil, "workspace:%s/scope:%s/id:%s", s.ws, scope, id))
	if err != nil {
		t.Fatal(err)
	}
	domain := "api.anthropic.com"
	if name == "llm-openai" {
		domain = "api.openai.com"
	}
	if scope == "bot" {
		_, err = s.pool.Exec(ctx, `INSERT INTO bot_secrets(id,workspace_id,bot_id,name,domain_match,auth_scheme,header_name,kek_id,wrapped_dek,encrypted_value,masked_preview)
			VALUES($1,$2,$3,$4,$5,'bearer','Authorization',$6,$7,$8,'masked')`, id, s.ws, bot, name, domain, cipher.KeyID, cipher.WrappedDEK, cipher.Ciphertext)
	} else {
		_, err = s.pool.Exec(ctx, `INSERT INTO workspace_secrets(id,workspace_id,name,domain_match,auth_scheme,header_name,kek_id,wrapped_dek,encrypted_value,masked_preview)
			VALUES($1,$2,$3,$4,'bearer','Authorization',$5,$6,$7,'masked')`, id, s.ws, name, domain, cipher.KeyID, cipher.WrappedDEK, cipher.Ciphertext)
	}
	if err != nil {
		t.Fatalf("seed %s secret %s: %v", scope, name, err)
	}
}

func (s gatewaySeed) resolve(t *testing.T, bot uuid.UUID, provider string) (*llmproxy.SecretConfig, error) {
	t.Helper()
	return secrets.CLIProviderResolver(s.q, s.ring, s.ws, bot)(context.Background(), bot.String(), provider)
}

func TestGatewayResolverRoutesBoundBotsWithoutVendorFallback(t *testing.T) {
	s := seedGateway(t)
	ctx := context.Background()

	cfg, err := s.resolve(t, s.claude, llmproxy.ProviderAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Gateway || cfg.AuthKind != llmproxy.AuthKindGatewayToken || cfg.SecretValue != gatewayFixtureToken ||
		cfg.AuthHeader != "x-gateway-key" || cfg.UpstreamURL != "https://gateway.example/v1" || cfg.GatewayToken != "" {
		t.Fatalf("claude gateway config = %+v", cfg)
	}

	// Codex needs the Responses API, which this gateway does not offer. The
	// workspace OpenAI key must not be used instead.
	if _, err := s.resolve(t, s.codex, llmproxy.ProviderOpenAI); !errors.Is(err, llmproxy.ErrSecretNotFound) {
		t.Fatalf("codex without responses: err=%v", err)
	}
	if _, err := s.pool.Exec(ctx, "UPDATE llm_endpoints SET openai_responses=true WHERE id=$1", s.endpoint); err != nil {
		t.Fatal(err)
	}
	if cfg, err := s.resolve(t, s.codex, llmproxy.ProviderOpenAI); err != nil || cfg.UpstreamURL != "https://gateway.example/v1" || cfg.SecretValue != gatewayFixtureToken {
		t.Fatalf("codex with responses = %+v err=%v", cfg, err)
	}

	// Pi keeps using the chat base URL, now with the gateway's header.
	if cfg, err := s.resolve(t, s.pi, llmproxy.ProviderOpenAICompatible); err != nil || cfg.AuthKind != llmproxy.AuthKindGatewayToken || cfg.AuthHeader != "x-gateway-key" {
		t.Fatalf("pi config = %+v err=%v", cfg, err)
	}

	// Routes without a gateway protocol stay closed for a bound bot.
	for _, provider := range []string{llmproxy.ProviderGoogle, llmproxy.ProviderOpenRouter, "unknown"} {
		if _, err := s.resolve(t, s.claude, provider); !errors.Is(err, llmproxy.ErrSecretNotFound) {
			t.Fatalf("%s on a bound bot: err=%v", provider, err)
		}
	}

	// Removing the Anthropic base fails closed instead of reaching api.anthropic.com.
	if _, err := s.pool.Exec(ctx, "UPDATE llm_endpoints SET anthropic_base_url=NULL WHERE id=$1", s.endpoint); err != nil {
		t.Fatal(err)
	}
	if cfg, err := s.resolve(t, s.claude, llmproxy.ProviderAnthropic); !errors.Is(err, llmproxy.ErrSecretNotFound) || cfg != nil {
		t.Fatalf("claude without anthropic base = %+v err=%v", cfg, err)
	}

	// An unbound bot keeps its vendor credential.
	if cfg, err := s.resolve(t, s.unbound, llmproxy.ProviderAnthropic); err != nil || cfg.Gateway || cfg.SecretValue != vendorFixtureKey {
		t.Fatalf("unbound bot = %+v err=%v", cfg, err)
	}
	// A pi route without a bound endpoint has no upstream at all.
	if _, err := s.resolve(t, s.unbound, llmproxy.ProviderOpenAICompatible); !errors.Is(err, llmproxy.ErrSecretNotFound) {
		t.Fatalf("pi route on unbound bot: err=%v", err)
	}
}

func TestGatewayResolverIsScopedByWorkspaceAndBot(t *testing.T) {
	s := seedGateway(t)
	// The same bot ID under another workspace finds no binding.
	resolveOther := secrets.CLIProviderResolver(s.q, s.ring, s.other, s.claude)
	if _, err := resolveOther(context.Background(), s.claude.String(), llmproxy.ProviderAnthropic); !errors.Is(err, llmproxy.ErrSecretNotFound) {
		t.Fatalf("cross-workspace resolve: err=%v", err)
	}
	if cfg, bound, err := secrets.GatewayConfig(context.Background(), s.q, s.ring, s.other, s.claude, llmproxy.ProviderAnthropic); bound || err != nil || cfg != nil {
		t.Fatalf("cross-workspace gateway: cfg=%+v bound=%v err=%v", cfg, bound, err)
	}
	// A request that claims another bot is refused before any lookup.
	if _, err := secrets.CLIProviderResolver(s.q, s.ring, s.ws, s.claude)(context.Background(), s.pi.String(), llmproxy.ProviderAnthropic); !errors.Is(err, llmproxy.ErrSecretNotFound) {
		t.Fatalf("foreign bot identity: err=%v", err)
	}
	// The schema refuses a binding to another workspace's endpoint.
	if _, err := s.pool.Exec(context.Background(), "UPDATE bots SET llm_endpoint_id=$2 WHERE id=$1", s.claude, s.foreign); err == nil {
		t.Fatal("cross-workspace binding accepted")
	}
}

func TestGatewayResolverExpiryAndUndecryptableToken(t *testing.T) {
	s := seedGateway(t)
	ctx := context.Background()
	expiry := time.Date(2026, 12, 11, 19, 0, 0, 0, time.UTC)
	if _, err := s.pool.Exec(ctx, "UPDATE llm_endpoints SET token_expires_at=$2 WHERE id=$1", s.endpoint, expiry); err != nil {
		t.Fatal(err)
	}
	if cfg, err := s.resolve(t, s.claude, llmproxy.ProviderAnthropic); err != nil || !cfg.TokenExpiresAt.Equal(expiry) {
		t.Fatalf("expiry = %+v err=%v", cfg, err)
	}
	// A token sealed for another endpoint must not decrypt, and the error
	// never contains the value.
	sealed, err := s.ring.Encrypt([]byte(gatewayFixtureToken), secrets.SecretAAD(s.other, secrets.LLMEndpointAADScope, s.endpoint))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, "UPDATE llm_endpoints SET kek_id=$2, wrapped_dek=$3, encrypted_value=$4 WHERE id=$1", s.endpoint, sealed.KeyID, sealed.WrappedDEK, sealed.Ciphertext); err != nil {
		t.Fatal(err)
	}
	_, err = s.resolve(t, s.claude, llmproxy.ProviderAnthropic)
	if err == nil || errors.Is(err, llmproxy.ErrSecretNotFound) || bytes.Contains([]byte(err.Error()), []byte(gatewayFixtureToken)) {
		t.Fatalf("undecryptable token: err=%v", err)
	}
}

func TestGatewayResolverPassesClaudeSubscriptionOnlyWhenAllowed(t *testing.T) {
	s := seedGateway(t)
	ctx := context.Background()
	s.addSecret(t, "workspace", uuid.Nil, "llm-anthropic-oauth", oauthFixtureToken+"-workspace")
	// API traffic uses a bearer token; subscriptions need a dedicated header.
	if _, err := s.pool.Exec(ctx, "UPDATE llm_endpoints SET auth_header='authorization' WHERE id=$1", s.endpoint); err != nil {
		t.Fatal(err)
	}

	// Without the endpoint's opt-in the subscription token never reaches the gateway.
	cfg, err := s.resolve(t, s.claude, llmproxy.ProviderAnthropic)
	if err != nil || cfg.AuthKind != llmproxy.AuthKindGatewayToken || cfg.SecretValue != gatewayFixtureToken {
		t.Fatalf("subscription without opt-in = %+v err=%v", cfg, err)
	}

	if cfg.AuthHeader != "authorization" {
		t.Fatalf("api key mode header = %q", cfg.AuthHeader)
	}
	if _, err := s.pool.Exec(ctx, "UPDATE llm_endpoints SET anthropic_subscription_header='x-sub-key' WHERE id=$1", s.endpoint); err != nil {
		t.Fatal(err)
	}
	cfg, err = s.resolve(t, s.claude, llmproxy.ProviderAnthropic)
	if err != nil || cfg.AuthKind != llmproxy.AuthKindClaudeOAuth || cfg.SecretValue != oauthFixtureToken+"-workspace" ||
		cfg.GatewayToken != gatewayFixtureToken || cfg.AuthHeader != "x-sub-key" || !cfg.Gateway {
		t.Fatalf("workspace subscription = %+v err=%v", cfg, err)
	}
	// AuthMode tells the sandbox to start Claude in subscription mode.
	if mode, err := llmproxy.AuthMode(ctx, secrets.CLIProviderResolver(s.q, s.ring, s.ws, s.claude), s.claude.String(), llmproxy.ProviderAnthropic); err != nil || mode != "oauth" {
		t.Fatalf("auth mode=%q err=%v", mode, err)
	}

	// A bot secret overrides the workspace secret, as without a gateway.
	s.addSecret(t, "bot", s.claude, "llm-anthropic-oauth", oauthFixtureToken+"-bot")
	if cfg, err = s.resolve(t, s.claude, llmproxy.ProviderAnthropic); err != nil || cfg.SecretValue != oauthFixtureToken+"-bot" {
		t.Fatalf("bot subscription = %+v err=%v", cfg, err)
	}

	// The subscription never travels on other routes.
	if _, err := s.pool.Exec(ctx, "UPDATE llm_endpoints SET openai_responses=true WHERE id=$1", s.endpoint); err != nil {
		t.Fatal(err)
	}
	if cfg, err = s.resolve(t, s.claude, llmproxy.ProviderOpenAI); err != nil || cfg.AuthKind != llmproxy.AuthKindGatewayToken || cfg.AuthHeader != "authorization" {
		t.Fatalf("openai route = %+v err=%v", cfg, err)
	}

	// The schema refuses the opt-in with the gateway token in Authorization.
	if _, err := s.pool.Exec(ctx, "UPDATE llm_endpoints SET anthropic_subscription_header='authorization' WHERE id=$1", s.endpoint); err == nil {
		t.Fatal("subscription token header authorization accepted by the schema")
	}

	// Without a gateway token the subscription is refused, not sent alone.
	if _, err := s.pool.Exec(ctx, "UPDATE llm_endpoints SET kek_id='', wrapped_dek=NULL, encrypted_value=NULL WHERE id=$1", s.endpoint); err != nil {
		t.Fatal(err)
	}
	if _, err := s.resolve(t, s.claude, llmproxy.ProviderAnthropic); !errors.Is(err, llmproxy.ErrSecretNotFound) {
		t.Fatalf("subscription without gateway token: err=%v", err)
	}
}

func TestGatewaySchemaLimitsBindingsAndHeaders(t *testing.T) {
	s := seedGateway(t)
	ctx := context.Background()
	for name, sql := range map[string]string{
		"openrouter bound":           "UPDATE bots SET llm_provider='openrouter', llm_model='openrouter/auto' WHERE id='" + s.claude.String() + "'",
		"google-acp bound":           "UPDATE bots SET llm_provider='google-acp' WHERE id='" + s.claude.String() + "'",
		"pi unbound":                 "UPDATE bots SET llm_endpoint_id=NULL WHERE id='" + s.pi.String() + "'",
		"header with space":          "UPDATE llm_endpoints SET auth_header='x gateway' WHERE id='" + s.endpoint.String() + "'",
		"header upper case":          "UPDATE llm_endpoints SET auth_header='X-Key' WHERE id='" + s.endpoint.String() + "'",
		"anthropic base url":         "UPDATE llm_endpoints SET anthropic_base_url='ftp://x' WHERE id='" + s.endpoint.String() + "'",
		"gemini base query":          "UPDATE llm_endpoints SET gemini_base_url='https://x/?k=1' WHERE id='" + s.endpoint.String() + "'",
		"subscription w/o anthropic": "UPDATE llm_endpoints SET anthropic_base_url=NULL, anthropic_subscription_header='x-sub' WHERE id='" + s.endpoint.String() + "'",
		"subscription header case":   "UPDATE llm_endpoints SET anthropic_subscription_header='X-Sub' WHERE id='" + s.endpoint.String() + "'",
	} {
		if _, err := s.pool.Exec(ctx, sql); err == nil {
			t.Errorf("%s accepted by the schema", name)
		}
	}
	// Claude Code, Codex and agy bots may drop their gateway.
	if _, err := s.pool.Exec(ctx, "UPDATE bots SET llm_endpoint_id=NULL WHERE id=$1", s.claude); err != nil {
		t.Fatalf("unbind claude: %v", err)
	}
}
