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

**Splitting.** A bot step can let the lead bot of the line split it. The lead names
1 to 6 parts, at most one for each bot of the role, with `assign_subtasks`. Each part
goes to a free bot of the role and gets its own branch; the parts run in parallel.
A part may end once without a result before the step fails. When all parts are done,
the lead merges the branches into one merge request, and the gates of the step check
that merge request. A review or merge step cannot be split, because it judges one
change.

**Automatic pickup.** A line can name one label. Every five minutes bot.Box lists
the open issues with this label and queues a run for each one that never had a run
in this line, at most 10 per check. An issue whose run failed or was cancelled does
not come back by itself; a person starts it again. bot.Box checks the labels in the
answer again, because GitLab reads `Any` and `None` as wildcards and Gitea ignores
labels it does not know and then returns every issue. Whoever can set labels on the
Git host can start runs, so the option is off by default, and the budget, the time
limit and the number of parallel runs of the line still apply. Polling needs no
public webhook endpoint and no webhook secret; the price is a delay of some minutes.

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

**Providers.** Bots of every provider can work in a line. Most command line tools
reach the build tools through the egress worker. Native ACP bots (`google-acp`)
have no route to it, so their session with the work computer carries the same
tools (ADR-0041). The session accepts a build tool call only for its own turn. The
wizard offers every existing bot, but creates new bots only for providers that need
no more settings.

The API and the egress image must know the same tools. An ACP turn fails while the
image is older than the API, so both are deployed together.

## Delivery

1. Build lines: definition, validation, chat, permissions and API.
2. Runs: state machine, one CLI session for each run and bot, questions to
   people, Git host adapters with polling, gate evaluation. Run steps do not
   count toward the group turn limit, and mentions in their replies queue no
   bot; the attempts of each step bound a run instead. The egress proxy refuses
   merge calls of bots in a line over REST and GraphQL.
3. The wizard, the run view, the overview and the chat cards from the design
   canvas. The chats of lines get their own section in the team sidebar.
4. The lead bot splits one step for several bots. Adapters for GitLab, GitHub and
   registered Gitea instances. Private Gitea hosts are not supported, because
   bot.Box reaches Git hosts only on public addresses, as for GitLab (ADR-0019).
5. Automatic pickup of issues by label.

## Consequences

- A run step gets the run context in its prompt instead of the group brief, and
  a separate CLI session per run and bot. Two issues in one chat never share a
  session.
- bot.Box holds a token that can merge. Only owners and admins connect it, it
  is a workspace secret, and it never reaches a sandbox, a prompt or a log.
- Coverage is a GitLab feature. Lines on GitHub and Gitea cannot use that gate.
- A deleted bot leaves its line. A role without bots makes the line not ready, and
  runs cannot start.
- Polling is slower than webhooks but works when the Git host cannot reach bot.Box.
  Webhooks can be added later as a wake-up signal.
