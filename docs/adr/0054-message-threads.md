<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0054. Keep threads within their parent conversation

- **Date:** 2026-12-04
- **Status:** Accepted
- **Extends:** [ADR-0015](0015-group-chat-orchestration.md) and [ADR-0052](0052-reset-bot-session-per-conversation.md)

## Context

People need to follow up on a message without interrupting the main chat.
When a bot authored the message, it must receive and answer each human
reply in the same thread.

## Options

- A separate conversation per thread would duplicate membership and require
  access to be revoked in each copy when group membership changes.
- A parent reference on messages lets conversations keep ownership of access,
  budgets, and scheduling while providing an independent timeline.

## Decision

Store the parent message ID on every reply. A composite foreign key limits the
reference to the same conversation and workspace. A top-level text message
identifies its thread. Reading and posting use the existing conversation
permissions.

A human reply in a thread on a group bot's message queues one turn for its
author while that bot remains in the group. In a bot direct message, the
conversation bot receives human replies on any text parent. Thread replies
from bots do not queue another turn. Each bot turn uses the parent and a
bounded window of replies to the same thread, with a fresh CLI session to
keep the saved conversation session separate.

## Consequences

The main transcript and group's bot-to-bot turn counter are unaffected by
thread replies. Turns use the existing per-bot queue, cancellation and budget
checks. Conversation-level approval and budget notices can still appear in
the main chat so the people who can act on them can find them.
