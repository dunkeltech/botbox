<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0053. devenv in bot sandboxes

- **Date:** 2026-12-03
- **Status:** Accepted

## Context

Bots need to run projects that declare their toolchains and tasks with devenv.
The sandbox runs as a single unprivileged user under the Docker isolation
described in [ADR-0043](0043-sandbox-runtime-and-hardening.md).

## Options

- Install Nix and devenv at container startup. This adds an external dependency
  to every cold start and makes the tool unavailable under restricted egress.
- Use a host store or privileged Nix daemon. This would extend the sandbox's
  trust boundary and require additional runtime infrastructure.
- Bake the upstream devenv and Nix runtime closures into the sandbox image.

## Decision

Copy the registered runtime closures from the digest-pinned upstream image.
Keep them as Nix garbage collection roots and expose the commands on the normal
PATH so desktop terminals and agent subprocesses can reach them.

The `bot` user owns a single-user Nix store inside its container. Nix runs
builds as `bot` with Docker providing isolation. Downloads inherit the existing
proxy and CA settings, so the bot's egress policy applies to inputs and caches.

## Consequences

- Starting devenv and building with local inputs requires no network access.
- The runtime closures increase the sandbox image size. Downloaded store paths
  live in the container's writable layer and can be fetched again when the
  container is replaced. Projects in the bot's home volume persist.
