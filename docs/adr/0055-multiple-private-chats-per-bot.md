<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0055. Give each private bot chat its own conversation

- **Date:** 2026-12-07
- **Status:** Accepted
- **Extends:** [ADR-0008](0008-private-dms-durable-turns-and-budgets.md) and [ADR-0052](0052-reset-bot-session-per-conversation.md)

## Context

A person may work on several topics with the same bot. Each topic needs an
independent transcript and runner history, with optional instructions that
can change over time. Existing Team direct messages must retain their IDs,
messages, and runner sessions.

## Options

- Resetting the existing runner session gives the next turn a fresh state,
  but leaves a single conversation to return to.
- Using message threads ties each topic to a parent message and uses the
  thread runner lifecycle from [ADR-0054](0054-message-threads.md).
- Creating a private conversation per chat reuses conversation-level
  authorization, history, events, and runner sessions.

## Decision

Use a separate private conversation for each chat. A partial unique index
maintains exactly one default conversation per user and bot once opened.
The migration marks existing direct messages as default. The existing DM
endpoint and Team view continue to open that default conversation.

List, create, and update chat metadata under the bot's UUID. Scope requests
by workspace, bot, and calling user. The worker reads instructions for
the claimed turn's conversation. The CLI prompt identifies the current
instructions on every turn, including after a change or an explicit clear,
so the current instructions supersede earlier ones in the resumed session.

## Consequences

Different chats have separate transcripts, runner sessions, and drafts.
Drafts stay in the open workspace page while the user switches chats or
layouts. The bot's global role, knowledge base, computer, budgets, and
queue are bot-wide. Existing sandbox and approval policies continue to
apply before any action runs.
