<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# bot.Box technical overview

bot.Box runs AI agents in isolated Linux desktops. People interact with bots
through direct messages, group chats, and a browser-based desktop viewer. See
the [README](../README.md) for installation and development setup.

## How bot.Box runs

- Caddy serves the Next.js app, the Go API, and WebSockets on the same origin.
  The API manages workspaces, bot turns, and Docker containers.
- PostgreSQL stores application state. NATS JetStream queues bot turns and NATS
  carries live updates. Each bot runs one turn at a time across its conversations.
  Different bots can run concurrently. See [ADR-0008](adr/0008-private-dms-durable-turns-and-budgets.md)
  and [ADR-0025](adr/0025-parallel-bot-turns-and-activity.md).
- A sandbox runs the bot's desktop and agent CLI. Its Go agent provides desktop,
  file, and command access. A Docker volume keeps the bot's home directory across
  restarts. See [ADR-0002](adr/0002-desktop-streaming.md) and
  [ADR-0013](adr/0013-localhost-agent-port.md).
- The API holds the Docker socket. Each bot uses an isolated bridge for its
  sandbox and relay. A trusted egress worker applies network rules and adds
  credentials to matching requests. The sandbox has no direct internet route
  or provider credentials. See [ADR-0038](adr/0038-split-egress-and-chromium-isolation.md)
  and the [security invariants](../AGENTS.md#7-security-invariants-never-break-these).

On an empty database the API requires a one-time secret to create the first
owner and workspace. Compose generates the secret in a named volume. In devenv,
the API prints a generated secret once unless `BOTBOX_SETUP_SECRET` is set. The
API keeps only the secret's digest for verification. After setup, the setup
endpoints return `404`.

The sandbox image includes devenv and Nix. In a project with a `devenv.nix`,
bots can run `devenv shell -- <command>` from their terminal. Package and input
downloads are subject to the bot's egress policy. See
[ADR-0053](adr/0053-devenv-in-bot-sandboxes.md).

## Workspace permissions

Roles apply within a single workspace. This table covers common operations.

| Action | Owner | Admin | Member | Viewer |
| --- | --- | --- | --- | --- |
| Read workspace details, list bots, and view a bot desktop | Yes | Yes | Yes | Yes |
| Inspect bot sandbox files and Git diffs (`working_tree`, `branch`, and accessible `turn` snapshots) | Yes | Yes | Yes | Yes |
| Read a group chat | In own groups | In own groups | In own groups | In own groups |
| View a bot's context usage in a chat | Own DMs / own groups | Own DMs / own groups | Own DMs / own groups | Own groups |
| Create bots or groups, send chat messages, and attach images | Yes | Yes | Yes | No |
| Add people or bots to an existing group chat | Own groups | Own groups | Own groups | No |
| Stop or force-stop a running turn in an accessible chat or thread | Own DMs / own groups | Own DMs / own groups | Own DMs / own groups | No |
| Manage bots, pause/resume, force-stop runtime turns, and manage credentials | Any bot | Any bot | Own bots | No |
| Reset a bot's CLI session in an accessible chat | Any bot in the chat | Any bot in the chat | Own bots in the chat | No |
| Manage workspace secrets, budgets, GitLab and Gitea instances, MCP servers, LLM endpoints and AI gateways, and guardrails | Yes | Yes | No | No |
| Create, change, and delete role templates | Yes | Yes | No | No |
| Assign a role template to a bot | Any bot | Any bot | Own bots | No |
| Read build lines | Yes | Yes | Yes | Yes |
| Create, change and delete build lines | Any line | Any line | Own lines, with own bots | No |
| Connect the access token of a build line | Yes | Yes | No | No |
| Start, cancel and resume build runs | Any line | Any line | Own lines | No |
| Answer questions and approve gates of a build run | Yes | Yes | In the line's chat | No |
| Manage inter-sandbox HTTP grants and decide sandbox access requests | Yes | Yes | No | No |
| Read and search workspace knowledge | Yes | Yes | Yes | Yes |
| Write workspace knowledge and decide suggestions from bots | Yes | Yes | `on_demand` entries | No |
| Delete a workspace knowledge entry | Any | Any | Written or approved by them | No |
| Set `always` on an entry, change an `always` entry, and change the bot policy | Yes | Yes | No | No |
| View workspace audit logs | Yes | Yes | No | No |
| Reconcile unresolved usage (subscription or metered) | Yes | Yes | No | No |
| Manage members and invitations | All roles | Member and viewer roles | No | No |
| Set or edit human member role descriptions | Any member | Member, viewer, and self | Self | No |
| Change workspace settings or delete the workspace | Yes | No | No | No |

- Everyone in a workspace can see its LLM endpoints, without their API keys.
  Owners, admins, and members can list an endpoint's models to configure a
  bot. Endpoints may point at private addresses, so only owners and admins
  register them. See [ADR-0059](adr/0059-openai-compatible-llm-endpoints.md).
- An LLM endpoint can also be a company AI gateway. Claude Code, Codex, and
  agy bots with a Gemini API key can route through it; the egress proxy adds
  the gateway token, and the CLI keeps its usual proxy route. A bound bot
  never falls back to vendor credentials. Only owners and admins can store
  gateway tokens or allow Claude subscriptions through a gateway, which then
  receives the subscription token. Bot managers choose the gateway for their
  bots. See [ADR-0064](adr/0064-ai-gateways-with-token-authentication.md).
- All people and bots of a workspace share its knowledge base. Bots can search
  it, read it and suggest entries or changes. Other bots see a suggestion only
  after a person has approved it. A suggestion from a group chat can be decided
  by its members with write access and by workspace owners and admins. A
  suggestion from a direct message is visible only to the person in that chat.
  Owners and admins can let bots add new entries from group chats without a
  review. Each bot also keeps its own private knowledge base. See
  [ADR-0068](adr/0068-workspace-knowledge-base.md).
- Bot managers can set a token for each authenticated MCP server under the
  bot's MCP proxy settings. The bot uses its own token when set and inherits the
  workspace token when the override is cleared.
- Owners and admins write role templates under **Workspace settings → Role
  templates**. Everyone in the workspace can read them. A bot with a template
  follows its changes from the next turn and can add its own text. See
  [ADR-0069](adr/0069-role-templates.md).
- A build line describes how bots turn an issue into a merge request: the
  repository on GitLab, GitHub or Gitea, the bots with their roles, the steps
  and the quality gates. Every line has a group chat. Owners and admins change
  all lines, members the ones they created, and only with bots they manage.
  bot.Box reads checks and merges with a workspace secret that only owners and
  admins connect; bots never get it, and the egress proxy refuses merge calls
  of bots in a line. A run takes one issue through the line. bot.Box starts
  each step, checks the gates for the current commit and merges after a person
  approves. A chat message never passes a gate. The lead bot can split a step
  into parts that several bots build in parallel. A line can pick up open issues
  with a chosen label by itself. Questions and approvals of a run are visible to
  the people of the chat and to owners and admins. See
  [ADR-0070](adr/0070-build-lines.md).
- People can describe their role and responsibilities under **Workspace
  settings → Members & access**. Bots in that person's group chats see the
  description and can hand a task to them with an `@mention`. See
  [ADR-0049](adr/0049-human-member-roles-and-handoffs.md).
- Sending a message still requires access to the conversation. Direct messages
  are private to their human participant. Owner, admin, and member roles can
  open additional private chats with the same bot from its workspace. Each chat
  has its own transcript, runner session, and optional instructions. The bot's
  computer, knowledge base, and turn queue are shared across its chats.
  Group chat reads require group membership. Persisted per-turn Git change
  snapshots (`scope=turn`) inherit the same conversation read access, while
  live repository diffs (`working_tree`, `branch`) follow workspace read
  permissions. See [ADR-0056](adr/0056-in-chat-git-changes-and-diff-viewer.md).
- A bot's context usage in a chat follows the chat's read access, and the bot
  must belong to the chat. It shows token totals, an estimated breakdown and
  tool names, never prompt text. See
  [ADR-0060](adr/0060-context-usage-analysis.md).
- Threads inherit the conversation's read and post permissions. Group members
  can discuss a human message among themselves. A thread on a bot's group
  message sends each human reply to that bot while it is a member. In a bot
  direct message, the bot participates in threads on either participant's messages.
- Direct messages, group chats, and threads support up to 4 image attachments
  per message (`image/png`, `image/jpeg`, `image/webp`, `image/gif`, max 5 MiB
  each), including image-only messages. Members with write access can upload
  drafts, delete their own unattached drafts (unattached drafts expire after
  24 hours), and send them in messages; workspace viewers can only read
  attachments already bound to accessible messages. Bots inspect incoming and
  handed-off images natively across all runners and can attach workspace images
  back to their reply via `attach_chat_image`. See
  [ADR-0065](adr/0065-chat-image-attachments.md).
- A CLI session reset takes effect on the bot's next turn in that chat. It
  preserves visible messages and is unavailable while that bot is running or
  waiting for a secret there. A resumed group session receives only group
  messages it has not seen; after a reset the bot gets the full group brief
  again. See [ADR-0061](adr/0061-delta-group-briefs.md).
- Bot managers choose the reasoning effort of a bot's turns next to its model.
  Without a choice the CLI's default applies. Google sign-in and workspace LLM
  endpoints offer no effort. See
  [ADR-0072](adr/0072-effort-for-bot-turns.md).
- Bot managers can set a summary model and effort for a bot. A fresh group
  session then gets a model summary of older messages instead of copied text.
  The bot's own CLI writes the summary in its computer, without tools where
  the CLI allows it, and the run counts toward the bot's and the group's
  budgets. See [ADR-0062](adr/0062-model-summaries-of-older-group-messages.md).
- Group members with write access can add people and bots of the workspace to
  the group later, up to 50 members. New members can read the whole history;
  older messages do not count as unread for them. Each addition is written to
  the audit log. See [ADR-0071](adr/0071-add-group-members-later.md).
- Deleting a bot removes its direct messages and group memberships. Group
  conversations retain the bot's posts. A group whose lead was deleted can
  continue without a lead.
- A group member with write access can decide a group approval, and a
  direct-message participant with write access can decide their direct-message
  approvals. Workspace owners and admins can also decide group approvals and
  workspace budget approvals.
- A budgeted model request without confirmed usage blocks monetary budgets
  until an owner or admin reconciles it. A request cut off mid-stream, for
  example by a stopped turn, is instead charged from a conservative estimate
  and blocks nothing. It stays listed for owners and admins to confirm or
  correct. See [ADR-0063](adr/0063-estimate-interrupted-proxy-usage.md).
- A workspace must keep at least one owner. Deleting a workspace also requires
  the caller to belong to another workspace and the workspace to have no active
  bot work or credential sessions.
- Protected routes return `401` when authentication is missing. Access to a
  workspace the caller does not belong to returns `404`. Routes use `403` when
  the caller can access the resource but lacks permission for an action.

See the [role rules](../backend/internal/workspaces/rbac.go), the
[OpenAPI specification](../backend/api/openapi.yaml), and
[ADR-0037](adr/0037-session-and-infrastructure-authorization.md) for details.

## Where to find details

- The [ADRs](adr/) record architecture decisions and the reasons behind them.
- The [database migrations](../backend/db/migrations/) define the schema.
- The [agent protocol](../backend/proto/agent/v1/agent.proto) defines the gRPC API.
- The [design guide](../design/STYLEGUIDE.md) defines UI and accessibility rules.
- The [runtime and integrations guide](guides/runtime-and-integrations.md) covers
  provider setup, GitLab access, and runtime checks.
- The [knowledge base guide](guides/knowledge-base.md) explains shared
  workspace knowledge, human-reviewed bot suggestions, and private bot memory.
- The [build lines guide](guides/build-lines.md) covers automated
  issue-to-merge-request build pipelines, quality gates, and role templates.
- [GitHub issues](https://github.com/dunkeltech/botbox/issues) track planned work.
  The [1.0 milestone](https://github.com/dunkeltech/botbox/milestone/1) collects
  what a production release needs, including
  [Kubernetes support and a Helm chart](https://github.com/dunkeltech/botbox/issues/1)
  and a [supported production Docker deployment](https://github.com/dunkeltech/botbox/issues/2).
