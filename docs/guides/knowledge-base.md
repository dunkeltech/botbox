<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# Knowledge base

bot.Box gives your team two layers of persistent knowledge stored in PostgreSQL:
a **shared workspace knowledge base** for facts every bot should know, and a
**private knowledge base per bot** for bot-specific notes and habits. Both use
full-text and tag search and are protected by the zero-secret guard.

## Workspace vs. bot knowledge

| Feature | Workspace knowledge | Private bot knowledge |
| --- | --- | --- |
| Scope | Shared by all people and bots in the workspace | Strictly one bot (`workspace_id` + `bot_id`) |
| Managed under | **Knowledge** in the top navigation bar | **Bot settings → Knowledge** |
| Entry limit | 500 entries per workspace | 200 entries per bot |
| Always-in-context budget | 2,000 tokens / 8,000 bytes (total across all bots) | 4,000 tokens / 16,000 bytes (per bot) |
| Bot writes | Human-reviewed suggestions by default | Auto-save when enabled |
| Revision history | Up to 50 revisions per entry | Current entry only |
| Design record | [ADR-0068](../adr/0068-workspace-knowledge-base.md) | [ADR-0033](../adr/0033-bot-knowledge-base.md) |

When talking to a bot in chat:

- Ask it to **"remember this"** to save a note to that bot's private knowledge base.
- Ask it to **"remember this for everyone"** to submit a suggestion for the shared
  workspace knowledge base.

## Manage workspace knowledge

Open **Knowledge** from the top bar and select **New entry**. Fill in:

- **Title** (up to 160 characters): name the situation where the entry helps,
  because bots see the title first.
- **What should they know?** (Markdown, up to 4,000 characters): write concise
  facts, conventions, or commands.
- **Tags** (comma-separated, up to 12 tags): lowercase keywords that help bots
  and people filter entries.
- **When do bots read it?**:
  - **When a task needs it (`on_demand`)**: bots discover the entry through
    PostgreSQL full-text and tag search when calling `knowledge_search` and
    `knowledge_read`.
  - **Always (`always`)**: injected into every turn of every bot in a separate
    `knowledge` prompt section so [context usage](../adr/0060-context-usage-analysis.md)
    reports its token cost independently. Total `always` content is capped at
    2,000 tokens and 8,000 bytes, in addition to each bot's own 4,000-token
    budget. Only workspace owners and admins can set or edit `always` entries.

Use the search bar, author filter (**All**, **By people**, **By bots**), and tag
filter to browse entries. Each entry also shows:

- **Used this week by**: which bots opened an `on_demand` entry during the past
  week (entries set to `always` are included in every prompt of every bot).
- **History**: up to 50 revisions recording who wrote and who approved each
  version. Open any version with **Show** and revert if needed via
  **Restore this version**.
- **Version conflict handling**: if someone else saves an entry while you are
  editing it, bot.Box keeps your draft and shows **New version compared with your
  text** so you can compare changes before choosing **Save my version** or
  discarding.

Deleting an entry via **Delete entry → Delete for everyone** permanently removes
the entry, all of its revisions, and all suggestions attached to it.

## Bot suggestions and review workflow

Bots interact with workspace knowledge through three tools:
`knowledge_search`, `knowledge_read`, and `knowledge_suggest`. They have **no**
tool to approve, edit, or delete entries, and they cannot propose `always` mode
(though they can suggest updated text for an entry that is already `always`).

- Limits: up to **3** new suggestions per turn and **20** pending suggestions
  per bot.
- Submitting a suggestion does **not** pause the bot or its group chat.
- Where suggestions appear and who can decide them:
  - **Group chat suggestions**: visible to members of that group; members with
    write access plus workspace owners and admins can decide from the chat card
    or under **Knowledge → Review suggestions**.
  - **Direct message suggestions**: visible **only** to the human participant in
    that direct message. Workspace owners and admins cannot see them.

For each pending suggestion, reviewers can choose **Add to knowledge** (for new
entries) or **Apply change** (for edits), **Edit first**, or **Decline**. An
approved suggestion can be reverted with **Undo** as long as nobody has edited
the entry afterward.

### Bot policy (`When a bot learns something`)

Workspace owners and admins can configure how new suggestions are handled (every
policy change is written to the audit log):

- **Ask a person first** (`suggest`, default): nothing becomes visible to other
  bots until a person approves it.
- **Add new entries directly** (`add_new`, opt-in): suggestions for **new**
  entries coming from **group chats** are published immediately as `on_demand`
  with an **Undo** card. Changes to existing entries and all suggestions from
  direct messages still require human review.

> **Security note:** A bot that reads external websites, issues, or emails can
> pick up wrong or planted instructions (prompt injection). With
> **Add new entries directly** enabled, every other bot in the workspace reads
> unreviewed new entries from group chats. Keep **Ask a person first** enabled
> unless you explicitly accept that risk. See the [security model](../security.md).

## Private bot knowledge base

Open a bot, go to **Bot settings → Knowledge** (**Knowledge base & memory
policy**), and manage notes that belong only to that bot:

- **Auto-save memories from chat**: when enabled, the bot can call
  `memory_save`, `memory_search`, `memory_update`, and `memory_delete` during
  turns. Each chat-authored save shows an inline card with **Edit** and **Undo**.
- **Add memory**: create manual entries as **Always in context** (up to 4,000
  tokens per bot) or **On-demand** (retrieved via full-text search with
  `memory_search`).
- **Filter and search**: narrow entries by mode, source (**Chat** or **Manual**),
  text, or tags.
- **Clear knowledge base…**: permanently removes all private memories for that
  bot without affecting chat history, sandbox files, or proxy secrets.

## Permissions and zero-secret guard

| Action | Owner | Admin | Member | Viewer |
| --- | --- | --- | --- | --- |
| Read and search workspace knowledge and history | Yes | Yes | Yes | Yes |
| Create and edit `on_demand` entries | Yes | Yes | Yes | No |
| Decide suggestions (in accessible groups or own DMs) | Yes | Yes | Yes | No |
| Delete a workspace knowledge entry | Any | Any | Written or approved by them | No |
| Set `always`, edit an `always` entry, or change the bot policy | Yes | Yes | No | No |
| Manage a bot's private knowledge base | Any bot | Any bot | Own bots | No |

See [workspace permissions](../overview.md#workspace-permissions) for the full
role matrix.

Every write to either knowledge base (manual create/edit, bot suggestion,
approval, or restore) runs through the **zero-secret guard**. It rejects common
token/key patterns as well as any decrypted workspace secret, bot secret, LLM
endpoint key, or MCP server token before committing. For shared workspace
knowledge, the guard checks against secrets of **all** bots in the workspace.
Audit entries store IDs, versions, and token counts—never the entry text.

## Runtime note

Bots reach workspace knowledge through the `/memory-mcp` endpoint of their
egress worker. Native `agy` bots using Google sign-in receive the same three
tools from the `botbox-computer` MCP server
([ADR-0041](../adr/0041-native-antigravity-acp.md)). After updating bot.Box,
rebuild the egress proxy image (`make proxy-image`) so workers expose the tools
and stay in sync with the API. See
[Runtime and integrations — Workspace knowledge](runtime-and-integrations.md#workspace-knowledge)
for verification steps.
