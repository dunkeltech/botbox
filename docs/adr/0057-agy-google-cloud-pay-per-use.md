<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0057. Run agy with a Google Cloud project and pay-per-use billing

- **Date:** 2026-12-08
- **Status:** Accepted

## Context

[ADR-0040](0040-agy-gemini-api-key-route.md) routes `agy` through `/llm/google`
using a Gemini API key (`llm-google`), and
[ADR-0041](0041-native-antigravity-acp.md) runs `agy acp` with a native Google
sign-in inside an isolated container (`google-acp`). Enterprise and Google Cloud
users also need a mode where `agy` targets a specific Google Cloud project with
pay-as-you-go (pay-per-use) Vertex AI billing and zero-secret sandbox isolation.

An offline spike on 2026-12-08 tested the pinned `agy` 1.5.26 binary inside
`botbox/sandbox:dev` (`--network none`) against a local loopback server with
`AGY_ADC_AUTH=true` and `GOOGLE_CLOUD_PROJECT`:

- `agy` accepts `AGY_ADC_AUTH=true` with `GCE_METADATA_HOST` serving
  `/computeMetadata/v1/project/project-id` and
  `/computeMetadata/v1/instance/service-accounts/default/token` (`Metadata-Flavor: Google`),
  authenticating headlessly with a synthetic placeholder token (`botbox-placeholder-adc`)
  without any interactive browser or TUI prompt.
- `agy` rejects unknown `modelProvider` values (such as `"vertex"`) and ignores
  `GOOGLE_VERTEX_BASE_URL` for `AGY_ADC_AUTH=true`. Instead, it connects over
  `HTTPS_PROXY` (`CONNECT aiplatform.googleapis.com:443`, trusting `SSL_CERT_FILE`)
  and calls:
  `POST https://aiplatform.googleapis.com/v1/projects/{project}/locations/{location}/publishers/google/models/{model}:streamGenerateContent?alt=sse`
  with `Authorization: Bearer botbox-placeholder-adc` and `X-Goog-User-Project: {project}`.
- Blocking optional background calls (`www.googleapis.com`,
  `daily-cloudcode-pa.googleapis.com`, `play.googleapis.com`, and third-party
  `rawPredict` model availability probes) still allows Gemini turns to succeed.
- Upgrading `agy` from 1.5.9 to 1.5.26 also shifted ACP MCP calls from flat
  `mcp_<server>_<tool>` declarations to `call_mcp_tool(ServerName, ToolName, Arguments)`,
  so `google-acp` tool validation in `native_google_tools.go` and `acp.go`
  must validate both shapes for `botbox-computer`.

## Options Considered

### Option A — Mount Service Account JSON or user ADC into the sandbox
- **Cons:** Violates the zero-secret sandbox invariant (AGENTS.md Rule #7). Any
  process or prompt injection in the sandbox could exfiltrate the private key
  or token. Rejected.

### Option B — User OAuth refresh flow for personal/workspace ADC
- **Cons:** Requires interactive workstation login/pairing and binds the bot to
  a single human user's rotating credentials, whereas Google Cloud projects for
  automated bot teams are standardly accessed with scoped Service Accounts.

### Option C — Dedicated `google-cloud` provider with write-only Service Account JSON and inspected `aiplatform.googleapis.com` proxy
- **Pros:**
  - Keeps real Service Account keys and OAuth access tokens strictly outside
    the sandbox in the control plane and per-bot egress proxy.
  - Binds each bot to an explicit `google_cloud_project` stored in the database
    and enforced server-side on every request (the sandbox cannot switch
    projects or billing tiers).
  - Reuses the per-bot `BotCA` TLS inspection, guardrails, and regular
    pay-per-use (`billing_kind = 'metered'`) budget settlement under canonical
    model price provider `google`.
- **Cons:** Requires updating `agy` to 1.5.26 and terminating TLS for
  `aiplatform.googleapis.com:443` in `egress-proxy` with strict path validation.

## Decision

Adopt Option C:

1. Add provider `google-cloud` (`agy · Google Cloud (Pay-per-use)`) requiring a
   validated `google_cloud_project` ID (`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`) on the
   bot record and write-only Service Account JSON secret `llm-google-cloud`
   (bot or workspace scope, `domainMatch = "aiplatform.googleapis.com"`,
   `auth_kind = "google_cloud_sa"`).
2. Pin `token_uri` during Service Account validation and exchange to
   `https://oauth2.googleapis.com/token` (preventing SSRF). Sign RS256 JWT
   assertions in pure Go stdlib outside the sandbox using `NewSafeHTTPClient`
   and cache short-lived access tokens in memory keyed by secret fingerprint.
3. Run `agy` in the sandbox with `AGY_ADC_AUTH=true`,
   `GOOGLE_CLOUD_PROJECT=<project>`, and `GCE_METADATA_HOST=<egress-host>`
   (without `GEMINI_API_KEY` or `modelProvider: "gemini"`). The egress proxy
   serves `/computeMetadata/v1/*` only for `google-cloud` bots with
   `Metadata-Flavor: Google`, returning `botbox-placeholder-adc`.
4. Inspect `CONNECT aiplatform.googleapis.com:443` only for `google-cloud` bots
   (still honoring explicit `blocked_hosts` and blocking all direct tunnels to
   other `googleapis.com` hosts). Enforce the DB-configured project on both the
   URL path and `X-Goog-User-Project`, restrict paths to Vertex Gemini
   `publishers/google/models/{model}:(streamGenerateContent|generateContent)`,
   run input/output guardrails, prevent token echo, and settle `usageMetadata`
   as metered pay-per-use (`subscriptionContextKey{} == false`) under price
   provider `google`.

## Consequences

- Sandbox and egress-proxy images must be rebuilt (`make sandbox-image proxy-image`).
- Admins configure Google model prices under provider `google` as for `google`
  and `google-acp`.
- The Service Account must have Vertex AI access (for example `roles/aiplatform.user`)
  on the configured billed project, with `aiplatform.googleapis.com` enabled.
