<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0052. Reset a bot's CLI session within one conversation

- **Date:** 2026-12-03
- **Status:** Accepted
- **Extends:** [ADR-0015](0015-group-chat-orchestration.md) and [ADR-0050](0050-guardrail-findings-in-turn-traces.md)

## Context

A CLI runner can replay a tool result from a previous turn on every
request. If that result contains a credential, the guardrail can block
each new request in the same conversation. A computer restart leaves
the saved resume identifier in place.

## Options

- Retrying or restarting the computer reuses the saved CLI session.
- Editing runner session files would depend on provider-specific
  storage formats and might damage the session. A bot-wide reset would
  also discard working sessions in other chats.
- Removing the resume identifier for one bot and conversation lets the
  normal runner start a new session.

## Decision

Expose a manual reset to people who can manage the bot and access the
conversation. In a group the bot must also be a member. The operation
deletes only the saved CLI session reference for that workspace, bot,
and conversation, and records the reset in the workspace audit log.
The operation takes the bot queue lock in the worker's lock order. A
running turn or a turn waiting for a secret blocks the reset. A queued
turn can start after it and use the fresh session.

## Consequences

The chat transcript, queued turns, and computer files are retained. The
next turn uses the normal chat context and starts without the runner's
older session context. Existing runner files remain on the computer.
The guardrail continues to evaluate the new request. The operation
does not retry the last turn or start one automatically.
