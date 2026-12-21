// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/computermcp"
	"github.com/dunkeltech/botbox/backend/internal/desk"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"time"
)

type preflightComputer struct {
	compute.Driver
	proxyErr           error
	runErr             error
	calls              int
	subscription       bool
	googleCloudProject string
	endpointModel      string
	contextWindow      uint32
	imageInput         bool
}

type acpPreflightComputer struct {
	preflightComputer
	nativeCalls int
}

func (d *acpPreflightComputer) RunAgyACP(_ context.Context, id compute.EnvID, prompt, session, model string, tools *computermcp.Session, emit func(engine.Event) error) error {
	d.nativeCalls++
	if id != "native-id" || model != "gemini-3.8-flash" || !strings.Contains(prompt, "user fixture") || session != "" || tools == nil {
		return errors.New("wrong ACP turn")
	}
	return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "fixture reply"})
}

func (*acpPreflightComputer) OpenTerminal(context.Context, compute.EnvID, computermcp.Command) (computermcp.Terminal, error) {
	return nil, errors.New("unexpected command")
}

func (*acpPreflightComputer) DesktopAction(context.Context, compute.EnvID, string, []byte) (desk.Result, error) {
	return desk.Result{}, errors.New("unexpected desktop action")
}

func TestAgyACPPreflightUsesNativeRunnerWithoutWorkspaceCredential(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := t.Context()
	workspace, other, bot := uuid.New(), uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{workspace, other} {
		if _, err := pool.Exec(ctx, "INSERT INTO workspaces(id,name,slug) VALUES($1,$2,$2)", id, id.String()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model) VALUES($1,$2,'Gem','gem','cli',$3,'gemini-3.8-flash')", bot, workspace, bots.AgyACPProvider); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO environments(bot_id,driver,env_id,status) VALUES($1,'docker','native-id','running')", bot); err != nil {
		t.Fatal(err)
	}
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(workspace), ID: pg(bot)})
	if err != nil {
		t.Fatal(err)
	}
	computer := &acpPreflightComputer{}
	input := engine.Session{WorkspaceID: other, BotID: bot, ConversationID: uuid.New(), Bot: config, Messages: []db.Message{{Content: "user fixture"}}}
	emit := func(engine.Event) error { return nil }
	if err := runCLITurn(ctx, pool, q, nil, computer, input, emit); err == nil || computer.nativeCalls != 0 {
		t.Fatal("a different workspace reached the ACP runtime")
	}
	input.WorkspaceID = workspace
	if err := runCLITurn(ctx, pool, q, nil, computer, input, emit); err != nil {
		t.Fatal(err)
	}
	if computer.calls != 0 || computer.nativeCalls != 1 {
		t.Fatal("native runner should start without a hosted credential")
	}
}

// knowledgeComputer calls a knowledge tool like agy does during its turn.
type knowledgeComputer struct {
	acpPreflightComputer
	callErr  error
	buildErr error
}

func (d *knowledgeComputer) RunAgyACP(ctx context.Context, _ compute.EnvID, _, _, _ string, tools *computermcp.Session, _ func(engine.Event) error) error {
	_, d.callErr = tools.Call(ctx, "knowledge_search", json.RawMessage(`{"query":"mail"}`))
	_, d.buildErr = tools.Call(ctx, "submit_step_result", json.RawMessage(`{"summary":"Done"}`))
	return nil
}

func TestACPComputerToolsRequireTheActiveUncontrolledTurn(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := t.Context()
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	workspace, user, bot, conversation, message, turn := id(), id(), id(), id(), id(), id()
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	run("INSERT INTO workspaces(id,name,slug) VALUES($1,'ACP fixture','acp-tools')", workspace)
	run("INSERT INTO users(id,email,password_hash,display_name) VALUES($1,'acp@example.test','fixture','Owner')", user)
	run("INSERT INTO workspace_members(workspace_id,user_id,role) VALUES($1,$2,'owner')", workspace, user)
	run("INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model) VALUES($1,$2,'Gem','gem','cli','google-acp','fixture')", bot, workspace)
	run("INSERT INTO environments(bot_id,driver,env_id,status) VALUES($1,'docker','work-id','running')", bot)
	run("INSERT INTO conversations(id,workspace_id,user_id,bot_id) VALUES($1,$2,$3,$4)", conversation, workspace, user, bot)
	run("INSERT INTO messages(id,workspace_id,conversation_id,sender_type,sender_user_id,content) VALUES($1,$2,$3,'user',$4,'fixture')", message, workspace, conversation, user)
	run("INSERT INTO bot_turns(id,workspace_id,bot_id,conversation_id,message_id,status) VALUES($1,$2,$3,$4,$5,'running')", turn, workspace, bot, conversation, message)

	approved := db.CanRunACPComputerToolParams{WorkspaceID: workspace, BotID: bot, TurnID: turn, EnvID: "work-id"}
	check := func(params db.CanRunACPComputerToolParams, want bool) {
		t.Helper()
		actual, err := q.CanRunACPComputerTool(ctx, params)
		if err != nil || actual != want {
			t.Fatalf("tool authorization = %v, %v, want %v", actual, err, want)
		}
	}
	check(approved, true)

	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: workspace, ID: bot})
	if err != nil {
		t.Fatal(err)
	}
	var searched []string
	session := engine.Session{WorkspaceID: workspace.Bytes, BotID: bot.Bytes, ConversationID: conversation.Bytes, TurnID: turn.Bytes, Bot: config, Messages: []db.Message{{Content: "fixture"}},
		KnowledgeTool: func(_ context.Context, name string, args json.RawMessage) (string, error) {
			searched = append(searched, name+string(args))
			return "{}", nil
		}}
	var buildErr error
	search := func() error {
		t.Helper()
		computer := &knowledgeComputer{}
		if err := runCLITurn(ctx, pool, q, nil, computer, session, func(engine.Event) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if session.BuildTool == nil && computer.buildErr == nil {
			t.Fatal("a chat turn accepted a build tool call")
		}
		if session.BuildTool != nil {
			buildErr = computer.buildErr
		}
		return computer.callErr
	}
	if err := search(); err != nil || len(searched) != 1 || searched[0] != `knowledge_search{"query":"mail"}` {
		t.Fatalf("knowledge call = %v, %v", searched, err)
	}
	reported := 0
	session.BuildTool = func(context.Context, string, json.RawMessage) (string, error) {
		reported++
		return "Saved.", nil
	}
	if err := search(); err != nil || buildErr != nil || reported != 1 {
		t.Fatalf("build call = %d, %v, %v", reported, buildErr, err)
	}
	searched = searched[:1]

	check(db.CanRunACPComputerToolParams{WorkspaceID: id(), BotID: bot, TurnID: turn, EnvID: "work-id"}, false)
	check(db.CanRunACPComputerToolParams{WorkspaceID: workspace, BotID: bot, TurnID: id(), EnvID: "work-id"}, false)
	check(db.CanRunACPComputerToolParams{WorkspaceID: workspace, BotID: bot, TurnID: turn, EnvID: "stale-id"}, false)
	run("UPDATE environments SET control_holder_user_id=$1 WHERE bot_id=$2", user, bot)
	check(approved, false)
	run("UPDATE environments SET control_holder_user_id=NULL WHERE bot_id=$1", bot)
	run("INSERT INTO bot_runtime(workspace_id,bot_id,paused) VALUES($1,$2,true)", workspace, bot)
	check(approved, false)
	run("UPDATE bot_runtime SET paused=false WHERE workspace_id=$1 AND bot_id=$2", workspace, bot)
	run("UPDATE bot_turns SET stop_requested=true WHERE workspace_id=$1 AND id=$2", workspace, turn)
	check(approved, false)
	if err := search(); err == nil || len(searched) != 1 {
		t.Fatalf("a stopped turn reached the knowledge base: %v, %v", searched, err)
	}
	if buildErr == nil || reported != 1 {
		t.Fatalf("a stopped turn reported a build result: %d, %v", reported, buildErr)
	}
}

func (d *preflightComputer) CLIProxyReady(context.Context, compute.EnvID) error { return d.proxyErr }
func (d *preflightComputer) RunCLI(_ context.Context, _ compute.EnvID, cli, prompt, _, model string, emit func(engine.Event) error) error {
	d.calls++
	if (cli != "claude" && cli != "codex" && cli != "agy") || strings.Contains(prompt, "fixture-private") {
		return errors.New("unsafe CLI input")
	}
	if cli == "claude" && model != "sonnet" {
		return errors.New("unsafe claude model")
	}
	if d.runErr != nil {
		return d.runErr
	}
	return emit(engine.Event{Kind: engine.EventKindMessage, Text: "fixture reply"})
}

func (d *preflightComputer) RunCLIWithSubscription(ctx context.Context, id compute.EnvID, cli, prompt, resume, model string, subscription bool, emit func(engine.Event) error) error {
	d.subscription = subscription
	return d.RunCLI(ctx, id, cli, prompt, resume, model, emit)
}

func (d *preflightComputer) RunCLIGoogleCloud(ctx context.Context, id compute.EnvID, cli, prompt, resume, model, project string, emit func(engine.Event) error) error {
	d.googleCloudProject = project
	return d.RunCLI(ctx, id, cli, prompt, resume, model, emit)
}

func (d *preflightComputer) RunCLIOpenAICompatible(_ context.Context, _ compute.EnvID, prompt, _, model string, contextWindow uint32, imageInput bool, emit func(engine.Event) error) error {
	d.calls++
	if strings.Contains(prompt, "fixture-private") {
		return errors.New("unsafe CLI input")
	}
	d.endpointModel, d.contextWindow, d.imageInput = model, contextWindow, imageInput
	return emit(engine.Event{Kind: engine.EventKindMessage, Text: "fixture reply"})
}

func TestOpenAICompatiblePreflightNeedsEndpointButNoSecret(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := context.Background()
	ws, other, bot, endpoint, foreign := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for i, id := range []uuid.UUID{ws, other} {
		if _, err := pool.Exec(ctx, "INSERT INTO workspaces(id,name,slug) VALUES($1,$2,$2)", id, fmt.Sprintf("oc-ws-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct{ id, ws uuid.UUID }{{endpoint, ws}, {foreign, other}} {
		if _, err := pool.Exec(ctx, "INSERT INTO llm_endpoints(id,workspace_id,name,base_url) VALUES($1,$2,'LM Studio','http://localhost:1234/v1')", row.id, row.ws); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model,llm_endpoint_id,llm_context_window,llm_image_input)
		VALUES($1,$2,'Local','local','cli','openai-compatible','qwen2.5-coder:7b',$3,65536,true)`, bot, ws, endpoint); err != nil {
		t.Fatal(err)
	}
	// A bot cannot point at another workspace's endpoint, even directly in the database.
	if _, err := pool.Exec(ctx, "UPDATE bots SET llm_endpoint_id=$2 WHERE id=$1", bot, foreign); err == nil {
		t.Fatal("cross-workspace endpoint binding accepted by the schema")
	}
	if _, err := pool.Exec(ctx, "INSERT INTO environments(bot_id,driver,env_id,status) VALUES($1,'docker','oc-id','running')", bot); err != nil {
		t.Fatal(err)
	}
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(bot)})
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{4}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	computer := &preflightComputer{}
	run := func(session engine.Session, want string) {
		t.Helper()
		err := runCLITurn(ctx, pool, q, ring, computer, session, func(engine.Event) error { return nil })
		if engine.TurnFailureCode(err) != want && (want != "" || err != nil) {
			t.Fatalf("failure=%v want=%q", err, want)
		}
	}
	session := engine.Session{WorkspaceID: ws, BotID: bot, ConversationID: uuid.New(), Bot: config, Messages: []db.Message{{Content: "hi"}}}

	// A keyless endpoint needs no provider secret.
	run(session, "")
	if computer.calls != 1 || computer.endpointModel != "qwen2.5-coder:7b" || computer.contextWindow != 65536 || !computer.imageInput || computer.subscription {
		t.Fatalf("calls=%d model=%q window=%d image=%v", computer.calls, computer.endpointModel, computer.contextWindow, computer.imageInput)
	}

	// A key that does not decrypt for this endpoint is unavailable, not missing.
	cipher, err := ring.Encrypt([]byte("sk-endpoint"), secrets.SecretAAD(other, secrets.LLMEndpointAADScope, endpoint))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE llm_endpoints SET kek_id=$2, wrapped_dek=$3, encrypted_value=$4 WHERE id=$1", endpoint, cipher.KeyID, cipher.WrappedDEK, cipher.Ciphertext); err != nil {
		t.Fatal(err)
	}
	run(session, engine.FailureCredentialsUnavailable)
	if computer.calls != 1 {
		t.Fatal("Pi started with an unreadable endpoint key")
	}

	// A turn that still carries the old provider after a switch away from the
	// endpoint finds no binding and must not start Pi against it.
	if _, err = pool.Exec(ctx, `UPDATE bots SET llm_provider='openrouter', llm_model='openrouter/auto', llm_endpoint_id=NULL,
		llm_context_window=NULL, llm_image_input=false WHERE id=$1`, bot); err != nil {
		t.Fatal(err)
	}
	run(session, engine.FailureCredentialsMissing)
	if computer.calls != 1 {
		t.Fatal("Pi started without a bound endpoint")
	}
}

func TestClaudeSonnetPreflightAndPrivateCredentials(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := context.Background()
	ws, bot := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO workspaces(id,name,slug) VALUES($1,'Fixture','fixture')", ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model) VALUES($1,$2,'Atlas','atlas','cli','anthropic','sonnet')", bot, ws); err != nil {
		t.Fatal(err)
	}
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(bot)})
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{1}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	computer := &preflightComputer{}
	session := engine.Session{WorkspaceID: ws, BotID: bot, ConversationID: uuid.New(), Bot: config, Messages: []db.Message{{Content: "hi"}}}
	run := func(want string) {
		t.Helper()
		err := runCLITurn(ctx, pool, q, ring, computer, session, func(engine.Event) error { return nil })
		if want == "" {
			if err != nil {
				t.Fatalf("configured CLI rejected: %v", err)
			}
			return
		}
		if engine.TurnFailureCode(err) != want {
			t.Fatalf("failure=%s want=%s", engine.TurnFailureCode(err), want)
		}
		if strings.Contains(err.Error(), "fixture-private") {
			t.Fatal("private cause exposed")
		}
	}
	run(engine.FailureComputerNotRunning)
	if _, err = pool.Exec(ctx, "INSERT INTO environments(bot_id,driver,env_id,status) SELECT id,'fake','fake-id','running' FROM bots WHERE workspace_id=$1 AND id=$2", ws, bot); err != nil {
		t.Fatal(err)
	}
	run(engine.FailureComputerRestart)
	if _, err = q.UpdateEnvironmentStatus(ctx, db.UpdateEnvironmentStatusParams{BotID: pg(bot), Status: "stopped"}); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE environments SET driver='docker' WHERE bot_id IN (SELECT id FROM bots WHERE workspace_id=$1 AND id=$2)", ws, bot); err != nil {
		t.Fatal(err)
	}
	run(engine.FailureComputerNotRunning)
	if _, err = q.UpdateEnvironmentStatus(ctx, db.UpdateEnvironmentStatusParams{BotID: pg(bot), Status: "running"}); err != nil {
		t.Fatal(err)
	}
	computer.proxyErr = errors.New("fixture-private-proxy-config")
	run(engine.FailureProxyUnavailable)
	computer.proxyErr = nil
	run(engine.FailureCredentialsMissing)
	if computer.calls != 0 {
		t.Fatal("CLI started before preflight passed")
	}
	id := uuid.New()
	ciphertext, err := ring.Encrypt([]byte("fixture-private-provider-key"), fmt.Appendf(nil, "workspace:%s/scope:bot/id:%s", ws, id))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.CreateBotSecret(ctx, db.CreateBotSecretParams{ID: pg(id), WorkspaceID: pg(ws), BotID: pg(bot), Name: "llm-anthropic", DomainMatch: "api.anthropic.com", AuthScheme: "header", HeaderName: "x-api-key", KekID: ciphertext.KeyID, WrappedDek: ciphertext.WrappedDEK, EncryptedValue: ciphertext.Ciphertext, MaskedPreview: "masked"}); err != nil {
		t.Fatal(err)
	}
	run("")
	if computer.calls != 1 {
		t.Fatalf("CLI calls=%d", computer.calls)
	}
	oauthID := uuid.New()
	oauthCipher, err := ring.Encrypt([]byte("fixture-private-subscription-token"), fmt.Appendf(nil, "workspace:%s/scope:bot/id:%s", ws, oauthID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.CreateBotSecret(ctx, db.CreateBotSecretParams{ID: pg(oauthID), WorkspaceID: pg(ws), BotID: pg(bot), Name: "llm-anthropic-oauth", DomainMatch: "api.anthropic.com", AuthScheme: "bearer", HeaderName: "Authorization", KekID: oauthCipher.KeyID, WrappedDek: oauthCipher.WrappedDEK, EncryptedValue: oauthCipher.Ciphertext, MaskedPreview: "masked"}); err != nil {
		t.Fatal(err)
	}
	run("")
	if !computer.subscription {
		t.Fatal("subscription token did not select native OAuth CLI mode")
	}
	computer.runErr = errors.New("fixture-private-provider-key")
	run(engine.FailureProvider)
	computer.runErr = engine.Stream(ctx, "claude", io.NopCloser(strings.NewReader(`{"type":"assistant","message":"fixture-private"}`)), nil, func(engine.Event) error { return nil })
	if computer.runErr == nil {
		t.Fatal("malformed stream accepted")
	}
	run(engine.FailureStreamFormat)
	// An output limit must not read as a provider failure.
	computer.runErr = engine.WithFailureCode(engine.FailureOutputLimit, engine.ErrOutputLimit)
	run(engine.FailureOutputLimit)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	err = runCLITurn(canceled, pool, q, ring, computer, session, func(engine.Event) error { return nil })
	if !errors.Is(err, context.Canceled) || computer.calls != 5 {
		t.Fatal("canceled request reached CLI")
	}
}

func TestCodexOpenAIPlanSecretPreflight(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := context.Background()
	ws, bot := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO workspaces(id,name,slug) VALUES($1,'CodexWS','codex-ws')", ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model) VALUES($1,$2,'Codex','codex','cli','openai','gpt-5')", bot, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO environments(bot_id,driver,env_id,status) SELECT id,'docker','codex-id','running' FROM bots WHERE workspace_id=$1 AND id=$2", ws, bot); err != nil {
		t.Fatal(err)
	}
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(bot)})
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{2}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	computer := &preflightComputer{}
	session := engine.Session{WorkspaceID: ws, BotID: bot, ConversationID: uuid.New(), Bot: config, Messages: []db.Message{{Content: "hi"}}}

	// Missing llm-openai fails with credentials_missing.
	if err = runCLITurn(ctx, pool, q, ring, computer, session, func(engine.Event) error { return nil }); engine.TurnFailureCode(err) != engine.FailureCredentialsMissing {
		t.Fatalf("missing secret failure=%s want=%s", engine.TurnFailureCode(err), engine.FailureCredentialsMissing)
	}

	// Workspace-level openai_plan secret enables Codex CLI turns.
	wsSecretID := uuid.New()
	payload, err := secrets.MarshalOpenAIPlanTokens(secrets.OpenAIPlanTokens{
		Access:   "fixture-private-access",
		Refresh:  "fixture-private-refresh",
		Expires:  time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
		ClientID: "oaiapp_fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	wsCipher, err := ring.Encrypt(payload, secrets.SecretAAD(ws, "workspace", wsSecretID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.UpsertCodexPlanWorkspaceSecret(ctx, db.UpsertCodexPlanWorkspaceSecretParams{
		ID: pg(wsSecretID), WorkspaceID: pg(ws), KekID: wsCipher.KeyID, WrappedDek: wsCipher.WrappedDEK, EncryptedValue: wsCipher.Ciphertext, MaskedPreview: "fixt...cess",
	}); err != nil {
		t.Fatal(err)
	}
	if err = runCLITurn(ctx, pool, q, ring, computer, session, func(engine.Event) error { return nil }); err != nil {
		t.Fatalf("codex openai_plan preflight failed: %v", err)
	}
	if computer.calls != 1 {
		t.Fatalf("CLI calls=%d want=1", computer.calls)
	}

	// Reconnect-required state blocks turn before running CLI.
	if _, err = q.UpdateWorkspaceSecretOpenAIPlanTokens(ctx, db.UpdateWorkspaceSecretOpenAIPlanTokensParams{
		WorkspaceID: pg(ws), ID: pg(wsSecretID), AuthKind: secrets.SecretAuthKindOpenAIPlanReconnect,
		KekID: wsCipher.KeyID, WrappedDek: wsCipher.WrappedDEK, EncryptedValue: wsCipher.Ciphertext, MaskedPreview: "reco...nect",
	}); err != nil {
		t.Fatal(err)
	}
	if err = runCLITurn(ctx, pool, q, ring, computer, session, func(engine.Event) error { return nil }); engine.TurnFailureCode(err) != engine.FailureCredentialsUnavailable {
		t.Fatalf("reconnect failure=%s want=%s", engine.TurnFailureCode(err), engine.FailureCredentialsUnavailable)
	}
	if computer.calls != 1 {
		t.Fatal("CLI ran while reconnect was required")
	}
}

// agy turns need the Gemini API key in llm-google like the other CLIs need
// their keys. Before ADR-0040 they started without any credential check.
func TestAgyGeminiKeyPreflight(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := context.Background()
	ws, other, bot := uuid.New(), uuid.New(), uuid.New()
	for i, id := range []uuid.UUID{ws, other} {
		if _, err := pool.Exec(ctx, "INSERT INTO workspaces(id,name,slug) VALUES($1,$2,$2)", id, fmt.Sprintf("agy-ws-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model) VALUES($1,$2,'Gem','gem','cli','google','gemini-3.8-flash')", bot, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO environments(bot_id,driver,env_id,status) VALUES($1,'docker','agy-id','running')", bot); err != nil {
		t.Fatal(err)
	}
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(bot)})
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	computer := &preflightComputer{}
	session := engine.Session{WorkspaceID: ws, BotID: bot, ConversationID: uuid.New(), Bot: config, Messages: []db.Message{{Content: "hi"}}}
	run := func(want string) {
		t.Helper()
		err := runCLITurn(ctx, pool, q, ring, computer, session, func(engine.Event) error { return nil })
		if engine.TurnFailureCode(err) != want && (want != "" || err != nil) {
			t.Fatalf("failure=%v want=%q", err, want)
		}
		if err != nil && strings.Contains(err.Error(), "fixture-private") {
			t.Fatal("private cause exposed")
		}
	}
	workspaceSecret := func(workspace uuid.UUID, domain string, aad []byte) {
		t.Helper()
		id := uuid.New()
		if aad == nil {
			aad = secrets.SecretAAD(workspace, "workspace", id)
		}
		cipher, err := ring.Encrypt([]byte("fixture-private-gemini-key"), aad)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = q.CreateWorkspaceSecret(ctx, db.CreateWorkspaceSecretParams{ID: pg(id), WorkspaceID: pg(workspace), Name: "llm-google", DomainMatch: domain, AuthScheme: "header", HeaderName: "x-goog-api-key", KekID: cipher.KeyID, WrappedDek: cipher.WrappedDEK, EncryptedValue: cipher.Ciphertext, MaskedPreview: "masked"}); err != nil {
			t.Fatal(err)
		}
	}

	run(engine.FailureCredentialsMissing)
	// A key of another workspace is never used.
	workspaceSecret(other, "generativelanguage.googleapis.com", nil)
	run(engine.FailureCredentialsMissing)
	if computer.calls != 0 {
		t.Fatal("agy started without a Gemini key")
	}
	// A key that does not decrypt for this workspace is unavailable, not missing.
	workspaceSecret(ws, "generativelanguage.googleapis.com", secrets.SecretAAD(other, "workspace", uuid.New()))
	run(engine.FailureCredentialsUnavailable)
	if computer.calls != 0 {
		t.Fatal("agy started with an unreadable Gemini key")
	}
	if _, err = pool.Exec(ctx, "DELETE FROM workspace_secrets WHERE workspace_id=$1", ws); err != nil {
		t.Fatal(err)
	}
	// The secret must be bound to the Gemini API host.
	workspaceSecret(ws, "api.openai.com", nil)
	run(engine.FailureCredentialsMissing)
	if _, err = pool.Exec(ctx, "DELETE FROM workspace_secrets WHERE workspace_id=$1", ws); err != nil {
		t.Fatal(err)
	}
	workspaceSecret(ws, "googleapis.com", nil)
	run(engine.FailureCredentialsMissing)
	if _, err = pool.Exec(ctx, "UPDATE workspace_secrets SET match_subdomains=true WHERE workspace_id=$1", ws); err != nil {
		t.Fatal(err)
	}
	run("")
	if computer.calls != 1 || computer.subscription {
		t.Fatalf("calls=%d subscription=%v", computer.calls, computer.subscription)
	}
}

func TestAgyGoogleCloudPreflight(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := context.Background()
	ws, other, bot := uuid.New(), uuid.New(), uuid.New()
	for i, id := range []uuid.UUID{ws, other} {
		if _, err := pool.Exec(ctx, "INSERT INTO workspaces(id,name,slug) VALUES($1,$2,$2)", id, fmt.Sprintf("gc-ws-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model,google_cloud_project) VALUES($1,$2,'Vertex','vtx','cli','google-cloud','gemini-3.8-flash','fixture-gcp-project')", bot, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO environments(bot_id,driver,env_id,status) VALUES($1,'docker','gc-id','running')", bot); err != nil {
		t.Fatal(err)
	}
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(bot)})
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	privateKeyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	saJSON, err := json.Marshal(map[string]string{ //nolint:gosec // synthetic test fixture
		"type":           "service_account",
		"project_id":     "fixture-gcp-project",
		"private_key_id": "fixture-key-id",
		"private_key":    privateKeyPEM,
		"client_email":   "bot@fixture-gcp-project.iam.gserviceaccount.com",
		"token_uri":      "https://oauth2.googleapis.com/token",
	})
	if err != nil {
		t.Fatal(err)
	}
	computer := &preflightComputer{}
	session := engine.Session{WorkspaceID: ws, BotID: bot, ConversationID: uuid.New(), Bot: config, Messages: []db.Message{{Content: "hi"}}}
	run := func(want string) {
		t.Helper()
		err := runCLITurn(ctx, pool, q, ring, computer, session, func(engine.Event) error { return nil })
		if engine.TurnFailureCode(err) != want && (want != "" || err != nil) {
			t.Fatalf("failure=%v want=%q", err, want)
		}
		if err != nil && strings.Contains(err.Error(), "BEGIN PRIVATE KEY") {
			t.Fatal("private key material exposed")
		}
	}
	workspaceSecret := func(workspace uuid.UUID, domain, authKind string, matchSubdomains bool, aad []byte) {
		t.Helper()
		id := uuid.New()
		if aad == nil {
			aad = secrets.SecretAAD(workspace, "workspace", id)
		}
		cipher, err := ring.Encrypt(saJSON, aad)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = q.CreateWorkspaceSecret(ctx, db.CreateWorkspaceSecretParams{
			ID: pg(id), WorkspaceID: pg(workspace), Name: "llm-google-cloud",
			DomainMatch: domain, MatchSubdomains: matchSubdomains, AuthScheme: "bearer", HeaderName: "authorization",
			KekID: cipher.KeyID, WrappedDek: cipher.WrappedDEK, EncryptedValue: cipher.Ciphertext, MaskedPreview: "masked",
		}); err != nil {
			t.Fatal(err)
		}
		if err = q.SetWorkspaceSecretAuthKind(ctx, db.SetWorkspaceSecretAuthKindParams{ID: pg(id), WorkspaceID: pg(workspace), AuthKind: authKind}); err != nil {
			t.Fatal(err)
		}
	}

	run(engine.FailureCredentialsMissing)
	workspaceSecret(other, "aiplatform.googleapis.com", "google_cloud_sa", false, nil)
	run(engine.FailureCredentialsMissing)
	if computer.calls != 0 {
		t.Fatal("agy google-cloud started without workspace credential")
	}

	workspaceSecret(ws, "aiplatform.googleapis.com", "google_cloud_sa", false, secrets.SecretAAD(other, "workspace", uuid.New()))
	run(engine.FailureCredentialsUnavailable)
	if computer.calls != 0 {
		t.Fatal("agy google-cloud started with unreadable credential")
	}
	if _, err = pool.Exec(ctx, "DELETE FROM workspace_secrets WHERE workspace_id=$1", ws); err != nil {
		t.Fatal(err)
	}

	// Wrong domain, wildcard subdomains, or wrong auth_kind must be rejected.
	for _, bad := range []struct {
		domain string
		sub    bool
		kind   string
	}{
		{"api.openai.com", false, "google_cloud_sa"},
		{"aiplatform.googleapis.com", true, "google_cloud_sa"},
		{"aiplatform.googleapis.com", false, ""},
		{"aiplatform.googleapis.com", false, "openai_plan"},
	} {
		workspaceSecret(ws, bad.domain, bad.kind, bad.sub, nil)
		run(engine.FailureCredentialsMissing)
		if _, err = pool.Exec(ctx, "DELETE FROM workspace_secrets WHERE workspace_id=$1", ws); err != nil {
			t.Fatal(err)
		}
	}

	workspaceSecret(ws, "aiplatform.googleapis.com", "google_cloud_sa", false, nil)
	run("")
	if computer.calls != 1 || computer.subscription || computer.googleCloudProject != "fixture-gcp-project" {
		t.Fatalf("calls=%d subscription=%v project=%q", computer.calls, computer.subscription, computer.googleCloudProject)
	}
}

// A settled budgeted request without a cost does not block other turns or the
// bot itself; monetary budget limits still apply normally.
func TestCLITurnRunsWithUnresolvedUsage(t *testing.T) {
	pool := pgtest.Open(t)
	q := db.New(pool)
	ctx := context.Background()
	ws, bot, other := uuid.New(), uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO workspaces(id,name,slug) VALUES($1,'UsageWS','usage-ws')", ws); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{bot, other} {
		if _, err := pool.Exec(ctx, "INSERT INTO bots(id,workspace_id,name,avatar_seed,llm_mode,llm_provider,llm_model) VALUES($1,$2,'Codex','codex','cli','openai','gpt-5')", id, ws); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO environments(bot_id,driver,env_id,status) VALUES($1,'docker','usage-id','running')", bot); err != nil {
		t.Fatal(err)
	}
	// A workspace-wide budget remains active, while unresolved usage does not block runs.
	if _, err := pool.Exec(ctx, "INSERT INTO budgets(workspace_id,period,limit_micros) VALUES($1,'month',1000000)", ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO usage_records
		(workspace_id, bot_id, request_id, source, provider, model, billing_kind, usage_known, input_tokens, output_tokens, cache_tokens, created_at)
		VALUES ($1, $2, $3, 'proxy_meter', 'openai-compatible', 'local-model', 'metered', false, 0, 0, 0, now())`, ws, other, uuid.New()); err != nil {
		t.Fatal(err)
	}
	pg := func(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
	config, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pg(ws), ID: pg(bot)})
	if err != nil {
		t.Fatal(err)
	}
	computer := &preflightComputer{}
	session := engine.Session{WorkspaceID: ws, BotID: bot, ConversationID: uuid.New(), Bot: config, Messages: []db.Message{{Content: "hi"}}}
	err = runCLITurn(ctx, pool, q, nil, computer, session, func(engine.Event) error { return nil })
	if !errors.Is(err, llmproxy.ErrSecretNotFound) && engine.TurnFailureCode(err) != engine.FailureCredentialsMissing {
		t.Fatalf("unexpected unresolved usage failure=%v code=%s", err, engine.TurnFailureCode(err))
	}
	// Adding an actual exhausted spend still blocks via budget check.
	if _, err := pool.Exec(ctx, `INSERT INTO usage_records
		(workspace_id, bot_id, request_id, source, provider, model, billing_kind, usage_known, cost_micros, input_tokens, output_tokens, cache_tokens, created_at)
		VALUES ($1, $2, $3, 'proxy_meter', 'openai', 'gpt-5', 'metered', true, 1000000, 10, 10, 0, now())`, ws, bot, uuid.New()); err != nil {
		t.Fatal(err)
	}
	err = runCLITurn(ctx, pool, q, nil, computer, session, func(engine.Event) error { return nil })
	if !errors.Is(err, llmproxy.ErrBudgetExceeded) {
		t.Fatalf("exhausted budget err=%v want ErrBudgetExceeded", err)
	}
	if computer.calls != 0 {
		t.Fatal("CLI ran while budget was exhausted")
	}
}
