<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0068. Workspace knowledge base with reviewed bot suggestions

- **Date:** 2026-12-17
- **Status:** Accepted
- **Extends:** [ADR-0033](0033-bot-knowledge-base.md)

## Context

Each bot has a private knowledge base (`bot_memories`, ADR-0033). What one bot
learns stays with that bot. People have to repeat the same fact for every bot,
and there is no place where they can write down something for all of them.

We need one knowledge base per workspace. People write and edit entries there,
and bots share what they learn. This creates three risks that the private
knowledge base does not have:

- **Injected text spreads.** A bot reads websites, issues and mail. If it stores
  planted text in a shared place, every other bot reads it as trusted context.
- **Private chats leak.** Direct messages are private to one person
  ([ADR-0008](0008-private-dms-durable-turns-and-budgets.md)). A shared entry
  that a bot writes from a direct message shows its content to the workspace.
- **Secrets travel further.** A value that only one bot may use would reach the
  prompt of every bot.

## Options Considered

### Option A: Give `bot_memories` a workspace scope

Make `bot_id` nullable and treat a row without a bot as shared.

- **Pros:** One table, one set of tools, least new code.
- **Cons:** Every existing query filters by `bot_id`. One missed filter would
  show private entries to other bots. Versions and reviews would apply to only
  some of the rows.

### Option B: Markdown files in a Git repository or shared volume

- **Pros:** History and diffs come for free. Bots know how to edit files.
- **Cons:** A shared volume breaks sandbox isolation. A repository needs
  credentials for each bot. The secret guard, roles and audit log would run
  outside the control plane.

### Option C: Separate tables, bots write directly

- **Pros:** Knowledge spreads without human work.
- **Cons:** One bot that was tricked by a website changes what all bots do.
  People notice only after the fact.

### Option D: Separate tables, bots suggest and a person approves

- **Pros:** A person sees every text before it reaches another bot. Reviews also
  keep the entries short and free of duplicates.
- **Cons:** Someone has to review. Suggestions that nobody reviews help nobody.

For the review itself we considered the existing `approvals` table. An approval
belongs to a blocked action: it can pause a group, and the decision resumes the
bot. A suggestion blocks nothing, has a diff and can be edited before it is
accepted. Sharing the table would add exceptions to every approval path.

## Decision

Use Option D. The private knowledge base of each bot stays as it is.

### 1. Storage

PostgreSQL stays the only store, with the same full-text and tag search as
ADR-0033. Every table has `workspace_id`, and every query filters by it.

| Table | Content |
|---|---|
| `knowledge_entries` | Title, text, tags, mode (`always` or `on_demand`), `version`, author |
| `knowledge_revisions` | Full copy of each version, who wrote it and who approved it |
| `knowledge_suggestions` | Proposed text, reason, source chat and turn, target entry and its version, status |
| `knowledge_reads` | One row for each entry that a bot opened in a turn |

`workspaces.knowledge_bot_policy` is `suggest` (default) or `add_new`.

| Limit | Value |
|---|---|
| Entries per workspace | 500 |
| Title, text, tags | 160 characters, 4,000 characters, 12 tags (as in ADR-0033) |
| `always` entries in total | 2,000 tokens and 8,000 bytes, in addition to the bot's own 4,000 tokens |
| Revisions kept per entry | 50 |
| New suggestions per turn | 3 |
| Pending suggestions per bot | 20 |

The `always` limit is lower than the private one because its cost applies to
every turn of every bot.

### 2. Bots search, read and suggest

Bots get three tools:

- `knowledge_search` returns IDs, titles, tags and short extracts.
- `knowledge_read` returns one entry with its version and records the read.
- `knowledge_suggest` proposes a new entry, or a change to the version the bot
  has read. It requires a reason.

There is no tool to approve, edit or delete. The limit therefore holds even if a
prompt tells the bot to ignore it.

The tools are served by the existing `/memory-mcp` endpoint of the egress
worker. Each sandbox already has this endpoint in its CLI configuration, so the
feature needs no new sandbox image. Workspace, bot and turn come from the pinned
worker identity, as for the memory tools. A call works only while its turn is
running and the bot is neither paused nor under human control.

agy bots with Google sign-in cannot reach that endpoint. Their only MCP server is
the bridge to the work computer ([ADR-0041](0041-native-antigravity-acp.md)), so
it offers the same three tools. The API runs them for the turn that owns the
session. The egress worker refuses model calls to tools it does not know, which
ends the turn. The API and the proxy image therefore carry a version of the tool
list, and the API does not start this runner with an older image.

A bot cannot suggest `always`. It can suggest new text for an entry that already
is `always`.

The same pending suggestion from the same bot and chat is stored once. A
suggestion does not pause the bot or its group.

### 3. Who sees and decides a suggestion

Pending suggestions follow the chat they come from, like approvals do today:

- **Group chat:** members of the group can see it. Those with write access can
  decide, and so can workspace owners and admins.
- **Direct message:** only the person in that chat can see and decide it. Owners
  and admins of the workspace do not see it.

Anyone else gets `404`. Other bots cannot find a pending or declined suggestion.
Group briefs contain only `text` and `progress` messages, so the new card kind
does not reach other bots through the transcript either.

The reviewer can change the text before approving. An approval names the entry
version that the reviewer saw. If the entry has changed since, the API returns
`409` and the reviewer sees a new diff. Undo puts the suggestion back to pending.
It works as long as nobody has edited the entry after the approval.

### 4. Direct adding is opt-in

With `add_new`, a suggestion for a **new** entry from a **group chat** is
published at once, as `on_demand`, with a card that offers Undo. Changes to
existing entries and everything from direct messages still need a person. Only
owners and admins can change the policy, and the change is in the audit log.

### 5. Roles

| Action | Owner | Admin | Member | Viewer |
|---|---|---|---|---|
| Read and search entries and their history | Yes | Yes | Yes | Yes |
| Create and edit `on_demand` entries | Yes | Yes | Yes | No |
| Decide suggestions (see section 3) | Yes | Yes | Yes | No |
| Set `always`, or change an entry that is `always` | Yes | Yes | No | No |
| Delete an entry | Any | Any | Written or approved by them | No |
| Change the bot policy | Yes | Yes | No | No |

Members may manage only their own bots. An `always` entry works like an
instruction to every bot in the workspace, so it needs an owner or admin. This
also applies when the change arrives as a suggestion.

### 6. Secrets

Every write runs the zero-secret guard of ADR-0033: creating, editing,
suggesting, approving and restoring. For shared entries the guard compares the
text with the stored secrets of **all** bots in the workspace, because every bot
would read it. Today the guard does not check LLM endpoint keys and MCP tokens
that are set for a single bot. We add both, for private entries too.

Deleting an entry also deletes its revisions and suggestions. This is the way to
remove a value that the guard did not recognise. Audit entries hold IDs, versions
and token counts, never the text.

### 7. Prompt

`always` entries form their own prompt section, `knowledge`, so context usage
([ADR-0060](0060-context-usage-analysis.md)) shows their cost separately. The
section says that entries are background information and do not override the
bot's instructions, ask-before rules or approvals. The wording only helps the
model. The proxy, budgets and approvals enforce the limits.

The guidance separates the two stores: "remember this" goes to the private
knowledge base, "remember this for everyone" becomes a suggestion.

### 8. Authors

Entries and revisions keep the ID of the bot that wrote them after the bot is
deleted, as group messages do ([ADR-0044](0044-bot-deletion-and-chat-history.md)).
The UI then shows "Deleted bot". Bots are always referenced by ID.

## Consequences

- People write a fact once, and every bot can use it from its next turn.
- A tricked bot can still suggest bad text, but a person has to approve it
  before it spreads. Reviewers can make mistakes, so revisions and Undo matter.
- With `add_new`, a group chat accepts unreviewed bot text. This is a risk the
  workspace chooses. The settings text must say so.
- Suggestions from a direct message wait for one person. If that person ignores
  them, nobody else can help.
- Each `always` token is paid on every turn of every bot. The Knowledge page
  shows the used budget.
- The guard decrypts more secrets on each write. Writes are rare, so we accept
  this. If decryption fails for a value, the guard checks the remaining ones, as
  it does today.
- Egress workers must run the new image before bots see the tools. The driver now
  replaces a worker whose image is outdated when the computer or the API starts.
- agy bots on the native ACP path need the API and the egress proxy image from
  the same release. With an older image, their turns fail until it is rebuilt.
- Not part of this decision: file attachments, folders, semantic search and
  sharing between workspaces.
