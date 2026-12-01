<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0048. A budget stop ends the CLI turn in the worker

- **Date:** 2026-12-01
- **Status:** Accepted
- **Extends:** [ADR-0008](0008-private-dms-durable-turns-and-budgets.md) and [ADR-0009](0009-metered-sandbox-proxy.md)

## Context

The LLM proxy checks the budgets before every model request (ADR-0009). At
a budget stop it creates the `raise_budget` approval and answers
`429 budget_exceeded`. The worker maps `llmproxy.ErrBudgetExceeded` to the
turn status `budget_exceeded`, and the chat then says "Budget exhausted. An
administrator must raise the limit."

For CLI turns that path was never reached. The proxy runs in its own
process, so the worker only saw the CLI fail. On the screencast instance a
Claude Code bot hit its daily cap 30 seconds into a turn. Claude Code
retried the 429 for about three minutes. The turn then ended as `failed` /
`engine.provider_failed`, and the chat showed Claude Code's own text "API
Error: Server is temporarily limiting requests (not your usage limit)".

We ran the pinned CLIs offline against a fake proxy
(`images/sandbox/tests/budget_stop_contract.py`):

| Response | Claude Code 2.1.323 | Codex 0.170.0 |
| --- | --- | --- |
| 429 (today) | 10 retries, about 3 min, only `system/api_retry` records meanwhile | exits after 1 request, no reply item |
| 429 + `x-should-retry: false` | exits after 1 request, prints "not your usage limit" | not tested (exits anyway) |
| 402 | exits after 1 request, prints the proxy message | 5 retries, about 7 s |
| 403 | exits, prints "Failed to authenticate" | not tested |

## Options Considered

### Option A — Change the proxy response so the clients do not retry

- **Pros:** No new state. The CLI ends by itself.
- **Cons:** No single status works for both CLIs: Codex retries a 402, and
  Claude Code calls a non-retried 429 "not your usage limit" and a 403 an
  authentication failure. A per-provider status ties the proxy to the retry
  rules of each CLI version. The CLI's error text still becomes the bot's
  reply. The worker still cannot tell a budget stop from a provider failure.

### Option B — The worker ends the turn at a budget stop

- **Pros:** Works the same for Claude Code, Codex, Pi and agy, whatever
  their retry rules. The turn status comes from the proxy's decision, not from
  CLI text. Claude Code is stopped while it retries, before it prints its
  misleading text. The proxy response stays unchanged.
- **Cons:** A new column and a database write on a denied request. The CLI
  keeps retrying for up to one poll interval.

### Option C — Signal the worker over NATS

- **Pros:** No polling delay.
- **Cons:** A missed message loses the stop. The worker already polls the
  durable stop request every 500 ms.

## Decision

Use option B.

- `bot_turns.budget_stopped` is a new flag. When the proxy's admission
  denies a model request with `ErrBudgetExceeded` while the bot has a
  running turn, it sets the flag on that turn. The update is scoped by
  `workspace_id` and runs under the spend lock. If it fails, the request is
  still denied with the same 429.
- The worker's turn watcher reads `stop_requested` and `budget_stopped`
  every 500 ms. On `budget_stopped` it cancels the run, so the agent kills
  the CLI's process group.
- After the run, a failed or cancelled turn whose flag is set ends as
  `budget_exceeded` / `budget_exceeded`. This also covers a CLI such as Codex
  that exits on the 429 before the next poll. A run that completed keeps its
  reply and its `completed` status. A human stop request still wins and
  ends the turn as `interrupted`.
- The proxy keeps answering `429 budget_exceeded` without `x-should-retry`
  or `Retry-After`. Its message is now "budget exhausted" on every route,
  so a CLI that gives up first prints an accurate reason. The body names no
  amount, turn, approval or credential.
- `budget_stop_contract.py` runs in `make test-sandbox-cli` and
  `make test-sandbox-codex`. It fails when a CLI update stops retrying the
  429 silently (Claude) or starts replying after it (Codex). Its `--print`
  output is the engine fixture for these streams.

## Consequences

- At a budget stop the turn ends within about a second, with the chat's
  budget message and the bot's partial reply. The `raise_budget` approval
  is created as before.
- The bot's session is cut in the middle of a model request, as with a
  human stop. The next turn resumes the saved CLI session.
- Desktop CLI use without a chat turn is not affected. Desktop use during
  a chat turn shares the budget, so its denial also ends that turn.
- A request can also be denied because its reserved maximum cost does not
  fit in the remaining budget. That ends the turn as well, but no
  `raise_budget` approval is created until recorded spend reaches the limit.
  This was already the case before and remains follow-up work.
