<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0045. Explicit inter-sandbox HTTP grants and loopback relay

## Status

Accepted

## Context

Each bot computer runs on its own isolated internal Docker bridge ([ADR-0038](0038-split-egress-and-chromium-isolation.md))
and has no direct network route to other bot sandboxes. When one bot starts a local web
preview or HTTP API bound to `127.0.0.1` inside its sandbox, another bot in the same
workspace cannot open that preview or call that service.

At the same time, bot sandboxes must never receive host-published ports, join shared Docker
bridges, or bypass per-bot authorization and credential boundaries.

## Options

- **Publish sandbox application ports on the host or join bot networks:** Broadens network
  reachability to all bots or host processes and breaks per-bot bridge isolation.
- **Let egress workers hold the Docker socket or dial container bridge IPs directly:**
  Violates the trust boundary where only the API owns the Docker socket and fails on
  interface-scoped macOS Docker Desktop bridges ([ADR-0013](0013-localhost-agent-port.md)).
- **Explicit per-route grants enforced by the egress worker and relayed by a narrow
  control-plane loopback endpoint:** Keeps isolated bridges, requires per-request
  grant verification, and reaches only the approved loopback port inside the destination
  sandbox through the API's Docker socket tunnel.

## Decision

Use explicit, one-way, port-specific HTTP grants (`sandbox_http_grants`) keyed by
`(workspace_id, source_bot_id, destination_bot_id, destination_port, protocol)` and
scoped strictly by `workspace_id`.

1. **Grant management and in-chat requests:** Workspace owners and admins manage grants
   through `/api/workspaces/{workspaceID}/sandbox-grants` and **Workspace settings →
   Sandbox access**. Bots may also call `request_sandbox_http_access` during an active
   DM or group turn, posting an inline `sandbox_http` approval card in chat that only
   workspace owners and admins can allow or deny. An active turn can discover
   names and IDs in its workspace through `list_sandbox_destination_bots`. Access
   requests still require a UUID because display names can be shared. A new approval
   card commits only while the originating turn is running without a stop request,
   so a delayed call cannot attach its reason to another conversation. A pending
   request for the same source, destination, port, and conversation reuses its
   card, even when the reason changes. Each turn can create at most three new
   cards to limit approval notifications. Platform
   infrastructure ports (`5900`, `6080`, `9090`, `9091`, `9222`) and out-of-range ports
   are rejected. Grants survive sandbox restarts and cascade-delete when either bot
   is removed.
2. **Egress proxy authorization:** Requests to `http://<destination_bot_id>.sandbox.botbox.internal:<port>`
   are intercepted in the caller's trusted egress worker before public egress. The
   worker derives `(workspace_id, source_bot_id)` exclusively from its pinned worker
   identity, verifies the grant in PostgreSQL on each request, rejects `CONNECT` and
   upgrade requests (`403`, HTTP-only in v1), never injects platform credentials, and
   never falls back to public egress.
3. **Control-plane loopback relay:** Approved HTTP requests are forwarded with a
   per-bot HMAC token (`EGRESS_PROXY_SANDBOX_RELAY_TOKEN`) to a dedicated internal API
   relay listener (`BOTBOX_SANDBOX_RELAY_ADDR`), which re-verifies the token and grant,
   resolves the destination bot's current running container `env_id`, and dials
   `127.0.0.1:<port>` inside that sandbox through `LoopbackDialer.DialApprovedLoopback`
   with bounded timeouts and body limits. Request bodies over 32 MiB receive
   `413` when the declared length or the bytes read exceed the limit. The relay
   sets the HTTP `Host` to the loopback address and granted port so local preview
   servers can use their default host validation. It supplies the approved
   internal authority in `X-Forwarded-Host` and the scheme in
   `X-Forwarded-Proto` after stripping caller-supplied forwarding headers.
   Each destination sandbox allows 16 concurrent Docker HTTP relay helpers
   across all sources and ports to protect its process budget. When the limit
   is reached, new requests receive `429`.
4. **Live revocation:** Revoking a grant or deleting either bot cancels active relay
   and worker streams immediately via `StreamRegistry` and a NATS revocation event,
   closing in-flight HTTP connections. When Docker closes the HTTP relay's input
   pipe, the relay process exits and releases its loopback socket even if the
   destination is still connected. The helper also has a lifetime derived from
   the remaining HTTP request deadline, so it exits even when a blocked upload
   delays the input hangup. A helper holds its slot until Docker confirms its
   exit or the watchdog lifetime and a cleanup grace period have elapsed.

## Consequences

- Bot A can reach Bot B's `127.0.0.1:<port>` HTTP server via `HTTP_PROXY` (for both
  `curl` and the sandbox browser) immediately after grant creation with no sandbox
  restart and no published host ports.
- Only HTTP traffic to explicitly granted ports is permitted; raw TCP tunneling
  remains blocked until a future protocol extension reuses `sandbox_http_grants`.
- Request and response bodies, credentials, and relay tokens stay out of logs.
