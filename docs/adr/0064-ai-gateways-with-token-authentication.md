<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0064. Route bot CLIs through company AI gateways with token authentication

- **Date:** 2026-12-11
- **Status:** Accepted

## Context

Many companies give their staff a single AI gateway instead of direct
provider accounts. One host serves many models. The gateway attributes usage to
a person or project and enforces company policy. Typical properties:

- An OpenAI-compatible base URL with `GET /models` and Chat Completions.
- The same host serves the Anthropic Messages API, so Claude Code works with
  `ANTHROPIC_BASE_URL` pointing at it. Some gateways also serve the OpenAI
  Responses API (Codex) or the Gemini API (agy).
- Authentication is a token, either as `Authorization: Bearer <token>` or in a
  gateway header such as `x-gateway-key`.
- Tokens often expire after a working day. People fetch them with a company
  tool and a browser sign-in.
- Claude Code with a Pro/Max subscription can also go through such a gateway:
  `Authorization` carries the subscription token and the gateway token
  travels in its own header. The gateway rejects subscription traffic without
  that header. The same gateway often takes API traffic with a bearer token,
  so one endpoint needs two token placements.

bot.Box already runs Pi against workspace OpenAI-compatible endpoints
([ADR-0059](0059-openai-compatible-llm-endpoints.md)). Claude Code, Codex and
agy still reach the vendor APIs directly. Companies want every bot to use the
gateway, without changing the CLIs and without breaking the
[security invariants](../../AGENTS.md#7-security-invariants-never-break-these):
no token in the sandbox, budgets and guardrails enforced in the proxy.

## Options Considered

### Option A — Configure each CLI in the sandbox for the gateway

- **Pros:** No proxy change.
- **Cons:** The token would enter the sandbox. Budgets, guardrails and
  metering would be bypassed. Rejected.

### Option B — A separate gateway registry next to LLM endpoints

- **Pros:** Clear separation of local model servers and gateways.
- **Cons:** Duplicates URL rules, the restricted dialer, token encryption,
  RBAC, model discovery and the UI. A gateway used by Pi would have to be
  registered twice.

### Option C — Extend LLM endpoints with gateway protocols and token options

- **Pros:** Reuses everything from ADR-0059. One registration serves Pi,
  Claude Code, Codex and agy. The CLIs keep their proxy routes and do not
  notice the gateway.
- **Cons:** An endpoint row carries more optional fields.

### Token lifecycle

Automatic renewal would need the company's sign-in flow (for example OAuth
with a registered redirect URI and refresh tokens) and its key service API.
Both differ between companies. A manually entered token works with every
gateway. bot.Box stores an optional expiry, so a turn fails early with a clear
reason instead of an upstream 401.

## Decision

Use **Option C** with manually entered tokens.

1. **Endpoint fields** (migration `00056_ai_gateways.sql`).
   - `anthropic_base_url`: the value one would set as `ANTHROPIC_BASE_URL`.
   - `gemini_base_url`: the value one would set as `GOOGLE_GEMINI_BASE_URL`.
   - `openai_responses`: `base_url` also serves the Responses API.
   - `auth_header`: `authorization` (bearer, default) or another header that
     carries the raw token. Framing, hop-by-hop, proxy, `sec-*` and provider
     protocol headers (`anthropic-*`, `openai-*`) are refused.
   - `token_expires_at`: optional. A new token without a new expiry clears it.
   - `anthropic_subscription_header`: when set, Claude subscriptions may go
     through this gateway and the gateway token travels in this header. It
     requires `anthropic_base_url` and must not be `authorization` (database
     check and API validation). It is separate from `auth_header`, because
     gateways often take bearer tokens for API traffic and a dedicated header
     for subscriptions.
   - All base URLs pass `llmendpoints.NormalizeBaseURL`. The token keeps the
     `llm_endpoint` envelope, so KEK rotation covers it.
2. **Bot binding.** `bots.llm_endpoint_id` may now also be set for Claude
   Code (`anthropic`), Codex (`openai`) and agy with a Gemini API key
   (`google`). Pi still requires it; `google-acp`, `google-cloud` and
   `openrouter` never have it. The API refuses an endpoint that does not
   serve the runner's protocol (`400 llm_endpoint.protocol_unsupported`) and
   an endpoint update that removes a protocol a bound bot needs
   (`409 llm_endpoint.in_use`). `clearLlmEndpoint` removes a gateway binding.
3. **Resolver** (`secrets.GatewayConfig`). For a bound bot every model route
   (`anthropic`, `openai`, `google`, `openai-compatible`) resolves to the
   endpoint. A protocol the endpoint does not serve is `ErrSecretNotFound`.
   Vendor credentials are never read for a bound bot, so company traffic
   cannot bypass the gateway. The egress worker checks the gateway before its
   ChatGPT plan and native Google resolvers. The ChatGPT plan route stays
   direct because it is a separately connected subscription.
4. **Proxy.**
   - Gateway configs use only `Options.EndpointClient` (restricted dialer, no
     redirects, no proxy settings). Plain HTTP and private addresses are
     allowed as in ADR-0059.
   - Only `POST` on model request paths is admitted: Messages and
     `count_tokens`, Chat Completions, Responses, and Gemini
     `generateContent`, `streamGenerateContent` and `countTokens`. Model
     listing and vendor admin APIs stay closed.
   - Path mapping follows the CLI conventions: Anthropic and Gemini paths are
     appended to their base URL. The OpenAI route drops its `/v1`, because a
     gateway base URL already ends where `OPENAI_BASE_URL` would.
   - All sandbox credential headers are stripped, then the token is set in
     `auth_header` (new `AuthKindGatewayToken`).
   - An expired token is refused before the upstream call
     (`401 llm_endpoint.token_expired`). A gateway 401 or 403 is replaced by
     `llm_endpoint.token_rejected`, because gateway errors may echo
     credentials.
5. **Claude subscription through a gateway.** If the endpoint has an
   `anthropic_subscription_header` and the bot or workspace has an
   `llm-anthropic-oauth` secret (bot scope first, as in
   [ADR-0011](0011-claude-subscription-outside-sandbox.md)), the resolver
   returns `AuthKindClaudeOAuth` with the gateway token as a second
   credential. The proxy sends `Authorization: Bearer <subscription>`, the
   OAuth beta header, and the gateway token in the subscription header.
   Without that header setting, without a gateway token, or on any other
   route, the subscription token is never sent to the gateway. The placeholder check from ADR-0011
   still prevents a running CLI from switching billing mode. Usage is
   recorded as `billing_kind = subscription`.
6. **Engine and agent.**
   - The turn preflight fails with `engine.gateway_token_expired` before the
     CLI starts when the stored expiry has passed.
   - Claude Code in API key mode sends background and subagent requests to
     its default helper models, which have other IDs behind a gateway and
     usually no price. `RunCLIRequest.pin_helper_models` makes the agent set
     `ANTHROPIC_DEFAULT_{OPUS,SONNET,HAIKU}_MODEL`,
     `ANTHROPIC_SMALL_FAST_MODEL` and `CLAUDE_CODE_SUBAGENT_MODEL` to the
     bot's model. Subscription mode keeps Claude's own model IDs.
7. **Pricing.** Usage keeps the runner's canonical provider (`anthropic`,
   `openai`, `google`) with the gateway's model ID. A Claude Code request for
   `anthropic/claude-opus-5-5` is priced under provider `anthropic`, model
   `anthropic/claude-opus-5-5`. As on vendor routes, a monetary budget
   requires a price for every requested model.

## Consequences

- **What works.** Claude Code, Codex, Pi and agy (Gemini API key) can run
  through a company gateway with bearer or header tokens. Claude subscriptions
  can go through gateways that require their own header. Tokens stay out of
  the sandbox, prompts, logs and API responses.
- **Manual renewal.** Tokens that expire daily must be replaced by an owner
  or admin. The UI shows the token status, and turns fail with a clear code.
  Automatic renewal through a company key service is a possible follow-up.
- **Subscription exposure.** With `anthropic_subscription_header` the
  gateway operator receives the Claude subscription token. Only owners and admins can
  allow it, per endpoint, and the UI says so.
- **Interactive Claude.** Claude Code started by hand in a bot computer
  (ADR-0012) uses the same proxy route and the gateway, but its helper models
  are not pinned. Under a budget they need prices.
- **Not covered.** A ChatGPT plan through a gateway, agy over ACP or Google
  Cloud, and automatic token renewal.
- **Rebuild.** `make sandbox-image proxy-image` and a computer restart pick up
  the agent and proxy changes. An old agent ignores `pin_helper_models`; its
  unpriced helper requests then fail closed under a budget.
- **Tests.** Unit tests cover header rules, protocol selection, token status,
  path mapping, header injection and stripping, expiry, 401/403 handling and
  subscription passthrough. Integration tests cover RBAC, cross-workspace
  access, protocol checks, the no-fallback rule, the schema checks, the
  engine preflight and an end-to-end proxy request with usage settlement.
