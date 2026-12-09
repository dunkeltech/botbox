<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0062. Summarize older group messages with the bot's CLI and a summary model

- **Date:** 2026-12-09
- **Status:** Accepted
- **Supersedes:** the summary part of [ADR-0015](0015-group-chat-orchestration.md)
- **Extends:** [ADR-0061](0061-delta-group-briefs.md)

## Context

A bot that starts a fresh CLI session in a group gets the full group brief:
the last 50 messages and `conversations.summary`, which is the copied text of
older messages, cut to their last 8 KiB ([ADR-0015](0015-group-chat-orchestration.md)).
Most of the 48 KiB brief then holds old messages verbatim, and anything
before the copied 8 KiB is lost. ADR-0015 planned to replace the copy with a
model summary. Fresh sessions happen on a bot's first turn in a group, after
a session reset ([ADR-0052](0052-reset-bot-session-per-conversation.md)) or a
runner change. Resumed sessions get only unseen messages
([ADR-0061](0061-delta-group-briefs.md)).

People want to choose the summary model per bot, for example Claude Haiku for
a bot that runs Claude Opus, and its reasoning effort. Every model call should
come from the bot's computer through the bot's own CLI, as for its turns.

## Options

1. **The proxy pipeline inside the API process.** It reuses credential
   injection, guardrails and metering in memory, but adds a second path to
   the providers next to the egress worker. It needs protocol code per
   provider and cannot use credentials that live only in the sandbox, such as
   agy's Google sign-in. A first draft of this ADR chose it.
2. **Direct provider clients in the API.** The same second path, plus its own
   guardrail and metering code.
3. **A one-shot run of the bot's CLI in its computer.** Every model call
   leaves through the bot's egress worker with the bot's credential,
   guardrails, budgets and every authentication the CLI supports. Not every
   CLI can turn its tools off.

### Whose summary

A group-wide summary would need one model setting per group. A summary per
bot and group follows the per-bot setting and can keep what matters to that
bot's role.

## Decision

Option 3, one summary per bot and group.

- `bots.summary_model` and `bots.summary_effort` (`low`, `medium`, `high` or
  unset for the CLI's default). No summary model keeps the copied summary.
  The model must belong to the bot's provider, because the run uses the bot's
  credential, and is validated like `llm_model`. Changing the provider
  without a new summary model turns summaries off. Bot managers change the
  setting ([permission matrix](../overview.md#workspace-permissions)).
  `google-acp` has no effort setting and workspace endpoints advertise no
  reasoning support ([ADR-0059](0059-openai-compatible-llm-endpoints.md)), so
  both accept only the default.
- `RunCLIRequest.summary` selects a summary run. The agent resumes and saves
  no session, installs and uses no MCP servers, and turns tools off where the
  CLI allows it:
  - Claude Code: `--tools ""`, `--strict-mcp-config`, `--no-session-persistence`,
    `--system-prompt`, `--effort`.
  - Pi: `--no-tools`, `--no-mcp`, `--no-extensions`, `--no-session`,
    `--system-prompt`, `--thinking`.
  - Codex has no option that removes its tools. It runs without the approval
    and sandbox bypass, with a read-only sandbox, `mcp_servers={}`, an
    ephemeral session and `model_reasoning_effort`.
  - agy has no tool switch either. It runs without
    `--dangerously-skip-permissions`, so a headless run approves no tool call,
    with slash commands disabled and `--effort`.
  - agy over ACP gets no computer-tool session, so it offers no MCP tools and
    approves no tool call.
  Codex and agy receive the instructions in front of the prompt, because they
  have no system prompt option. The prompt also tells the model not to use
  tools and marks the chat messages as data.
- The agent acknowledges a summary run with a first frame before it starts the
  CLI. An older agent would run the request as a normal turn with tools, so
  the driver stops a run without the acknowledgement and the bot keeps the
  copied summary until its sandbox image is rebuilt.
- While the summary runs, the API stores the summary model on the running
  turn (`bot_turns.summary_model`) and clears it afterwards, also after a
  failure. Admission meters requests for that model with
  `purpose = 'summary'` on the turn, so group budgets count them, admits it
  where the provider route pins the bot's model (OpenRouter, endpoints), and
  stores no context profile ([ADR-0060](0060-context-usage-analysis.md)). Only
  the API sets the column, so the sandbox cannot widen the pin by itself.
  Other processes in the computer could use the summary model during that
  short window; their requests still count toward the same turn.
- The worker screens the group budget before it builds the brief. Only a full
  brief with more than 20 messages uses the summary: it keeps the last 20
  messages verbatim and replaces everything older with
  `bot_conversation_summaries.summary` (at most 8 KiB). When older messages
  are newer than the stored summary, the worker first updates it in one run:
  previous summary plus the new older messages, newest first within 40 KiB so
  the prompt fits the agent's 64 KiB limit, within two minutes. The summary
  survives a session reset.
- Any failure (stale agent, missing price, budget, guardrail block, provider
  error, timeout, empty answer) keeps the 50-message window and the copied
  summary. A stale model summary is never used, because messages between it
  and the window would be missing. The log carries only a fixed reason and
  IDs, never chat text.

## Consequences

- A fresh session starts with a compact brief instead of 50 verbatim
  messages, and history older than the window is summarized instead of cut.
- All model calls, summaries included, leave through the bot's egress worker.
  Every provider and authentication a bot can use for turns also works for
  summaries.
- Codex and agy summaries run with tools present but without permission to
  use them freely. Claude Code and Pi summaries have no tools.
- A fresh session waits for one extra CLI run when older messages are new.
  Resumed sessions never start a summary run. The computer must be running,
  which every turn needs anyway.
- Summaries cost tokens on the bot's provider and count toward bot, workspace
  and group budgets. A summary model without a price under an active limit
  falls back to the copied summary.
- Summaries are model output derived from group messages that the bot's group
  can read. They pass output guardrails before they are stored.
- The sandbox image must be rebuilt for the new agent. Until then, summary
  runs stop at the missing acknowledgement.
- An automatic session rollover at a context threshold can reuse the stored
  summary later.
