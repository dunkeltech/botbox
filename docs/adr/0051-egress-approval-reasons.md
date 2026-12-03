<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0051. Let bots explain pending egress approvals

- **Date:** 2026-12-03
- **Status:** Accepted
- **Extends:** [ADR-0015](0015-group-chat-orchestration.md) and [ADR-0017](0017-egress-blocklist-triage-and-enforcement.md)

## Context

The egress proxy knows which host was blocked. The bot knows what task
requires access. Approvers need both details to decide in a DM or group.

## Options

- A proxy header could carry the reason, but a CONNECT request rarely has
  task context and arbitrary shell or browser tools cannot set that header
  consistently.
- A bot could open an approval before attempting access. This would let it
  create cards for arbitrary hosts without an observed policy decision.
- A bot can explain an existing card after a proxy denial through the
  authenticated team MCP service.

## Decision

Expose `explain_egress_request` with an exact DNS hostname and a required
reason of at most 300 characters. The tool records the first explanation
for a pending `new_host` card linked to the active bot and triggering
message. It validates the reason and rejects recognizable credentials.
The reason is stored independently of the payload used to deduplicate
proxy denials.

## Consequences

The chat and Approvals inbox show the bot's explanation or indicate that
the bot has not supplied one. Automatic proxy cards remain actionable
even if the bot cannot respond. Existing decision permissions and allow
and block rules continue to govern access. The first reason is stable
while an approver reviews the request.
