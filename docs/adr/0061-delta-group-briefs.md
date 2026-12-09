<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0061. Send resumed CLI sessions only unseen group messages

- **Date:** 2026-12-09
- **Status:** Accepted
- **Extends:** [ADR-0015](0015-group-chat-orchestration.md),
  [ADR-0021](0021-broadcast-mentions-and-global-bot-roles.md) and
  [ADR-0026](0026-bounded-group-context-and-visible-turn-failures.md)

## Context

Every group turn sends a group brief of up to 48 KiB to the bot's CLI: the
group header, the copied summary and the last 50 messages. The CLI resumes its
saved session and keeps every earlier prompt. After N turns the session holds
about N copies of the same messages, plus the bot's own replies, which are
already in the session as assistant output. The context usage view
([ADR-0060](0060-context-usage-analysis.md)) showed group bots whose context
was mostly user messages from the group chat. This costs input tokens on every
request and makes the CLI compact earlier.

## Options

1. Keep the full brief. Simple, but the duplication grows with every turn.
2. Start a fresh CLI session for every group turn. This drops the bot's own
   tool history and work between turns.
3. Remember which messages the saved session received, and send only newer
   messages from other members while the session is resumed.

## Decision

Option 3.

- `bot_sessions.brief_position` stores the highest group message position the
  saved session received. Zero means the next turn sends the full brief.
- The worker reads the cursor only for main-chat group turns whose saved
  session belongs to the bot's current runner. Threads always start a fresh
  session and keep their own context ([ADR-0054](0054-message-threads.md)).
- With a cursor, the brief keeps the header (identity, goal, rules, roster,
  open input requests) and the handoff guidance. Both are small, can change
  between turns and must survive the CLI's own compaction. The message block
  is labelled "New messages since your last turn" and holds only messages
  after the cursor, without the responding bot's own messages. The copied
  summary is left out. The 50-message window and the byte budget still apply;
  if they drop new messages, the brief carries the omission marker.
- The runner saves the brief's highest position with the session id the CLI
  reports. If a delta brief was sent but the CLI reports another session, the
  resume failed. The cursor is then reset to zero, so the next turn sends the
  full brief.
- A session reset ([ADR-0052](0052-reset-bot-session-per-conversation.md))
  deletes the saved session and its cursor.

## Consequences

- Each group message enters a resumed CLI session once. Prompt growth per turn
  drops from up to 48 KiB to the new messages plus the header.
- Sessions saved before this change have cursor zero and receive one more full
  brief.
- A message that falls out of a delta brief because of the window or byte
  budget is not sent again in that session. The marker tells the bot that
  context was shortened.
- If the saved session disappears while a turn runs, that turn sends a delta
  to a fresh session. The next turn recovers with a full brief.
