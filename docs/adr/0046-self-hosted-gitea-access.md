<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0046. Self-hosted Gitea access with workspace registration and reviewed credential boundaries

- **Date:** 2026-11-29
- **Status:** Accepted & Implemented
- **Extends:** [ADR-0016](0016-zero-context-secret-requests-and-auth-broker.md), [ADR-0019](0019-live-public-gitlab-and-bot-assignment.md), and [ADR-0020](0020-self-hosted-gitlab-cli-grants.md)

## Context

Teams hosting repositories on self-hosted Gitea need bots to work with private repositories, issues, pull requests, and Git over HTTPS using the same workspace governance, egress isolation, and zero-context credential approval flows established for self-hosted GitLab.

Gitea differs from GitLab in three protocol details:
1. Gitea has no fixed SaaS fallback origin for self-hosted setups; every request must target a workspace-registered, bot-assigned HTTPS origin.
2. Gitea personal access tokens authenticate REST `/api/v1/` requests using `Authorization: token <secret>` rather than `Bearer` or `PRIVATE-TOKEN`.
3. Gitea Git over HTTPS uses HTTP Basic authentication (`<username>:<token>` when a username is supplied, or `<token>:x-oauth-basic` when only a token is provided). Both `gitea_api` and `gitea_git` therefore target the `Authorization` header on the same host while requiring separate credential grants.

## Options

1. Pass real Gitea passwords or PATs into the sandbox (`gt auth login`, `.git-credentials`, or environment variables). Rejected: violates ADR-0016 and leaks credentials into the sandbox filesystem, process arguments, or LLM context.
2. Reuse generic workspace secrets or allow arbitrary `target_origin` values. Rejected: loses reviewed method/path boundaries, mixes API and Git grants, and allows unapproved hosts or legacy wildcard secrets to bypass revocation.
3. Mirror the GitLab architecture with Gitea-specific workspace registration, explicit bot assignments, reviewed `gitea_web`/`gitea_api`/`gitea_git` adapters, `Authorization: token` support, and separate API/Git credential boundaries.

## Decision

Choose option 3:

- **Workspace registration and bot assignments:** Workspace owners and admins register up to 20 immutable HTTPS origins on port 443 in `gitea_instances` via `/api/workspaces/{workspaceID}/gitea-instances` (including `https://gitea.com` if desired; no implicit SaaS default). Bot managers assign zero or more registered origins per bot in `bot_gitea_instances`. Assignments never expand egress policy; explicit allowlist rules and blocks remain independent.
- **Browser login (`gitea_web`):** `authbroker` binds Chromium contexts to `/user/login` with selectors `input[name='user_name']`, `input[name='password']`, and `button[type='submit']`, using the per-context public-DNS `publicOriginProxy` (`proxyBypassList="<-loopback>"`). Same-origin 2FA/WebAuthn redirects (`/user/two_factor`, `/user/webauthn`) or repeated login pages trigger human takeover.
- **REST API (`gitea_api`):** `mitmproxy` adds `SchemeToken` (`auth_scheme = 'token'`), injecting `Authorization: token <secret>` solely on reviewed `/api/v1/` paths with `GITEA_TOKEN` placeholders for `gt` (`gitea.com/gitea/cli`) and `curl`.
- **Git over HTTPS (`gitea_git`):** `mitmproxy` injects `Authorization: Basic` solely on `.git/info/refs`, `.git/git-upload-pack`, and `.git/git-receive-pack` with `AllowBinaryPack: true` and the 64 MiB Git mediation cap. When the human supplies a username, Basic auth sends `<username>:<secret>`; when omitted, it falls back to `<secret>:x-oauth-basic` so PAT-only approvals work without a separate username.
- **Separate API and Git grants:** Secret conflict lookups match `adapter_id` alongside `(domain_match, path_prefix, header_name)` so `gitea_api` and `gitea_git` persist and rotate independently on the same origin even though both use `Authorization`.
- **Revocation and credential boundaries:** `gitea_known_origins` retains removed origins so legacy generic or wildcard secrets cannot bypass reviewed Gitea boundaries. Removing a bot assignment revokes its `gitea_web` sessions, deletes its persisted Gitea bot secrets, revokes its Gitea leases, cancels pending requests, and records per-bot exclusions in `gitea_workspace_secret_blocks` for inherited workspace secrets. Removing a workspace instance revokes all assigned bots' sessions, leases, requests, and persisted secrets in both scopes. Re-adding requires fresh approval.
- **CLI distribution:** `gt` (`gitea.com/gitea/cli` v2.0.0) is declared in `devenv.nix` for host integration tests and pinned with SHA-256 verification in `images/sandbox/Dockerfile`.

## Consequences

- Bots can browse private Gitea repositories, call `/api/v1/` with `gt` or `curl`, and run `git clone`, `git fetch`, and `git push` over HTTPS without real credentials ever entering sandboxes, prompts, logs, or API responses.
- API and Git grants remain strictly separated by adapter and request path.
- Private-network target IPs, custom CA trust roots, non-443 ports, subpath installations, cross-origin SSO, and SSH remain out of scope unless added via separately reviewed adapters.
