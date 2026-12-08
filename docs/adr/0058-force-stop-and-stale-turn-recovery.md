<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# ADR-0058 · Manual force-stop and periodic stale-turn recovery

## Context

[ADR-0028](0028-stop-private-chat-turns.md) introduced cooperative turn cancellation by persisting `stop_requested = true` on `bot_turns` and letting the running worker poll it every 500 ms before finalizing cleanup.

Two failure modes leave a turn stuck in `status = 'running'` (and the UI stuck on **Stopping…**):

1. **Lost worker without subsequent messages:** When an API/worker process restarts or crashes mid-turn (for example during an `air` dev rebuild), `ExpireStaleBotTurns` previously ran only inside `Worker.Process` when a *new* queued turn arrived for that bot. Without a new message, an orphaned `running` turn stayed stuck indefinitely even after `run_deadline_at + 5m` elapsed.
2. **Immediate operator recovery:** Even when new work is queued or a worker's subprocess/RPC call is hung, users and bot managers had no manual way to clear the stuck `running` slot before `run_deadline_at + 5m` expired. Restarting the bot's sandbox container only affects `environments` and does not update `bot_turns`.

## Options

- **Blindly clear all `running` turns on API startup.** Unsafe in multi-replica deployments where another API replica may still own active turns.
- **Expire stale turns periodically across all bots and add explicit force-stop endpoints.** Keeps multi-replica safety for automatic expiry while giving users and bot managers an immediate manual escape hatch.

## Decision

1. **Periodic stale-turn reaper:** Add `ExpireAllStaleBotTurns` and run `Runtime.ExpireStaleTurns` on a 1-minute maintenance loop in `cmd/api`. It atomically interrupts any `running` turn past `COALESCE(run_deadline_at + 5 minutes, updated_at + 20 minutes)`, revokes its secret leases, cancels pending secret requests, publishes an `idle` conversation event, and re-enqueues any queued turn behind it.
2. **Chat/thread/group force-stop:** Add `POST /conversations/{conversationID}/turns/{turnID}/force-stop` and `POST /groups/{groupID}/turns/{turnID}/force-stop` with the same conversation permissions as normal stop (DM owner or non-viewer group member). Under `LockBotQueue`, the endpoint atomically marks the `running` turn `interrupted` (`engine.interrupted`), revokes active secret leases, cancels pending secret requests, records an audit event, emits an `Interrupt` control signal in case a local worker is still alive, publishes `idle`, and re-enqueues the next queued turn.
3. **Bot-wide runtime force-stop:** Expose `runningTurn` on `GET /bots/{botID}/runtime` and add `POST /bots/{botID}/runtime/force-stop` gated by `requireManageBot` (`owner`, `admin`, or bot creator), surfaced in `RunnerControl` in the bot workspace header and bot settings.

## Consequences

- Orphaned turns recover automatically within ~1 minute after their deadline + 5-minute grace period even when no further messages are sent, without breaking multi-replica deployments.
- Users can escalate a hung **Stopping…** button to **Force stop** directly in DMs, threads, and groups, and bot managers can clear a stuck turn from the bot header or settings at any time.
- Because `FinishRunningBotTurn` checks `status = 'running'`, a late-exiting worker cannot overwrite the force-interrupted turn status.
