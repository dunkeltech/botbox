<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# Build lines

A **build line** is a reusable build pipeline in bot.Box that turns an issue
into a reviewed merge request or pull request—with enforced quality gates that
bot.Box checks itself. See [ADR-0070](../adr/0070-build-lines.md) for the
architecture decision and [ADR-0069](../adr/0069-role-templates.md) for
reusable role templates.

## How build lines work

- **Build line vs. build run:** A build line defines the repository, team roles,
  bots, ordered steps, quality gates, limits, and a dedicated group chat. A
  **build run** takes one issue through the line. When a run starts, it copies
  the line definition so later edits only affect new runs.
- **Stored in the database:** Build line definitions live in bot.Box, not in
  the Git repository, so a bot cannot edit or weaken its own gates.
- **Isolated sessions:** Each bot gets a separate CLI session per run, so two
  issues processed in the same build line chat never share session context.
- **Infrastructure-enforced merges:** bot.Box evaluates every gate and performs
  the merge itself using a workspace access token that never enters a bot
  sandbox. The egress proxy blocks bots in a build line from calling Git host
  merge endpoints directly. A chat message never passes a gate.

## Before you start

1. **Git host:** Connect one of the supported hosts:
   - **GitLab** (`gitlab.com` or a registered public
     [self-hosted GitLab](runtime-and-integrations.md#self-hosted-gitlab-access)
     instance)
   - **GitHub** (`github.com`)
   - **Gitea** (a registered public
     [self-hosted Gitea](runtime-and-integrations.md#self-hosted-gitea-access)
     instance; private Gitea hosts are not supported because bot.Box reaches
     Git hosts only on public addresses)
2. **Access token:** A workspace owner or admin must connect a workspace secret
   as the line's access token. bot.Box uses it to read issues, merge requests,
   and CI checks, and to merge after human approval.
3. **Priced models:** Under **Workspace settings → Budgets & model prices**,
   make sure at least one model has prices configured if you plan to create new
   bots inside the wizard.
4. **Role templates (optional):** Under **Workspace settings → Role templates**
   ([ADR-0069](../adr/0069-role-templates.md)), owners and admins can write role
   instructions once and reuse them across multiple bots (up to 4,000 characters
   including each bot's optional addition). Editing a template updates all
   linked bots from their next turn; deleting a template lets linked bots keep
   the full text as their own role.

## Create a build line

Open **Builds** in the top navigation bar and select **New build line**. Nothing
is created until you finish the last step of the four-step wizard.

### 1. Basics

- **Name** (up to 80 characters), **Git host**, and **Repository**
  (`group/project`).
- **Access token**: choose a workspace secret for the Git host (owners and
  admins only; bots never receive it).
- **Start from**:
  - **Feature**: Plan → Build → Review → Merge.
  - **Bug fix**: Reproduce → Fix → Review → Merge.
  - **Blank**: one step, no gates.
- **Limits for every issue**:
  - **Budget in USD**: pauses the run and asks you when reached.
  - **Time limit in hours**: pauses the run when reached (time spent waiting for
    a person does not count).
  - **Issues at the same time**: maximum parallel runs; additional issues wait
    in line.

### 2. Team

- Define up to **10 roles** (for example *Lead*, *Developer*, *Reviewer*). Each
  bot can hold at most one role in a line.
- Assign **existing bots** or create **new bots** (optionally linked to a **Role
  template** and using the chosen **Model for new bots**).
- Choose the **Lead** role: its first bot responds in the chat when nobody is
  mentioned and splits parallel steps.
- Choose **People in the group chat**. The creator always joins so bots always
  have someone to ask.

### 3. Steps and gates

- Configure up to **12 ordered steps** running from top to bottom. Bot steps are
  assigned to a role; the optional final **bot.Box merges** step has no role and
  merges the change once all gates pass.
- For each bot step, write **Instructions** (up to 4,000 characters), add
  **Quality gates**, and configure **If a gate fails**:
  - **Go back to**: the current step or an earlier bot step (runs can never jump
    forward over a gate).
  - **Attempts, then ask a person**: between 1 and 10 attempts.
- **Parallel work (`Lead splits the work`)**: on any non-review, non-merge bot
  step, enable splitting so the lead bot can break the step into **1 to 6 parts**
  (`assign_subtasks`, at most one per bot of that role). Free bots build each
  part in parallel on its own branch, and the lead merges the branches into one
  merge request before bot.Box evaluates the step's gates.

### 4. Issue and start

- Optionally enter an initial **Issue number** to queue the first run right
  away.
- **Pick up new issues automatically** (off by default): enter a single Git host
  **Label**. Every five minutes, bot.Box polls open issues with that exact label
  and queues up to **10** new runs per check for issues that have never had a
  run in this line. Failed or cancelled issues are **not** re-queued
  automatically.

> **Security note:** Anyone who can apply the configured label on the Git host
> can trigger runs in the build line. Keep automatic pickup off unless you trust
> label permissions on the repository; budget, time, and concurrency limits
> still apply.

## Quality gates reference

Every gate below is evaluated by bot.Box or the named checker before the run can
advance to the next step.

| Gate | UI label | Checked by | Rules |
| --- | --- | --- | --- |
| `criteria_complete` | Acceptance criteria and test plan are filled in | bot.Box | Reported by the bot with its step result. |
| `merge_request_open` | Merge request is open | Git host | Must not be a draft and must have no merge conflicts. |
| `ci_jobs` | CI jobs are green | CI | Checks named jobs (up to 20) on the latest commit. |
| `coverage` | Test coverage reaches a minimum | CI | Minimum coverage 1–100%. **GitLab only.** |
| `diff_size` | The change stays small | Git host | Maximum added + removed lines (1–100,000). |
| `protected_paths` | Protected files are unchanged | Git host | Up to 20 relative glob patterns (e.g. `deploy/**`, `.gitlab-ci.yml`). |
| `bot_review` | Another bot approves the current commit | Bot | Must use a role that performed no earlier step. |
| `criteria_evidence` | Every acceptance criterion has evidence | Bot | Requires `criteria_complete` in an earlier step and a fresh review role. |
| `human_approval` | A person approves | Person | Valid for the current commit SHA only. |

Key validation and evaluation rules:

- **Commit-bound results:** Gate results and approvals apply to a single commit
  SHA. Pushing a new commit invalidates earlier checks and approvals.
- **Prerequisite gates:** `ci_jobs`, `coverage`, `diff_size`, `protected_paths`,
  `bot_review`, and `criteria_evidence` require `merge_request_open` in the same
  or an earlier step.
- **Independent review:** A role that acted in an earlier step cannot run
  `bot_review` or `criteria_evidence`, so no bot can approve its own change.
- **Safe merges:** A `bot.Box merges` step must be the last step, cannot be
  split, and always requires both `merge_request_open` and `human_approval`.
- **Transient Git host outages:** If the Git host is unreachable, gates are
  neither passed nor failed and no attempt is consumed; bot.Box retries
  automatically.

## Run, supervise, and resume issues

- **Start runs manually:** From **Builds**, click **Add issue** to search open
  issues and queue a run.
- **Group chat:** Each build line gets a group chat in a dedicated section of
  the **Team** sidebar. Protected-branch push approvals are turned on
  ([ADR-0047](../adr/0047-protected-branch-push-gate.md)). Run steps do not
  count toward the group's bot-to-bot turn limit; per-step attempts bound the
  run instead. The chat cannot be deleted while its line exists, and deleting a
  line keeps its chat and bots.
- **Questions and approvals:** Requests appear as interactive cards in the chat
  and in the run view (**Open the run**). Answer questions in-place, or choose
  **Approve** / **Reject** (with feedback sent back to the target step via
  **Send back**).
- **Pause reasons (`Needs a person`) and recovery actions:**

| Wait reason | Meaning | Action |
| --- | --- | --- |
| `question` | A bot asked the people in the chat a question | Submit an answer and continue |
| `approval` | Waiting for human approval on the current commit | **Approve** or **Send back** |
| `attempts` | A step reached its retry limit after failed gates | Inspect the reasons, then **Try again** or **Cancel run** |
| `budget` | The run reached its USD budget | **Raise budget** or **Remove the limit**, then **Continue** |
| `time` | The run hit its working time limit | **Give more time** or **Cancel run** |
| `turn_failed` | A bot could not finish its step | Check the bot's computer and credentials, then **Start the step again** |
| `no_bot` | No free bot with a running computer for the role | Start a bot's computer; the run resumes automatically |
| `git_host` | bot.Box cannot read the repository | Have an owner or admin check the access token, then **Try again** |

## Permissions and troubleshooting

| Action | Owner | Admin | Member | Viewer |
| --- | --- | --- | --- | --- |
| Read build lines and runs | Yes | Yes | Yes | Yes |
| Create, change, and delete build lines | Any line | Any line | Own lines, with own bots | No |
| Connect the access token of a build line | Yes | Yes | No | No |
| Start, cancel, and resume build runs | Any line | Any line | Own lines | No |
| Answer questions and approve gates of a build run | Yes | Yes | In the line's chat | No |

See [workspace permissions](../overview.md#workspace-permissions) for the full
role matrix.

| What you see | What to check |
| --- | --- |
| **Not ready: a role has no bot or the line has no lead.** | A bot was deleted or removed from a role. Edit the line to assign a bot to every role and pick a lead. |
| **Not ready: an owner or admin must connect an access token.** | Have a workspace owner or admin connect a workspace secret for the repository's Git host in the line settings. |
| **No free bot with a running computer** | Start the computer of an idle bot assigned to the waiting role; the run picks up automatically. |
| Native `agy` ACP bots fail in a build line | Rebuild `make proxy-image` and restart affected workers so the API and egress proxy expose the same build tools ([ADR-0041](../adr/0041-native-antigravity-acp.md)). |
