<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0056. In-chat Git change cards and sandbox diff viewer

- **Date:** 2026-12-07
- **Status:** Accepted
- **Extends:** [ADR-0008](0008-private-dms-durable-turns-and-budgets.md) and [ADR-0055](0055-multiple-private-chats-per-bot.md)

## Context

When a bot edits code inside its sandbox computer, humans in direct messages and
group chats want to see directly from chat which files the bot changed and
inspect the exact code diff without opening the XFCE desktop or running manual
commands in the terminal tab.

Because bots already work in Git repositories inside `/home/bot`, Git provides
both the per-turn delta (including commits created during a turn and uncommitted
edits) and live repository states (`working_tree` and `branch` vs base branch).

## Options

1. **Add dedicated Git RPCs to `AgentService` (proto + sandbox agent binary).**
   Gives typed protobuf framing, but requires rebuilding and rolling out the
   sandbox image whenever Git inspection queries evolve.
2. **Live-only inspection via `ExecCommand` without database snapshots.**
   Avoids schema changes, but historical chat turns lose their per-turn change
   summary once later turns modify or commit the same files, or when the sandbox
   is stopped.
3. **Hardened read-only `git` over `compute.Driver.ExecCommand` plus persisted per-turn snapshots.**
   Reuses the existing `/home/bot`-confined `ExecCommand` channel (no sandbox
   image rebuild), captures a bounded, secret-redacted per-turn snapshot when a
   turn finishes, and also exposes live `working_tree` and `branch` diffs while
   the sandbox is running.

## Decision

Adopt Option 3:

1. **Hardened Git execution (`backend/internal/gitdiff`):**
   - Run `git` only via explicit argument slices (never a shell) with `--`
     separators before file paths and hardened configuration overrides
     (`-c diff.external= -c core.fsmonitor=false -c core.pager=cat -c protocol.ext.allow=never --no-ext-diff --no-color`)
     so repository `.git/config` files cannot execute hooks or external diff
     drivers.
   - Confine repository paths strictly under `/home/bot` and reject path
     traversal (`..`), null bytes, and leading `-` flags.
   - Validate user-selected `baseRef` values strictly (`ValidateGitRef`) to
     prevent git flag smuggling or revision-range injection, and bound listed
     local/remote branch refs per repository (`for-each-ref` capped at 100
     entries).
2. **Per-turn snapshots + live scopes:**
   - Before a turn executes, `engine.Worker` captures a lightweight baseline per
     discovered repository (`HEAD` SHA and dirty/untracked object hashes). On
     turn completion (or interruption/budget stop after potential edits), it
     computes the per-turn delta (commits since baseline plus uncommitted edits
     and newly added untracked text files), redacts known secret values, bounds
     payload sizes (100 files max, 512 KiB total diff, 128 KiB per file), and
     stores the snapshot in `bot_turn_git_snapshots` alongside a compact
     `git_changes` chat message.
   - Live endpoints `GET /api/workspaces/{workspaceID}/bots/{botID}/git/repos`
     and `GET /api/workspaces/{workspaceID}/bots/{botID}/git/changes` support
     `scope=turn`, `scope=working_tree`, and `scope=branch` (with optional
     `baseRef` to compare against any local or remote-tracking branch, falling
     back to `refs/remotes/origin/HEAD`, `main`, `master`, or `HEAD~1`).
3. **Authorization and security invariants:**
   - Bots are always addressed by `bot_id` (UUID, scoped by `workspace_id`).
   - Live Git inspection follows `ActionViewWorkspace` (matching sandbox file
     reads). Turn snapshots (`scope=turn`) additionally enforce conversation
     read access (direct-message ownership or group membership) and return `404`
     otherwise so private chat activity cannot leak across users or workspaces.
   - Known workspace and bot secret values are scrubbed from diffs and paths
     before persistence or API responses.

## Consequences

- Chat transcripts retain an auditable, clickable `git_changes` summary card
  even when the bot's sandbox is later stopped or subsequent turns change the
  working tree.
- No sandbox container image rebuild is required.
- Diffs exceeding configured file-count or byte bounds are marked `truncated`
  explicitly rather than failing the bot turn or exhausting API/DB memory.
