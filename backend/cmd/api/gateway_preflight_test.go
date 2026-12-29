// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// gatewayComputer records how the preflight started the CLI.
type gatewayComputer struct {
	compute.Driver
	calls        int
	cli, model   string
	subscription bool
	options      compute.CLIRunOptions
}

func (*gatewayComputer) CLIProxyReady(context.Context, compute.EnvID) error { return nil }

func (d *gatewayComputer) RunCLI(ctx context.Context, _ compute.EnvID, cli, _, _, model string, emit func(engine.Event) error) error {
	d.calls++
	d.cli, d.model, d.options = cli, model, compute.CLIRunOptionsFrom(ctx)
	return emit(engine.Event{Kind: engine.EventKindMessage, Text: "fixture reply"})
}

func (d *gatewayComputer) RunCLIWithSubscription(ctx context.Context, id compute.EnvID, cli, prompt, resume, model string, subscription bool, emit func(engine.Event) error) error {
	d.subscription = subscription
	return d.RunCLI(ctx, id, cli, prompt, resume, model, emit)
}

func TestGatewayPreflightPinsModelsChecksExpiryAndKeepsSubscription(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := context.Background()
	ws, bot, endpoint := uuid.New(), uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{5}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO workspaces(id,name,slug) VALUES($1,'gw-preflight','gw-preflight')", ws)
	token, err := ring.Encrypt([]byte("gw-preflight-token"), secrets.SecretAAD(ws, secrets.LLMEndpointAADScope, endpoint))
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO llm_endpoints(id,workspace_id,name,base_url,anthropic_base_url,auth_header,kek_id,wrapped_dek,encrypted_value)
		VALUES($1,$2,'Gateway','https://gateway.example/v1','https://gateway.example/v1','x-gateway-key',$3,$4,$5)`,
		endpoint, ws, token.KeyID, token.WrappedDEK, token.Ciphertext)
	exec(`INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model,llm_endpoint_id)
		VALUES($1,$2,'Claude','claude','cli','anthropic','anthropic/claude-opus-5-5',$3)`, bot, ws, endpoint)
	exec("INSERT INTO environments(bot_id,driver,env_id,status) VALUES($1,'docker','gw-id','running')", bot)
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

	computer := &gatewayComputer{}
	run := func(want string) {
		t.Helper()
		config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(bot)})
		if err != nil {
			t.Fatal(err)
		}
		session := engine.Session{WorkspaceID: ws, BotID: bot, ConversationID: uuid.New(), Bot: config, Messages: []db.Message{{Content: "hi"}}}
		err = runCLITurn(ctx, pool, q, ring, computer, session, func(engine.Event) error { return nil })
		if engine.TurnFailureCode(err) != want && (want != "" || err != nil) {
			t.Fatalf("failure=%v want=%q", err, want)
		}
	}

	// API key mode: Claude Code runs with the gateway model for every helper.
	run("")
	if computer.calls != 1 || computer.cli != "claude" || computer.model != "anthropic/claude-opus-5-5" || computer.subscription || !computer.options.PinHelperModels {
		t.Fatalf("api key run = %+v", computer)
	}

	if computer.options.Effort != "" {
		t.Fatalf("default effort sent %q", computer.options.Effort)
	}
	exec("UPDATE bots SET llm_effort='xhigh' WHERE id=$1", bot)
	run("")
	if computer.calls != 2 || computer.options.Effort != "xhigh" || computer.options.Summary || !computer.options.PinHelperModels {
		t.Fatalf("effort run = %+v", computer)
	}
	computer.calls = 1

	// An expired token stops the turn before the CLI starts.
	exec("UPDATE llm_endpoints SET token_expires_at=now() - interval '1 minute' WHERE id=$1", endpoint)
	run(engine.FailureGatewayTokenExpired)
	if computer.calls != 1 {
		t.Fatal("CLI started with an expired gateway token")
	}
	exec("UPDATE llm_endpoints SET token_expires_at=$2 WHERE id=$1", endpoint, time.Now().Add(12*time.Hour))
	run("")
	if computer.calls != 2 {
		t.Fatalf("calls=%d after renewal", computer.calls)
	}

	// Subscription mode keeps Claude's own models and needs no pinning.
	oauthID := uuid.New()
	oauth, err := ring.Encrypt([]byte("sk-ant-oat-preflight"), fmt.Appendf(nil, "workspace:%s/scope:bot/id:%s", ws, oauthID))
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO bot_secrets(id,workspace_id,bot_id,name,domain_match,auth_scheme,header_name,kek_id,wrapped_dek,encrypted_value,masked_preview)
		VALUES($1,$2,$3,'llm-anthropic-oauth','api.anthropic.com','bearer','Authorization',$4,$5,$6,'masked')`,
		oauthID, ws, bot, oauth.KeyID, oauth.WrappedDEK, oauth.Ciphertext)
	exec("UPDATE llm_endpoints SET anthropic_subscription_header='x-gateway-key' WHERE id=$1", endpoint)
	exec("UPDATE bots SET llm_model='claude-opus-5-5' WHERE id=$1", bot)
	run("")
	if computer.calls != 3 || !computer.subscription || computer.options.Effort != "xhigh" || computer.options.PinHelperModels || computer.model != "claude-opus-5-5" {
		t.Fatalf("subscription run = %+v", computer)
	}

	// A gateway without the Anthropic protocol fails closed as missing credentials.
	exec("UPDATE llm_endpoints SET anthropic_subscription_header=NULL, anthropic_base_url=NULL WHERE id=$1", endpoint)
	run(engine.FailureCredentialsMissing)
	if computer.calls != 3 {
		t.Fatal("CLI started without a gateway protocol")
	}
}
