<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0066. Local and private HTTP MCP servers

- **Date:** 2026-12-14
- **Status:** Accepted

## Context

[ADR-0029](0029-mcp-proxy-and-bot-tool-policies.md) established the workspace MCP registry and control-plane proxy (`backend/internal/mcpproxy`) so bots can use external MCP servers without seeing their credentials. At that time, `mcpproxy.ValidateEndpointURL` delegated to `mitmproxy.CanonicalHTTPSOrigin` and `mcpproxy.NewUpstreamClient` dialed exclusively through `netguard.DialPublic`. Together these enforced public DNS hosts over `https://` on port `443` only.

Users running local MCP servers on their development host (for example `http://localhost:8080/mcp`), on a private LAN/VPN, or as adjacent Docker/Kubernetes services could not register them: registration failed with `only https targets are allowed`, and even with URL validation relaxed, `netguard.DialPublic` rejects loopback and RFC 1918 addresses while containerized `egress-proxy` workers resolve `localhost` to themselves instead of the Docker host.

Meanwhile, [ADR-0059](0059-openai-compatible-llm-endpoints.md) introduced `netguard.DialEndpoint` and loopback host translation for local LLM servers while maintaining [AGENTS.md §7](../../AGENTS.md#7-security-invariants-never-break-these) invariants: credentials stay outside bot sandboxes, and cloud metadata, link-local, relay, and control-plane services remain unreachable.

## Options Considered

### Option A — Keep public HTTPS:443 only

- **Pros:** Minimal attack surface; no private network dialing from `api` or `egress-proxy`.
- **Cons:** Blocks local development MCP servers and self-hosted private MCP tools unless fronted by public TLS termination on port 443.

### Option B — Allow http/https and custom ports for any host (same as ADR-0059)

- **Pros:** Reuses `llmendpoints` URL rules directly.
- **Cons:** Allows workspace admins to register unencrypted `http://` MCP servers or non-443 ports against public internet hosts, weakening transport expectations for remote SaaS integrations.

### Option C — Strict split: public hosts remain HTTPS:443, local/private targets allow HTTP/HTTPS and custom ports

- **Pros:** Preserves strict `https://...:443` for public internet MCP servers and keeps existing canonical URLs unchanged, while enabling local and private MCP servers over `http://` or `https://` on any valid port with a dedicated private-only dialer (`netguard.DialPrivateEndpoint`) and control-plane deny list.
- **Cons:** Requires classifying targets into public vs. local/private at both validation and dial time so a local-looking hostname cannot resolve to a public IP to bypass HTTPS-443.

## Decision

Adopt **Option C**:

1. **Host classification (`mcpproxy.IsLocalOrPrivateHost`):**
   - Local/private IP literals: loopback (`127.0.0.0/8`, `::1`), RFC 1918 (`10/8`, `172.16/12`, `192.168/16`), IPv6 ULA (`fc00::/7`, excluding AWS `fd00:ec2::/32`), and CGNAT (`100.64.0.0/10`), excluding denied ranges (`169.254/16`, `fe80::/10`, `0.0.0.0/8`, multicast, unspecified, relay prefixes).
   - Local/private hostnames: `localhost`, `*.localhost`, `host.docker.internal`, `gateway.docker.internal`, single-label service names, and `.local`, `.internal`, `.lan`, `.home.arpa`, `.localdomain` suffixes.
2. **Endpoint URL rules (`mcpproxy.ValidateEndpointURL`):**
   - Public hosts remain restricted to `https://` on port `443` with canonical format `https://<host>:443<path>`, preserving compatibility with existing database rows and credential-target checks.
   - Local/private targets allow `http` and `https` on ports `1..65535` (omitting default ports `:80` / `:443` in the canonical URL) and still forbid userinfo, query parameters, fragments, wildcards, and path traversal.
   - All existing authentication schemes (`none`, `bearer`, `header`, `basic`) remain permitted on local/private `http://` endpoints, because local and LAN MCP tools commonly expect bearer or API-key headers. Credentials stay envelope-encrypted outside sandboxes and are scrubbed from errors and tool outputs.
3. **Dual-policy dialing (`netguard.DialPrivateEndpoint` & `mcpproxy.UpstreamClient`):**
   - Public targets continue dialing strictly via `netguard.DialPublic` over `https://` port `443`.
   - Local/private targets dial via `netguard.DialPrivateEndpoint`, which resolves once, rejects any answer containing public IPs or denied metadata/link-local/relay ranges, and rejects control-plane listeners (`API`, `Postgres`, `NATS`, `auth-broker`, `sandbox-relay`, `metrics`) by hostname and resolved IP+port.
4. **Loopback translation (`cmd/api` & `cmd/egress-proxy`):**
   - `egress-proxy` workers run in Docker containers and translate loopback hosts (`localhost`, `*.localhost`, `127.0.0.0/8`, `::1`) to `EGRESS_PROXY_LLM_LOOPBACK_HOST` (`host.docker.internal`).
   - `cmd/api` accepts `BOTBOX_MCP_ENDPOINT_HOST_ALIAS` with fallback to `BOTBOX_LLM_ENDPOINT_HOST_ALIAS` (set in `compose.yaml`).
   - For `http://` requests rewritten to the loopback alias, the original `Host` header (for example `localhost:8080`) is preserved so local MCP SDK servers with DNS-rebinding `Host` header checks accept container-originated requests.

## Consequences

- Workspace owners and admins can register local and private MCP servers (for example `http://localhost:8080/mcp`), sync their tool catalogs, and expose policy-gated tools to bots without credentials entering sandboxes.
- Public internet MCP integrations cannot downgrade to `http://` or non-443 ports, and DNS rebinding from a `.local`/single-label name to a public IP is rejected at dial time.
- Running Docker bot computers require rebuilding the egress proxy image (`make proxy-image`) and restarting their environments to pick up the updated `egress-proxy` binary.
