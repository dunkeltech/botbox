<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0069. Role templates for bots

- **Date:** 2026-12-17
- **Status:** Accepted

## Context

Every bot has a free-text role (`bots.description`). It is part of each prompt,
and other bots and people in a group see it. Teams run several bots with the same
job, so they copy the role text from bot to bot. When the job changes, they must
edit every copy, and the copies drift apart.

We want role texts that a workspace writes once and gives to many bots. Bots with
the same job still differ in small things, such as the modules they own.

## Options Considered

### Option A: Copy the template text into the bot once

- **Pros:** Very little code. No bot changes without an edit of that bot.
- **Cons:** It saves the typing but not the maintenance. The copies still drift
  apart.

### Option B: Link the bot and join the template on every read

- **Pros:** The text exists once, so it can never be out of date.
- **Cons:** Prompts, group rosters, context summaries and the API read
  `bots.description` in different queries. Each of them must join and compose the
  text. One that forgets it gives the bot an empty or wrong role, and no error
  shows it.

### Option C: Link the bot and store the complete role in the bot

The bot has `role_template_id` and `role_addition`. `description` holds the
template plus the addition. A template change rewrites its bots in the same
transaction.

- **Pros:** Every reader stays as it is. One transaction keeps the bots correct.
- **Cons:** The text is stored more than once. All role writes must go through the
  same code and lock.

## Decision

We use Option C.

- **Addition:** A bot can add its own text after the template. Template and
  addition together are limited to 4,000 characters, like a role before. A
  template change that would exceed the limit for one bot is rejected as a whole.
- **Detaching:** The API rejects a new `description` for a linked bot unless
  `clearRoleTemplate` is set. Otherwise an older client that sends all fields back
  would detach the bot by accident.
- **Deleting a template** never changes how a bot works. Its bots keep the complete
  text as their own role.
- **Assigning** replaces a bot's own role text. The UI warns about it first. An
  addition stays when a bot moves from one template to another.
- **Permissions:** Owners and admins write templates, because a change also reaches
  bots of other people. Members assign templates to their own bots. Everyone in
  the workspace can read them.
- **Parallel changes:** Role writes of a workspace take one advisory lock before
  any bot row lock. Templates have a version, so a save based on an old text fails
  with a conflict.
- **Secrets:** Templates and additions pass the zero-secret guard of
  [ADR-0068](0068-workspace-knowledge-base.md), because a template reaches the
  prompts of many bots. Audit entries hold IDs and versions, never the text.

## Consequences

- One edit changes many bots. The editor names them before saving.
- A template has no history. An overwritten text is lost, as with a bot role.
- Code that writes `bots.description` must also handle `role_template_id` and
  `role_addition`.
- Roles still grant no permissions. The proxy, budgets and approvals enforce those.
