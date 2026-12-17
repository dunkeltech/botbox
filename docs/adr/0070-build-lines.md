<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0070. Build lines with enforced quality gates

- **Date:** 2026-12-17
- **Status:** Accepted
- **Builds on:** [ADR-0015](0015-group-chat-orchestration.md), [ADR-0047](0047-protected-branch-push-gate.md), [ADR-0049](0049-human-member-roles-and-handoffs.md), and [ADR-0069](0069-role-templates.md)

## Context

Teams want bots to turn an issue into a reviewed merge request without a person
who starts every step. Today all work is chat. Mentions and answer policies decide
which bot is next, and "the tests are green" is only a sentence in a message.
Nothing records which issue a bot works on, which checks passed, or for which
commit.

ADR-0049 rejected task cards because they overlap with the issue trackers teams
already use. That still holds: the issue stays in the Git host.

## Options Considered

### Option A: The lead bot runs the workflow by prompt

- **Pros:** No new state. Mentions already start turns.
- **Cons:** The model decides whether a step is done. It can skip a check, and a
  long chat makes it forget one. AGENTS.md §7 requires that infrastructure enforces
  risky actions.

### Option B: Put the workflow into the CI system of the Git host

- **Pros:** CI already runs checks and knows the commit.
- **Cons:** CI does not know bots, their computers, budgets or chats. The workflow
  file is in the repository, so a bot could change its own gates.

### Option C: A state machine in bot.Box, the issue and CI stay in the Git host

- **Pros:** bot.Box decides the next step from facts it reads itself. Bots, budgets,
  approvals and the chat are already here.
- **Cons:** New state, and an adapter for each Git host.

## Decision

We use Option C.

**Build line and run.** A build line is the reusable setup: repository, bots with
their roles, steps and gates. A run takes one issue through it. A run copies the
definition when it starts, so a later edit never changes the rules of work in
progress. The definition is in the bot.Box database and not in the repository.

**Roles.** A step names a role and not a bot. The next free bot with the role takes
the step, so several issues can run in parallel. A bot has one role in a line.
References use `bot_id`. Role texts come from role templates (ADR-0069).

**Gates.** bot.Box evaluates gates. A chat message never passes one.

| Gate | Decided by |
| --- | --- |
| `criteria_complete` | bot.Box, from the structured step result |
| `merge_request_open`, `diff_size`, `protected_paths` | Git host API |
| `ci_jobs`, `coverage` | CI results in the Git host |
| `bot_review`, `criteria_evidence` | A bot with a role that did no earlier step |
| `human_approval` | A person with write access, with a button |

- Results belong to one commit. A new push makes them invalid.
- A failed gate sends the reason to the configured step and uses one attempt. After
  the last attempt the run stops and asks a person.
- An unreachable Git host is neither passed nor failed. bot.Box tries again and uses
  no attempt.

**Validation.** An invalid workflow cannot be saved. A step can only go back to
itself or an earlier bot step. Gates that read a merge request need
`merge_request_open` in the same or an earlier step. A review role cannot be the
role of an earlier step.

**Merge.** bot.Box merges, not a bot. The merge step is the last one and always has
`human_approval`.

**Chat.** Each line has one group chat with all its bots and the chosen people. It
is an ordinary group, so access, mentions and approvals work as before. The person
who creates the line is always a member, so bots can always ask somebody. The group
asks before pushes to protected branches. The chat cannot be deleted while its line
exists, and the bots of the line cannot be removed from it. Deleting a line keeps
the chat and the bots.

We discussed one chat for each issue. It separates the work better but needs many
chats and hides what the team does as a whole.

**Permissions.** Everyone in the workspace can read build lines. Owners, admins and
members create them. Owners and admins change every line, members the ones they
created. Bots work without a person in a line and spend their budget, so the caller
must be allowed to manage every bot that they add.

**Creation.** The API accepts existing bots. The wizard creates new bots with the bot
API first. This keeps provider, model and endpoint checks in one place. If the last
request fails, the new bots stay and can be used again.

## Delivery

1. Build lines: definition, validation, chat, permissions and API. This change.
2. Runs: state machine, one CLI session and turn limit for each run, questions to
   people, GitLab adapter with polling, gate evaluation. Merge calls of bots over
   REST and GraphQL are blocked in the egress proxy before the merge step works.
3. The wizard, the run view and the overview from the design canvas.
4. The lead bot splits one step for several bots. GitHub and Gitea adapters.

## Consequences

- Runs do not exist yet. Until stage 2 a build line is a saved setup with a chat.
- One CLI session per bot and conversation is not enough for a chat that covers
  several issues. Stage 2 needs a session for each run. The turn limit and loop
  guard of the group must count for each run as well.
- A deleted bot leaves its line. A role without bots makes the line not ready, and
  runs cannot start.
- Polling is slower than webhooks but works when the Git host cannot reach bot.Box.
  Webhooks can be added later as a wake-up signal.
