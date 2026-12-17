<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# Plan: workspace knowledge base

Implements [ADR-0068](../adr/0068-workspace-knowledge-base.md). The screens are
in [`design/README.md`](../../design/README.md#workspace-knowledge). Delete this
file when the last step is merged; the ADR and the overview stay.

Each step is one commit or more, has its own tests, and leaves `make lint test`
green. Steps 1 to 4 have no effect that users or bots can see. Bots get the tools
in step 5, after the review rules are in place.

| Step | Result | Needs |
|---|---|---|
| 1 | Secret guard covers all stored secrets | – |
| 2 | Tables and queries | – |
| 3 | `internal/knowledge` service | 1, 2 |
| 4 | HTTP API and roles | 3 |
| 5 | Bot tools and prompt section | 3 |
| 6 | Cards and "Read" links in the chat API | 4, 5 |
| 7 | Knowledge page | 4 |
| 8 | Suggestions page and chat cards | 6, 7 |
| 9 | End-to-end test, documentation, rollout | all |

Steps 5 and 7 can run in parallel.

## Step 1: Close the gaps in the secret guard

`fix(secrets): check endpoint keys and bot mcp tokens in memory guard`

Today `collectStoredSecrets` in `backend/internal/memory/guard.go` reads bot
secrets, workspace secrets and MCP server tokens. It misses LLM endpoint keys
and MCP tokens that are set for a single bot. This is a bug for private entries
too, so it is fixed first and on its own.

- Add both sources to `collectStoredSecrets`.
- Add a variant that collects the secrets of every bot in a workspace.

**Tests:** start with a failing test for each missing source. Then: a secret of
bot B in a shared text is rejected, a secret from another workspace is not
reported, and the error never contains the matched value.

## Step 2: Schema and queries

`feat(api): add workspace knowledge tables and queries`

- `backend/db/migrations/00059_workspace_knowledge.sql` (use the next free number
  at merge time):
  - `knowledge_entries`, `knowledge_revisions`, `knowledge_suggestions` and
    `knowledge_reads`, each with composite foreign keys on `workspace_id`
  - `workspaces.knowledge_bot_policy`, default `suggest`
  - message kind `knowledge_suggestion` in `messages_kind_check`
  - full-text and tag indexes as in `00029_bot_knowledge_base.sql`
  - a partial unique index for identical pending suggestions of one bot
- `backend/db/queries/knowledge.sql`, then `make gen`.
- Bot author IDs have no foreign key, so they survive the bot (ADR-0044). Check
  the bot when the ID is written. Suggestions are deleted with their bot or chat.

**Tests:** migration on a populated database, constraints for lengths, mode and
status, deletion of an entry, a bot, a chat and a workspace.

## Step 3: Knowledge service

`feat(api): add workspace knowledge service with reviewed suggestions`

New package `backend/internal/knowledge`. It reuses validation, tag
normalisation, token estimates and the guard from `internal/memory`.

- `List`, `Get`, `Create`, `Update`, `Delete`, `Restore`, `SetPolicy`
- `Suggest`, `ListSuggestions`, `Approve`, `Decline`, `Undo`
- One advisory lock per workspace for all writes, so that the entry limit and the
  `always` budget hold under concurrent writes.
- `Update` and `Approve` take the version that the caller saw.
- Each change writes an audit entry without the text.

**Tests:**

- limits at and above the maximum: entries, tokens, suggestions per turn and per
  bot, revisions
- two approvals at once, approval of an outdated version, approval of a deleted
  entry, a second decision, Undo after a later edit
- a secret is rejected in each write path, including Approve with edited text and
  Restore
- `add_new`: group chat publishes; direct message, changed entry and `always` do
  not
- database error and cancelled context leave no partial write

## Step 4: HTTP API and roles

`feat(api): add workspace knowledge endpoints`

All paths are below `/api/workspaces/{workspaceID}/knowledge`:

| Method and path | Purpose |
|---|---|
| `GET /` and `POST /` | Search with filters, create |
| `GET`, `PATCH`, `DELETE /{entryID}` | Read with history and recent readers, edit, delete |
| `POST /{entryID}/restore` | Make an older version current |
| `PUT /policy` | Change the bot policy |
| `GET /suggestions` | List suggestions the caller may see |
| `POST /suggestions/{suggestionID}/approve`, `/decline`, `/undo` | Decide, or take the decision back |

- Extend `backend/api/openapi.yaml` first, then `make gen`.
- Add `ActionWriteKnowledge` and `ActionManageKnowledge` to
  `internal/workspaces/rbac.go`. `always`, the policy and deleting entries of
  others need the second one.
- Error codes: `knowledge.not_found`, `knowledge.version_conflict`,
  `knowledge.secret_rejected`, `knowledge.always_budget_exceeded`,
  `knowledge.limit_reached`, `knowledge.already_decided`.
- Load the membership again inside the decision transaction, as
  `handleDecideApproval` does.
- Add the role table from the ADR to `docs/overview.md`.

**Tests:** each route with no login (401), every role (403 where the table says
No) and another workspace (404). Add the new path parameters to
`multitenancy_integration_test.go`. Suggestions from a direct message return 404
for owners and admins who are not in it. Suggestions from a group return 404 for
members outside the group. Also: wrong types, unknown fields, oversized bodies.

## Step 5: Bot tools and prompt section

`feat(agent): let bots search, read and suggest workspace knowledge`

- `knowledge_search`, `knowledge_read` and `knowledge_suggest` in
  `internal/knowledge/tools.go`.
- Serve them next to the memory tools in `internal/mcpproxy/memory.go`, and
  connect the service in `cmd/egress-proxy/database.go`.
- Build the prompt section in `internal/engine/worker.go` and
  `cmd/api/engine.go`. Add `knowledge` to `internal/contextprofile/prompt.go`, to
  the list in `internal/api/context_usage.go` and to the OpenAPI enum.
- agy on the native ACP path accepts only tools from `computermcp.ModelTools()`,
  and the memory tools are not in that list. Add the three knowledge tools with
  their own argument checks. If that turns out to need a new transport, move it to
  a separate issue and leave the tools out of the prompt for these bots.
- Change the memory guidance: "for everyone" leads to `knowledge_suggest`.

**Tests:**

- no call can approve, edit or delete; unknown tool names and arguments fail
- turn of another bot, finished or stopped turn, paused or controlled bot
- search and read never return pending or declined suggestions, not even to the
  bot that wrote them
- database down or slow returns the safe error text
- the prompt stays within the token and byte limit, and has no section when there
  are no `always` entries
- tool calls through the fake CLI for Claude Code, Codex, agy and Pi

## Step 6: Chat API

`feat(chat): show knowledge suggestions and reads in chat history`

- A `knowledge_suggestion` message stores only the suggestion ID. The history API
  adds the current state, so a card that was decided elsewhere is up to date.
- Bot messages list the entries that their turn has read, with ID and current
  title. Deleted entries are left out.
- Send the conversation signal after commit for a new card and for each decision.

**Tests:** card state after approve, decline, undo and delete; viewers get the
card without actions; the card text is in no group brief, summary or prompt of
another bot.

## Step 7: Knowledge page

`feat(frontend): add workspace knowledge page`

- Route `/knowledge`, with the open entry in the URL (`?entry=<id>`), so that
  chat links lead to it. New navigation item in `AppShell.tsx`.
- List, search, filters, reader, editor and delete dialog as designed. Use the
  existing `BudgetMeter`, `SegmentedControl`, `ModalDialog` and
  `MarkdownMessage`.
- Text in `messages/en.json`, role helpers in `lib/rbac.ts`, component rules in
  `design/STYLEGUIDE.md`.

The design does not show these points. Build them like this:

| Point | Solution |
|---|---|
| No entries yet | Short explanation and `New entry` |
| Loading, request failed | Skeleton rows, message with retry |
| Someone else saved first (409) | Keep the draft, show the new version, let the user choose |
| Members and `always` | Option is disabled, with the reason next to it |
| `always` entries | "In every prompt of every bot" instead of the list of readers |
| History | Derived from the data ("Changed the text"), no free text notes |
| Deleted author | "Deleted bot" or "Former member" |

**Tests:** each role, all states above, secret rejected, budget exceeded, keyboard
and screen reader names, phone layout.

## Step 8: Suggestions page and chat cards

`feat(frontend): add knowledge suggestion review and chat cards`

- Route `/knowledge/suggestions` with diff, `Edit first`, approve, decline and
  Undo. The bot policy is next to it; only owners and admins can change it.
- The policy text says that `add_new` applies to group chats only.
- Suggestion card and "Read" links in `ChatTranscriptRow.tsx`, used by direct
  messages, group chats and threads. Tool names in `toolMessage.ts`.
- The counter counts only suggestions that the user may decide.

**Tests:** the same suggestion decided in chat and on the page, outdated version,
text that looks like HTML or Markdown in a diff, card for viewers, empty list.

## Step 9: Finish

`docs(guides): document workspace knowledge`

- End-to-end test in `frontend/e2e/knowledge.mjs` with the fake provider: bot A
  suggests, bot B cannot find it, a person approves, bot B finds it.
- Update `docs/overview.md` and `docs/guides/runtime-and-integrations.md`, set the
  ADR to Accepted, delete this plan.
- Rollout: run the migration, build the new egress proxy image and recreate the
  existing egress workers. They keep the old image after a computer restart, and
  the tools are then missing. The sandbox image does not change.

## Open decisions

The ADR contains an answer for each of these. Confirm or change them before
step 2:

1. Only owners and admins can set or change `always` entries.
2. Owners and admins cannot see suggestions from direct messages of others.
3. The `always` limit is 2,000 tokens per workspace.
4. `add_new` stays available as an opt-in.
