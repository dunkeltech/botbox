<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# Runtime and integrations

See the [README](../../README.md) to start bot.Box with Docker Compose or devenv.

## Bot runtime

Set `NATS_URL` to enable durable DM scheduling. The executable and devenv use
Docker by default. `BOTBOX_COMPUTE_DRIVER=memory` explicitly selects the development
simulator, which cannot run CLI bots and is never exposed to model tools. Unknown
driver names fail startup. Build the images with
`make sandbox-image proxy-image auth-broker-image`.

The Docker engine must support isolated bridge gateway mode. When upgrading
from the legacy egress proxy, build all three images before restarting the API.
Startup removes legacy proxies and stops affected computers. Start each computer
to provision its relay and trusted worker. The home volume is reused. The old
container is retained stopped under a `botbox-retired-` name for recovering
files outside the home volume. See [ADR-0038](../adr/0038-split-egress-and-chromium-isolation.md).

Every bot computer uses its own internal Docker network, and native ACP bots use
a second one. Each takes a /24 from the Docker address pools: OrbStack has 30,
shared with every other project on the host. Deleting a computer removes its
networks. When the pool is full, starting a computer first removes bot networks
that no container uses. If that frees nothing, the start fails with
`environment.network_capacity`. Then remove unused networks of other projects
(`docker network ls`, `docker network rm <name>`) or widen the pools with
`default-address-pools` in the Docker daemon configuration. See
[ADR-0042](../adr/0042-bot-network-lifecycle.md).

Configure provider credentials through the write-only Secrets form. The secret's
domain must match the provider host, and any path restriction still applies.
Add the exact configured model under **Workspace settings → Budgets & model prices**.
The bot editor offers the workspace's priced models for the selected provider.
The bot computer requires a matching provider and model price to start or
restart. Saving an unpriced model stops a running computer and releases desktop
control. The API startup check also stops existing computers with unpriced
models. After adding the price, start the computer again. Owners and admins can
edit budgets in the fleet or bot settings. Private DMs are available in the bot
workspace and under `/team`.

The proxy database URL defaults to `DATABASE_URL`, with loopback hosts translated
to `host.docker.internal` for Docker Desktop. The devenv configuration sets this
explicitly. Override `BOTBOX_EGRESS_DATABASE_URL` when the proxy needs a different
Postgres endpoint, especially on remote Docker deployments.

On Linux, `host.docker.internal` resolves to the default bridge gateway, not to the
host loopback. The devenv setup therefore also binds Postgres and the auth broker to
`172.17.0.1`. Containers on the default bridge can log in only as the `botbox` role,
with its password. If your Docker daemon uses a custom `bip`, change
`dockerBridgeGateway` and `dockerBridgeSubnet` in `devenv.nix`. NATS and the sandbox
relay stay on loopback, so on Linux with devenv the egress workers poll for policy
changes instead of receiving events, and bot-to-bot sandbox access is unavailable.
Use Docker Compose to test these.

`BOTBOX_EGRESS_IMAGE` defaults to `botbox/egress-proxy:dev`. The API provisions the
per-bot proxy with its encryption key configuration; do not put database or
provider credentials in the sandbox environment. Existing unproxied sandboxes
must be recreated, retaining their named home volume.

Each CLI request is metered before the next one is admitted. Missing usage blocks
applicable monetary budgets until reconciled. Turns blocked this way fail with
`engine.usage_reconciliation_required`. Under **Workspace settings → Budgets &
model prices → Unresolved usage**, owners and admins see both subscription
requests and metered requests that settled without a cost. They can record the
input, output, and cached-input tokens from a provider report or identify the
adjustment as an operator estimate. bot.Box applies the matching workspace rate
and audits the adjustment. CLI aggregates do not double charge
proxy-metered requests. See ADR-0008, ADR-0009, and ADR-0039.

After building both images, run the optional real-Docker check with
`cd backend && BOTBOX_DOCKER_SMOKE=1 go test -race ./internal/compute/docker -run TestProxyRealDockerIsolation -count=1`.
It starts an isolated test database and per-bot containers, validates public CA
startup and authenticated agent recovery, and verifies that native LLM tunnels
are blocked. It never calls a real LLM. This local check uses Docker Desktop's
`host.docker.internal` to reach the temporary database.

### Recovering a failed CLI chat

If a previously created computer has driver `fake`, use **Restart** in its bot
workspace to provision a real computer. Existing messages are kept and failed
turns are not replayed automatically. Configure the provider credential on the
bot's **Secrets** page or at workspace scope: Claude uses `llm-anthropic` restricted
to `api.anthropic.com`; Codex uses `llm-openai` restricted to `api.openai.com`.
Enter the secret value only in the write-only Secrets form. A host-side CLI login
is not automatically shared with a sandbox. Model aliases such as `sonnet` are
passed to the CLI unchanged.

New failures distinguish computer startup/recreation, proxy readiness, missing
credentials and provider failures. Chat links to the relevant controls; no raw
provider error or credential is included. See ADR-0010.

### Claude Pro / Max login

For a Claude CLI bot, open its **Secrets & network** page and choose **Configure
Claude Pro / Max**. Run `claude setup-token` in your own terminal and complete the
Claude login. If no local Claude CLI is installed, run `make claude-login` from a
devenv terminal instead. This uses a temporary trusted helper, outside the bot,
and prints a manual browser link. Paste any returned authorization code into that
terminal, then put the generated token into **Secret value** in the prepared form.
Never send the token through chat.

The prepared secret is `llm-anthropic-oauth`, restricted to `api.anthropic.com`.
The real token stays encrypted in bot.Box and is injected only by the external
proxy. The official CLI receives a placeholder, with no API-key fallback.
`claude` typed in the bot computer uses the same route. Rebuild the sandbox and
proxy images, then restart the computer, after changing that launcher.
Subscription requests record tokens. Enable **Count subscription usage toward
budgets** in workspace settings to apply configured model prices as internal
charges. Provider plan limits remain in effect.
Rotate the connection by running setup again and replacing the token in Secrets.
See ADR-0011.

Build the updated images with `make sandbox-image proxy-image`, then start the
bot computer. `make test-sandbox-cli` verifies the actual pinned CLI and Sonnet
alias against a local fake provider with networking disabled.

### ChatGPT plan for Codex

Follow the [Codex desktop setup guide](codex-desktop-setup.md) to
connect your ChatGPT plan, store the synchronized `llm-openai` OAuth secret at
bot or workspace scope, run Codex in chat or the bot computer terminal, and
review its token usage. Both chat turns (`codex exec`) and interactive desktop
sessions route through `/llm/openai/v1` with subscription metering.
[ADR-0030](../adr/0030-codex-desktop-chatgpt-plan.md)
describes the metered route and the subscription budget policy.

The proxy can recognize a successful ChatGPT plan event stream when the
upstream response omits its content type. Usage still requires the provider's
token report. A complete report in the terminal event remains valid if the
connection closes before EOF. Proxy logs include the upstream status and response format
category for failures. Those logs exclude response bodies and credentials.

The [sandbox Dockerfile](../../images/sandbox/Dockerfile) pins the Codex CLI
version. Rebuild the image with `make sandbox-image` and verify the CLI with
`make test-sandbox-codex`. An existing computer keeps its original image until
it is recreated. Its named home volume can be reused.

### Google Gemini with agy

Choose **agy · Google Antigravity** for the pinned CLI with a Gemini API
key (ADR-0040). To set one up:

1. Create a Gemini API key on a Google Cloud project with billing enabled.
   Unpaid keys let Google use prompts to improve its products, and users in
   the EEA, Switzerland and the UK may only use paid keys.
   - **Google AI Pro or Ultra.** These plans include monthly API credits:
     10, 40 or 100 USD. Set up prepaid billing in AI Studio with at least
     5 USD, then apply the credits on the Google Developer Program benefits
     page. Keys of that billing account use the credits first.
   - **Who may use the key.** Only the subscriber may use these credits, so
     store such a key at bot scope on that person's own bot.
   - **Sign-in quota.** This route uses Gemini API billing. See the ACP
     setup below for an account that permits native Antigravity use.
2. Store it in **Secrets & network** as `llm-google`, at bot or workspace
   scope, with the domain `generativelanguage.googleapis.com`.
3. Set the bot model to a Gemini API ID such as `gemini-3.8-flash`, not a
   display name.
4. Under **Workspace settings → Budgets & model prices**, price that model
   and every other Gemini model agy may call. agy's subagents can use other
   models than the bot model, and a budgeted request for an unpriced model is
   refused.

The agent gives `agy` only the placeholder `GEMINI_API_KEY=botbox-placeholder`
and points `GOOGLE_GEMINI_BASE_URL` at the metered `/llm/google` route. The
proxy sets the real key and meters each request from its `usageMetadata`.
After a guardrail blocks a Gemini response, the proxy refuses agy's automatic
retry, so the turn ends after one upstream call. `make test-sandbox-agy` runs
the pinned binary against a local Gemini fixture with networking disabled.

### Antigravity ACP with Google sign-in

Choose **agy · ACP with Google sign-in** and enter a model ID available to
the account. Add a workspace model price under the **Google** provider
for the exact ID before starting the computer. Check the terms of the
account's subscription or license
before granting other workspace members or automated tasks access to it.
The official ACP client contract covers native sign-in. Deployment terms
depend on the account and how its session is used.

1. Build and deploy the updated API, egress proxy, and sandbox images.
   The development image targets are `make proxy-image sandbox-image`.
   Recreate existing bot computers with the updated sandbox image and
   retain their named home volumes so they gain the streaming terminal RPC.
2. Start the bot computer and send a chat message. This creates the
   separate ACP runtime. Its first turn reports that sign-in is required.
3. On the Docker host, run `docker exec -it botbox-agy-acp-<bot-id> agy acp --login`.
   Open the displayed URL in your browser and enter the resulting code in
   that terminal. Bot settings show the command with the bot's ID.
4. Retry the chat message. The CLI retains its own session in its private
   Docker volume. Use the same sign-in command to reconnect after expiry.

The bot can edit files, run commands, and control its desktop and browser
through the `botbox-computer` MCP server. Commands, their input, and their
output stay scoped to the requesting turn and its bot computer. A human
takeover cancels in-flight terminal commands and desktop actions.
Model replies reach the authenticated runtime after the proxy validates
the complete bounded response. The proxy records usage under the Google
provider with subscription accounting. Explicit host blocks in
**Secrets & network** also apply to this runtime.

See [ADR-0041](../adr/0041-native-antigravity-acp.md) and the
[Antigravity ACP guide](https://antigravity.google/docs/ide/extensions/acp/).

### Google Cloud (Pay-per-use) with agy

Choose **agy · Google Cloud (Pay-per-use)** (`google-cloud`) to run `agy` against
a specific Google Cloud project with Vertex AI pay-per-use billing and
zero-secret sandbox isolation ([ADR-0057](../adr/0057-agy-google-cloud-pay-per-use.md)).

1. In your Google Cloud project (with an active billing account), enable the
   Vertex AI API (`aiplatform.googleapis.com`) and create a Service Account with
   the minimal required role (for example `roles/aiplatform.user`). Download its
   JSON key.
2. Under **Bot settings → General**, select **agy · Google Cloud (Pay-per-use)**,
   enter the exact **Google Cloud project ID** (6–30 lowercase letters, digits,
   or hyphens), and select a priced model.
3. Under **Workspace settings → Budgets & model prices**, add prices under the
   **Google** provider for the configured model and any models `agy` subagents
   may call.
4. Under **Bot settings → Secrets & network** (or workspace secrets), click
   **Configure Google Cloud Service Account** (under **CLI tools → Google Cloud
   (Pay-per-use)**) to prefill `llm-google-cloud` targeting
   `aiplatform.googleapis.com` without subdomains, then paste the Service
   Account JSON key. The key is stored encrypted and write-only outside the
   sandbox.

Inside the sandbox, `agy` starts with `AGY_ADC_AUTH=true`,
`GOOGLE_CLOUD_PROJECT=<project-id>`, and `GCE_METADATA_HOST` pointing at the
bot's egress proxy, receiving only the synthetic placeholder
`botbox-placeholder-adc`. The egress proxy exchanges the Service Account JSON
for short-lived OAuth2 tokens at `https://oauth2.googleapis.com/token`, inspects
`aiplatform.googleapis.com:443` traffic, enforces the bot's configured project
ID on both the URL path and `X-Goog-User-Project`, runs workspace guardrails,
and settles `usageMetadata` as metered pay-per-use usage against workspace,
bot, and group budgets. Rebuild `make sandbox-image proxy-image` after updating.

### Local and self-hosted models with Pi

Choose **Pi · OpenAI-compatible endpoint** (`openai-compatible`) to run a bot on
a model server that speaks the OpenAI Chat Completions API. Examples are LM
Studio, Ollama, llama.cpp, vLLM, or a hosted gateway. See
[ADR-0059](../adr/0059-openai-compatible-llm-endpoints.md).

1. **Start the server.**
   - LM Studio: start the local server. It shows a base URL such as
     `http://localhost:1234/v1`.
   - Ollama: serve on `http://localhost:11434/v1`.
   - Load the model with a context length that fits the bot's work, for
     example 32k tokens or more. Tool definitions and desktop screenshots fill
     small windows quickly.
2. **Register the endpoint.** Under **Workspace settings → Integrations → LLM
   endpoints**, an owner or admin adds it with that base URL.
   - Add an API key only if the server needs one. The key is write-only and
     sent as a bearer token.
   - **Test connection** lists the models the server offers.
3. **Price the model.** Under **Workspace settings → Budgets & model prices**,
   add the exact model ID under the provider `openai-compatible`. Local models
   can use zero rates. Bot computers need a price before they start.
4. **Configure the bot.** Under **Bot settings → General**, select **Pi ·
   OpenAI-compatible endpoint**, the endpoint, and a priced model.
   - Set **Context window** to the length the server loads the model with.
     Empty means 32768.
   - Turn on **Model accepts images** for vision models, so the bot can read
     desktop screenshots.

**Network.** `localhost` and `127.0.0.1` in an endpoint URL mean the machine
that runs Docker.

- The bot's egress worker reaches that machine through `host.docker.internal`.
- Docker Desktop and OrbStack forward this name to services on the host's
  loopback.
- On Linux, the worker uses `host-gateway`. The server must then listen on an
  address the Docker bridge can reach, for example `0.0.0.0`. In LM Studio,
  enable **Serve on Local Network**.
- When the API runs in a container, set `BOTBOX_LLM_ENDPOINT_HOST_ALIAS` so
  that **Test connection** and the bot editor can list models. `compose.yaml`
  sets it to `host.docker.internal`.
- Endpoints on the LAN or a VPN (for example Tailscale) work with their
  address or name.

**What the bot can reach.**

- The sandbox never receives the endpoint address or key. Pi talks to
  `http://egress:8081/llm/openai-compatible` with a placeholder key.
- The worker forwards only `POST /chat/completions`, and only for the bot's
  saved model.
- Link-local and cloud metadata addresses, multicast, and the control-plane
  services the worker uses (Postgres, NATS, auth broker, sandbox relay) are
  refused, even when an endpoint URL points at them.
- URL and key changes apply to the next model request. An endpoint that bots
  still use cannot be removed.

The server must report token usage in streams (`stream_options.include_usage`)
and end them with `[DONE]`. Without usage, token counts are unknown. With zero
rates such a request costs 0 and does not block budgets. With non-zero rates
it blocks monetary budgets until an owner or admin reconciles it under
**Unresolved usage**.

Each MCP server assigned to the bot adds its tool definitions to every request.
The **Context window** setting does not cover them. A GitLab MCP server alone
can add more than 30k tokens. Load the model with enough context for the
conversation plus these tools, or assign fewer MCP servers. A server that runs
out of memory ends the turn with a provider error. Rebuild
`make sandbox-image proxy-image` after updating. Existing egress workers are
replaced when their bot computer starts.

### Company AI gateways

Many companies offer one AI gateway for all models, authenticated with a token
that their own tool hands out. Register the gateway once and route Claude
Code, Codex, Pi, and agy (Gemini API key) bots through it. The CLIs keep
talking to the bot's egress proxy; the proxy sends their requests to the
gateway and adds the token. See
[ADR-0064](../adr/0064-ai-gateways-with-token-authentication.md).

1. **Get a token** with your company's tool. Note when it expires.
2. **Register the gateway.** Under **Workspace settings → Integrations → LLM
   endpoints and AI gateways**, an owner or admin adds:
   - **Base URL**: the OpenAI-compatible base, for example
     `https://gateway.example.com/v1`. Pi uses it for Chat Completions.
   - **API key or gateway token**: the token. It is write-only.
   - **Token header**: empty for `Authorization: Bearer <token>`, or the
     header your gateway expects, for example `x-gateway-key`.
   - **Token expires at**: optional. Bots stop sending requests at this time
     and show that the token must be replaced.
   - **Anthropic base URL**: the value you would set as `ANTHROPIC_BASE_URL`
     for Claude Code. Often the same as the base URL.
   - **Gemini base URL**: the value you would set as `GOOGLE_GEMINI_BASE_URL`
     for agy, if the gateway serves the Gemini API.
   - **The base URL also serves the OpenAI Responses API**: turn it on if
     Codex works against the gateway.
   - **Test connection** lists the gateway's models with the token.
3. **Price the models.** Under **Workspace settings → Budgets & model
   prices**, add the gateway's model IDs under the provider of the bot's
   agent: `anthropic` for Claude Code, `openai` for Codex, `google` for agy,
   `openai-compatible` for Pi. Bot computers need a price before they start,
   and a monetary budget needs a price for every requested model.
4. **Configure the bot.** Under **Bot settings → General**, pick the agent,
   then the gateway under **AI gateway**, then a priced model from the
   gateway's list. Choose **Direct to the provider** to remove the gateway.
5. **Replace the token** when it expires: **Edit** the gateway, paste the new
   token under **New API key or gateway token**, and set the new expiry. A new
   token without an expiry forgets the old one.

**Claude subscriptions through the gateway.** Some gateways accept Claude Code
with a Pro/Max login when the gateway token travels in its own header. Fill in
the **Anthropic base URL** and enter that header, for example `x-gateway-key`,
under **Token header for Claude subscriptions**. The normal **Token header**
can stay empty for bearer API traffic. Bots with a Claude subscription secret
(`llm-anthropic-oauth`) then send the login in `Authorization` and the gateway
token in the subscription header. The gateway
operator receives the subscription token, so only allow this for gateways you
trust. Subscription usage keeps Claude's own model IDs and needs no price
unless you count subscription usage toward budgets.

**What changes for a bot.**

- A bot bound to a gateway never uses the workspace's or its own vendor keys.
  A request on a protocol the gateway does not serve fails instead of going
  to the vendor.
- The worker forwards only model requests. Model listing and admin APIs of
  the gateway stay closed to the bot.
- Claude Code in API key mode uses the bot's model for its background and
  subagent requests too, so it does not call unpriced helper models.
- A rejected token shows as `llm_endpoint.token_rejected` in the CLI output; an
  expired token ends the turn with a hint to replace it.

Rebuild `make sandbox-image proxy-image` after updating and restart bot
computers.

### Workspace knowledge

All bots of a workspace share the entries under **Knowledge**
([ADR-0068](../adr/0068-workspace-knowledge-base.md)). For usage, review
policies, and private bot memory, see the
[knowledge base guide](knowledge-base.md). Bots reach shared entries through the
tools `knowledge_search`, `knowledge_read` and `knowledge_suggest` on the
`/memory-mcp` endpoint of their egress worker.

Rebuild `make proxy-image` after updating. Existing egress workers are replaced
when their bot computer or the API starts. Until then, bots do not have the new
tools. The sandbox image does not change.

Bots that use agy with Google sign-in get the same tools from the
`botbox-computer` MCP server. They need the API and the proxy image from the same
release: with an older proxy image, their turns end with an error until you
rebuild it.

To check the setup, ask a bot in a group chat to remember something for everyone.
A card with the suggestion appears below its reply. Approve it, then ask another
bot about it.

### Deterministic engine doubles

`backend/internal/engine/enginetest` provides a scripted HTTP provider and a fake
CLI turn executor. Provider responses contain ordered chunks with optional channel
gates, request validation and dependency status codes. Use `httptest.NewServer`
and assert `Remaining()` and `Errors()` after the test. CLI doubles replay the
recorded streams through the production live parsers and support gates, stderr
output, soft denials and nonzero exits. Gates synchronize streaming/cancellation tests
without sleeps; neither double calls an LLM or launches an agent process.

## Self-hosted GitLab access

Public GitLab installations are configured through the UI. No per-domain
environment variable, IP address entry or broker restart is needed.

1. As a workspace owner or admin, open Workspace settings and register the
   instance under **Self-hosted GitLab**, using its exact HTTPS origin, such as
   `https://gitlab.example.org`. Register only installations trusted to receive
   credentials.
2. Open each bot's settings, select its allowed instances under **GitLab access**,
   and save. Different bots can use different instances; multiple selections are
   supported. No selection means no self-hosted GitLab access.
3. Allow the domain in that bot's egress settings. Explicit network blocks still
   take precedence, and assigning an instance does not expand network permission.
4. For browser access, the bot calls `request_secret` with `kind="browser_login"`,
   `adapter_id="gitlab_web"` and `target_origin="https://gitlab.example.org"`.
   Enter credentials only in the write-only secret dialog. The bot continues with
   `broker_open`, `broker_read`, `broker_click` and `broker_screenshot`.

The auth broker needs the same `DATABASE_URL` as the API and broker-managed
Chromium (`AUTH_BROKER_CDP_URL` unset). These are service settings, configured once;
individual GitLab domains are read live from the database. The previous
`AUTH_BROKER_GITLAB_TARGETS` setting is no longer used. Keep the broker database and
control plane isolated from bot sandboxes.

The development broker runs in Docker with the Chromium Seccomp profile.
It publishes the HTTP API on host loopback and keeps DevTools private inside
the container. `devenv` generates a per-project broker token under `DEVENV_STATE`.
If the Docker engine cannot reach host loopback, configure a private broker
interface reachable by the API and the trusted egress workers. Run
`make test-auth-broker-sandbox` to verify the Chromium sandbox on this engine.

For every new connection, a broker-local proxy checks the domain's DNS answers and
dials only a validated public IP, while Chromium verifies the HTTPS certificate.
A public IP change needs no configuration update. Private/mixed DNS answers,
internal infrastructure addresses, other origins and non-443 ports are blocked.

Removing bot access revokes its browser sessions, API/Git leases and saved bot
credentials, cancels pending requests, and excludes its use of existing inherited
workspace credentials. Other bots retain their grants. Removing a workspace
instance revokes access and removes its saved credentials for all assigned bots.
Re-adding access requires a fresh login or explicit credential fulfillment. After upgrading from IP pins, assign instances to bots and sign in
again; previous custom sessions are revoked by migration.

Same-origin MFA uses human takeover. Cross-domain SSO, third-party asset domains,
private target IPs, custom CA setup, alternate ports, subpath installations and
GraphQL and SSH remain unsupported. See
[ADR-0019](../adr/0019-live-public-gitlab-and-bot-assignment.md) and
[ADR-0020](../adr/0020-self-hosted-gitlab-cli-grants.md).

### glab and Git HTTPS credentials

For CLI access, use the same workspace registration, bot assignment and egress
permission as for browser login. The browser broker is not required for CLI access.
The bot requests the reviewed adapter with an explicit origin:

```json
{
  "kind": "cli_egress",
  "adapter_id": "gitlab_api",
  "target_origin": "https://gitlab.example.org",
  "env_placeholder_name": "GITLAB_TOKEN",
  "reason": "Read GitLab projects with glab"
}
```

Submit the real token only through the write-only secret modal. The bot receives
a generated `botbox-placeholder-...` value, which it can use with `GITLAB_HOST`,
`GITLAB_API_HOST` and HTTPS protocols to run `glab api user`. The proxy removes the
placeholder header and injects the real token as PRIVATE-TOKEN only on approved
REST API requests. Do not run `glab auth login` with a real token, save one in a
file/keyring, or put one in the sandbox environment or command arguments.

For Git HTTPS, request `gitlab_git`; the proxy injects Basic authentication only
on smart-HTTP Git endpoints. API and Git grants are separate and can coexist for
the same instance. Existing response mediation and limits remain in force.

Temporary grants end on turn completion/cancellation, revocation or expiry. Saved
bot/workspace grants remain outside the sandbox. A workspace token is inherited
only while the bot has instance and network permission, and has not had that
credential revoked for it. Re-adding an assignment does not restore old grants;
provide credentials again through a new secret request. Legacy generic or parent-
domain secrets cannot bypass these checks. Previously registered domains retain
an internal credential boundary after removal; they must be registered, assigned
and explicitly granted reviewed GitLab credentials before authenticated use.

The chat now distinguishes missing registration, missing bot assignment, network
blocks, invalid requests, limits and unavailable policy services. Fix the indicated
setting and retry. Upstream token rejection is returned as an HTTP authentication
failure; no token values are included in diagnostics.

After updating this feature, rebuild with `make sandbox-image proxy-image` and
restart the bot computer so both its agent and egress proxy use the new code.
Restarting the API applies the database migration. The existing glab installation
in the bot's persistent home can be reused. Host integration tests use the glab
package declared in `devenv.nix`; run `devenv shell -- make lint test`.

## Self-hosted Gitea access

Self-hosted Gitea installations use the same workspace registration, explicit bot
assignment, isolated browser login, and proxy-mediated credential flows as
self-hosted GitLab ([ADR-0046](../adr/0046-self-hosted-gitea-access.md)). No
per-domain environment variable, IP address entry, or broker restart is needed.

1. As a workspace owner or admin, open **Workspace settings → Integrations** and
   register the instance under **Self-hosted Gitea** using its exact HTTPS origin
   on port 443 (for example, `https://gitea.example.org`). Up to 20 origins may be
   registered per workspace. Unlike GitLab, Gitea has no implicit SaaS default;
   `https://gitea.com` can be registered explicitly if needed.
2. Open each bot's **Integrations** settings, select its allowed Gitea instances
   under **Gitea access**, and save. Assigning an instance does not expand the
   bot's egress allowlist or override explicit blocks.
3. Allow the Gitea hostname in that bot's **Secrets & network** egress policy.
4. For browser access to private repositories, the bot calls `request_secret`
   with `kind="browser_login"`, `adapter_id="gitea_web"`, and
   `target_origin="https://gitea.example.org"`. The broker binds Chromium to
   `/user/login` via a per-context public-DNS proxy (`<-loopback>`), supports
   same-origin 2FA/WebAuthn takeover (`/user/two_factor`, `/user/webauthn`),
   and exposes `broker_open`, `broker_read`, `broker_click`, and
   `broker_screenshot`. If the site takes too long to respond after submission,
   the broker closes the failed session and the bot can request a fresh sign-in.

### gt, REST API, and Git HTTPS credentials

API and Git HTTPS grants are requested and stored separately even on the same
Gitea host:

```json
{
  "kind": "cli_egress",
  "adapter_id": "gitea_api",
  "target_origin": "https://gitea.example.org",
  "env_placeholder_name": "GITEA_TOKEN",
  "reason": "Read Gitea issues and pull requests"
}
```

- **`gitea_api`:** Defaults to `GITEA_TOKEN`. The egress proxy strips the
  placeholder and injects `Authorization: token <secret>` only on `/api/v1/`
  REST routes. Bots can use `gt` (`GITEA_CLI_HOST=https://gitea.example.org`
  and `GITEA_TOKEN=botbox-placeholder-...`, e.g. `gt api user`) or `curl`
  against `/api/v1/`. Never run `gt auth login` with a real token or store
  tokens in files or command arguments.
- **`gitea_git`:** Defaults to `GITEA_TOKEN` and injects `Authorization: Basic`
  only on root-level smart-HTTP Git routes (`GET /<owner>/<repo>.git/info/refs`
  and `POST /<owner>/<repo>.git/git-upload-pack` or `git-receive-pack`) with
  the 64 MiB response limit. If a username is
  entered in the approval dialog, the proxy sends `<username>:<token>`; if left
  blank, it sends `<token>:x-oauth-basic`.

Both storage scopes bind the credential to the requesting bot. Owners and admins
can choose workspace storage to manage that bot's credential in workspace
settings. Workspace-stored credentials created before bot binding require fresh
approval.

Removing a bot assignment revokes its `gitea_web` sessions and active leases,
cancels pending requests, and deletes its saved credentials in both scopes.
Removing a workspace instance applies the same revocation to every assigned bot.
`gitea_known_origins` prevents legacy wildcard secrets from restoring access
after removal. Re-adding access requires fresh approval.

Private target IPs, custom CA roots, non-443 ports, subpath installations,
cross-origin SSO, and SSH remain unsupported. Rebuild `make sandbox-image proxy-image`
after updating the pinned `gt` binary or proxy rules; host integration tests use
the `gt` package declared in `devenv.nix`.

## Inter-sandbox HTTP access

Each bot computer stays on its own isolated internal Docker bridge ([ADR-0045](../adr/0045-inter-sandbox-http-grants.md)).
To let Bot A reach an HTTP preview or local API running inside Bot B's computer:

1. **Bind on loopback inside Bot B's sandbox** (never publish host ports or join shared bridges):
   ```bash
   python3 -m http.server 8080 --bind 127.0.0.1
   ```
2. **Grant explicit one-way HTTP access:**
   - Either open **Workspace settings → Sandbox access** as an `Owner` or `Admin`, select `Source = Bot A`, `Destination = Bot B`, and `Destination port = 8080`, and click **Create grant**.
   - Or ask Bot A in a DM or group chat to request access. Bot A can use `list_sandbox_destination_bots` to find the destination's workspace-scoped ID, then call `request_sandbox_http_access` with that ID. Click **Allow HTTP access** on the inline approval card as a workspace owner or admin.
3. **Call the generated internal URL from Bot A's sandbox** through the configured `HTTP_PROXY` (used automatically by `curl` and the sandbox browser):
   ```bash
   curl -i http://<bot-b-id>.sandbox.botbox.internal:8080/health
   ```

The grant takes effect immediately without restarting either sandbox and survives sandbox restarts. Platform infrastructure ports (`5900`, `6080`, `9090`, `9091`, `9222`) are blocked, no platform credentials are injected on internal routes, and revoking a grant terminates active connections immediately.

A bot can create up to three new approval cards per turn. If the same route already has a pending card in that conversation, the bot reuses it.

The relay presents a loopback `Host` to the destination server, so a Vite preview can use its default allowed hosts. The original internal authority is available in `X-Forwarded-Host`. Requests over 32 MiB receive `413 Payload Too Large`. If all 16 HTTP relay slots in the destination sandbox are in use, new requests receive `429 Too Many Requests`.

In Docker Compose (`compose.yaml`), the API binds the internal relay to `0.0.0.0:8086` (`BOTBOX_SANDBOX_RELAY_ADDR`) and points egress workers at `http://api:8086` (`BOTBOX_SANDBOX_RELAY_PROXY_URL`) over the private `control` network without publishing port `8086` on the host.
