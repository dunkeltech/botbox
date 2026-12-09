<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0059. Run Pi against workspace OpenAI-compatible LLM endpoints

- **Date:** 2026-12-08
- **Status:** Accepted

## Context

Pi bots can only use OpenRouter ([ADR-0034](0034-pi-openrouter-cli.md)).
Teams that run their own models want a bot to use them instead: LM Studio or
Ollama on a laptop, llama.cpp on a workstation, or vLLM on a GPU server. All of
them offer an OpenAI-compatible Chat Completions API. Most listen on loopback
or a private network, often over plain HTTP on a custom port, and many need no
API key (issue #45).

Today three rules prevent this:

- The LLM proxy hard-codes one public upstream per provider.
- Its client dials only public addresses on port 443 over HTTPS
  (`netguard.DialPublic`). This blocks SSRF to metadata services and to the
  control plane.
- Every model route needs a provider secret.

The sandbox invariants still apply ([AGENTS.md §7](../../AGENTS.md)). The
sandbox gets no route to the endpoint and never sees its address or key. Risky
actions are enforced in the proxy.

### Spike

An offline spike on 2026-12-08 ran the pinned Pi 1.5.2 in `botbox/sandbox:dev`
(`--network none`). It used a loopback fixture for Chat Completions and the
desktop MCP server. No real model was called. The test is now
`images/sandbox/tests/pi_openai_compatible_contract.py`.

- **Custom provider.** A provider ID that Pi does not know creates a new
  provider in `models.json`. It needs `api: "openai-completions"`, a
  `baseUrl`, an `apiKey` and a `models[]` entry. With `--offline` there is no
  catalog, so the saved model must be listed.
- **Model selection.** `--provider openai-compatible --model
  openai-compatible/<id>` selects the exact ID. IDs that contain `/` and `:`
  reach the server unchanged, such as `thinkingmachines/inkling-2-mini` and
  `qwen2.5-coder:7b`. An exact ID match wins over Pi's `:<thinking>` suffix.
- **Request shape.** Requests go to `<baseUrl>/chat/completions` with
  `Authorization: Bearer <apiKey>`, `stream: true`,
  `stream_options.include_usage: true` and `max_tokens`.
  - Pi detects server quirks from the base URL, which is always the proxy
    here. So the `compat` fields are set explicitly:
    - no `store`
    - no `reasoning_effort`
    - no `developer` role
    - `max_tokens` instead of `max_completion_tokens`
- **Images.** With `input: ["text"]`, Pi replaces a tool image with
  "(tool image omitted: model does not support images)". With
  `["text", "image"]`, it sends the image.
- **Sessions.** Tool calls, MCP results and session resume behave as with
  OpenRouter.

## Options Considered

### Option A — Operator allowlist in the environment

- **Pros:** The operator decides which private origins workers may reach.
  Safest for shared deployments.
- **Cons:**
  - Configuration lives outside the app and needs a restart.
  - Self-hosters, the main audience, edit files to try a local model.

### Option B — Admin-registered endpoints, private addresses allowed

- **Pros:** Works from the UI like GitLab, Gitea and MCP registrations.
- **Cons:** A workspace admin can point the egress worker at private
  addresses. In a multi-tenant deployment the operator may not trust
  workspace admins with that.

### Option C — Both: UI registration, private targets only if the operator allows them

- **Pros:** Combines A and B.
- **Cons:** Two places to configure and more states to explain. No current
  deployment needs it.

## Decision

Use **Option B**, with narrow limits that hold even when an admin registers a
hostile address.

1. **Provider.** The new provider is `openai-compatible`, run by Pi.
   `RunnerForProvider` returns `("pi", "openai-compatible")`.
   - Prices, budgets and `usage_records.provider` use `openai-compatible` as
     the canonical provider.
   - The computer needs a model price before it starts, as for every
     provider. Local models use zero rates.
   - With all rates at zero, a request that ends without usage settles at
     cost 0 instead of unknown usage. Any token count costs nothing, so
     there is nothing to review. A local server that crashes mid-stream,
     for example out of GPU memory, then cannot block monetary budgets.
     This applies to every provider with zero rates.
2. **Endpoints.** The table `llm_endpoints` holds each workspace's name,
   normalized base URL and optional API key.
   - The key is an envelope encrypted like `mcp_servers`, with AAD scope
     `llm_endpoint`. It is write-only and the KEK rotation covers it.
   - Only owners and admins manage endpoints
     (`ActionManageLLMEndpoints`). All members can list them, without keys.
   - A bot binds to one endpoint through `bots.llm_endpoint_id`, a composite
     foreign key on `(workspace_id, id)`, so a bot cannot point at another
     workspace's endpoint. A check ties the column to the provider.
   - An endpoint that bots use cannot be deleted (`409 llm_endpoint.in_use`).
3. **URL rules** (`llmendpoints.NormalizeBaseURL`).
   - Accepted: `http` or `https`, any port, IP literals, `localhost` and
     single-label names such as Docker service names.
   - Rejected: credentials, queries, fragments, `..` segments, numeric host
     names, and literals of the denied ranges below.
4. **Dialer** (`netguard.DialEndpoint`). Private, loopback and CGNAT/VPN
   addresses are allowed on purpose.
   - It resolves once and dials the checked literal, so DNS rebinding cannot
     swap the target between check and connect.
   - These ranges are always denied, and so is an answer that mixes them in:
     - link-local (`169.254/16` with cloud metadata, `fe80::/10`)
     - the Azure wireserver, AWS `fd00:ec2::/32` and site-local IPv6
     - multicast, `0.0.0.0` and `240/4`
     - NAT64 and 6to4/Teredo relays, which embed any IPv4 address
   - `0.0.0.0/8` stays open apart from `0.0.0.0`, because OrbStack serves
     `host.docker.internal` on `0.250.250.254`.
   - The control-plane services of the caller are denied by name and by
     resolved address: database, NATS, auth broker, sandbox relay and, in the
     API, its own listeners.
   - Redirects and proxy settings are ignored.
5. **Proxy route.** `/llm/openai-compatible/*` paths are relative to the base
   URL.
   - Only `POST /chat/completions` is admitted. Model listing, embeddings and
     vendor admin APIs such as LM Studio's `/api/v0` stay closed to the
     sandbox.
   - The worker resolves the bot's endpoint for every request, so URL and key
     changes apply without a restart.
   - A keyless endpoint uses the new `AuthKindNone`. It is valid only on this
     route, which needs a dedicated `EndpointClient` and never falls back to
     the public client.
   - Budgets, guardrails (OpenAI chat format) and usage settlement work as on
     OpenRouter.
   - Admission meters only the bot's saved model, because one endpoint
     serves many models under one price key.
   - There is no overall timeout: local models can stream for longer than any
     fixed limit, and the turn timeout cancels the request. A 10-minute
     response header timeout covers model loading and long prompts.
6. **Loopback means the Docker host.** People register what LM Studio shows,
   such as `http://localhost:1234/v1`.
   - The egress worker always runs in a container, so it rewrites loopback
     hosts to `host.docker.internal`. Its container gets
     `host.docker.internal:host-gateway` for Linux engines.
   - The setting `EGRESS_PROXY_LLM_LOOPBACK_HOST` recreates existing workers
     on upgrade.
   - The API lists models directly: in devenv it runs on the host. When the
     API itself runs in a container, `BOTBOX_LLM_ENDPOINT_HOST_ALIAS` gives
     the same rewrite; `compose.yaml` sets it.
7. **Model discovery.** `GET .../llm-endpoints/{id}/models` reads
   `GET {base}/models`.
   - Owners, admins and members can call it to pick a bot model. Viewers
     cannot, because they cannot create bots.
   - Limits: 5 s timeout, 1 MiB response, 500 IDs. Only IDs that pass
     `ValidEndpointModel` are returned.
   - Failures return `502 llm_endpoint.unreachable` without upstream details.
   - The bot editor offers the endpoint's models and marks those without a
     price; only priced models can be saved.
8. **Agent.** `RunCLIRequest` gains `pi_provider`, `context_window` and
   `image_input`.
   - The agent writes a `models.json` with only the `openai-compatible`
     provider. The base URL is the proxy route and the key is
     `botbox-placeholder`.
   - The context window defaults to 32768, because local servers often load
     models with far less than Pi's 128k default. `maxTokens` is the smaller
     of a quarter of the window and 16384.
   - An old sandbox image ignores the new fields and calls `/llm/openrouter`,
     where admission fails because the provider does not match. The request
     fails closed.

## Consequences

- **What works.** Bots can use LM Studio, Ollama, llama.cpp, vLLM or a hosted
  OpenAI-compatible gateway. Endpoint keys stay out of the sandbox, prompts,
  logs and API responses.
- **Residual risk.** In a shared deployment, a workspace admin can make the
  egress worker send chat completion requests to any private address outside
  the denied ranges. The sandbox controls the request body, and it reads the
  response only on that path. Operators who need to prevent this should
  firewall the worker network. Option C stays possible as a follow-up.
- **Rebuild.** Rebuild with `make sandbox-image proxy-image` and restart bot
  computers. The new worker setting replaces old workers automatically.
- **Server requirements.**
  - The server must stream `usage` with `include_usage` and end streams with
    `[DONE]`, or token counts are unknown. LM Studio, Ollama, llama.cpp and
    vLLM do this. With non-zero rates, unknown usage blocks monetary budgets
    until reconciled; with zero rates it settles at cost 0.
  - Pi's context window covers the conversation, not tool definitions.
    Assigned MCP servers can add tens of thousands of tokens to every
    request. In the first manual test, a GitLab MCP server raised the prompt
    from about 10k to 45k tokens. LM Studio had loaded the model with 32k
    and ran out of GPU memory.
  - On Linux the server must listen on an address the Docker bridge can
    reach, not only `127.0.0.1`. Docker Desktop and OrbStack forward
    `host.docker.internal` to host loopback.
- **Tests.**
  - `make test-sandbox-pi` also runs the new contract test against the pinned
    Pi.
  - Unit and integration tests cover the dialer, URL rules, RBAC,
    cross-workspace access, key handling, proxy paths and usage settlement.
