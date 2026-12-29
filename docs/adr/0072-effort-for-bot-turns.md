<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0072. Let bot managers set the effort of bot turns

- **Date:** 2026-12-29
- **Status:** Accepted
- **Extends:** [ADR-0062](0062-model-summaries-of-older-group-messages.md)

## Context

People choose a model for each bot, but its reasoning effort was always the
default of the CLI. Only summary runs had an effort setting. The same model can
suit a quick helper and a careful reviewer if the effort differs, and the effort
changes the speed and the cost of every turn.

## Options

1. Put the effort into the model name. OpenRouter variants and prices use the
   model ID as key, so this breaks metering and the exact-model check.
2. Offer the levels per model. Neither the price list nor the endpoints report
   which levels a model supports, so bot.Box would have to maintain that list.
3. One setting per bot with the levels that every CLI in the image takes.

## Decision

Option 3.

- `bots.llm_effort` holds `low`, `medium`, `high`, `xhigh` or `max`. NULL, which
  the API calls `default`, passes no option to the CLI. Existing bots keep that.
- The agent passes it as `--effort` (Claude Code and agy), `--thinking` (Pi) or
  `model_reasoning_effort` (Codex), for new and resumed sessions.
- `google-acp` has no effort setting and workspace endpoints advertise no
  reasoning support, so both accept only `default`, as for summaries.
- Changing the provider resets the effort unless the request names a new one.
  Changing the model keeps it.
- Summaries keep their own effort with three levels.
- An agent from an older sandbox image refuses an effort for normal turns. The
  turn then fails with `engine.sandbox_outdated`, which names the fix. Running
  it with the default effort would hide that the setting has no effect.

## Consequences

- A model may not support a level. Some CLIs lower the level, others pass on the
  provider's error and the turn fails. The form says that support differs.
- Higher levels use more tokens. Budgets and metering count them as before.
- The sandbox image must be rebuilt before an effort can be used. Bots with the
  default effort work with the old image.
