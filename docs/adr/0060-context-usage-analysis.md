<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0060. Show a bot's context usage from proxy request profiles

- **Date:** 2026-12-09
- **Status:** Accepted

## Context

People want to see how large a bot's context is in a group or private chat,
and what fills it: system prompt, tool schemas, history, tool results,
screenshots or reasoning. That answers questions like "why is this group so
expensive?" or "when will the CLI compact?".

bot.Box does not build the context. Every engine is a CLI in the sandbox
(Claude Code, Codex, agy, Pi). The CLI owns its system prompt, built-in tools,
MCP schemas, session history and compaction. bot.Box sends one prompt per
turn (`cliTurnPrompt`, at most 64 KiB). For groups that prompt repeats a brief
of up to 48 KiB ([ADR-0026](0026-bounded-group-context-and-visible-turn-failures.md)),
and the CLI keeps every copy in its resumed session.

Every model request passes the egress worker's LLM proxy
([ADR-0009](0009-metered-sandbox-proxy.md)). The proxy reads each body for
guardrails ([ADR-0035](0035-llm-proxy-guardrails.md)), and admission stores
the provider-reported tokens per request. Prompt text must not leave that
boundary: it can contain values a guardrail redacts, and
[ADR-0050](0050-guardrail-findings-in-turn-traces.md) deliberately keeps it
out of traces.

## Options Considered

### Option A — Read the CLI session files through the sandbox agent

- **Pros:** Shows the history exactly as the CLI stores it.
- **Cons:** Every CLI has its own format and location, and the files change
  with each release. Content would leave the sandbox as text. A running bot's
  computer must be up. The files do not show what a request really sent after
  compaction.

### Option B — Store the prompt text of each turn or request

- **Pros:** Users could read exactly what the model saw.
- **Cons:** Stores conversation content before guardrail redaction, up to
  8 MiB per request. Violates the rule that secrets and protected values never
  reach logs or responses. The proxy has no provenance to tie fields to chat
  messages.

### Option C — Profile each request's structure in the proxy

- **Pros:** Works the same for every CLI and protocol. Measures what the
  provider actually received. Small and free of content.
- **Cons:** Token splits are estimates. Context the provider stores
  (`previous_response_id`, `cachedContent`) is invisible.

## Decision

Option C, plus the sizes of the sections bot.Box adds to each turn.

- `internal/contextprofile` parses Anthropic Messages, OpenAI Chat Completions
  and Responses, Gemini `generateContent` and Cloud Code bodies. It returns
  byte sizes per category (system, tool definitions, user and assistant
  messages, tool calls, tool results, reasoning, images and files, other),
  message and tool counts, the 64 largest tool definitions and up to 20 tool
  result totals. Tool names must match `^[A-Za-z0-9_.:\-]{1,128}$`; other
  names, JSON keys and all text are dropped. Image tokens come from the
  decoded image header and each provider's published formula. A body it
  cannot parse yields `unknown` with its size only.
- The proxy profiles the body after guardrail redaction and plan rewriting,
  right before admission, on the main, Vertex and native Cloud Code routes.
  Token counting calls are not profiled. Admission stores the profile next to
  the request's usage record, but only for chat turns. The insert is
  best-effort, runs after the usage record exists, logs only the SQLSTATE,
  and never blocks or fails the model request.
- Usage records gain `cache_write_tokens` for Anthropic cache creation. The
  input total still includes cache reads and writes.
- `cliTurnPrompt` is built from named parts whose sizes add up to the prompt.
  The bytes the CLI receives are unchanged (golden test). Each turn stores the
  sizes in `bot_turns.prompt_sections`, with whether the CLI resumed its
  session.
- `GET …/conversations/{id}/bots/{botId}/context-usage` returns the last 100
  profiled requests of the main chat or one thread, and one selected request.
  Without a choice it selects the newest request of the latest turn that
  carried tools, skipping CLI side calls such as title generation. Category
  tokens are byte estimates scaled so they add up to the reported prompt
  size. Without reported usage the response marks them as estimates. The
  context window comes from the endpoint bot's setting or a model prefix
  table, and is absent when unknown.
- Access follows conversation read access: the DM participant, or a member
  of the group that also contains the bot. Other callers get `404`.
- The Team inspector gets a `Tokens` tab and a header button; the bot
  workspace opens the same panel in a sheet.

## Consequences

- People can see the prompt size, how close it is to the window, the cache
  split, the largest tools and tool results, and what bot.Box adds per turn,
  for every engine, without any prompt text being stored.
- The breakdown is an estimate. It is exact only in its total, and only when
  the provider reported usage. Provider-stored context appears in the total
  but not in the breakdown; the response flags it.
- The context window table needs updates when model families change.
- Each admitted request adds one row of a few kilobytes. Rows follow the
  usage record and the turn, so deleting a chat or bot removes them.
- Requests made before this change have no profile and do not appear.
