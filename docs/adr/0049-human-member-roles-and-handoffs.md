<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0049. Human member roles and handoffs in group chats

- **Date:** 2026-11-28
- **Status:** Accepted
- **Extends:** [ADR-0015](0015-group-chat-orchestration.md), [ADR-0021](0021-broadcast-mentions-and-global-bot-roles.md), and [ADR-0027](0027-group-input-requests.md)

## Context

Bots in a group know each bot's global role ([ADR-0021](0021-broadcast-mentions-and-global-bot-roles.md)),
but nothing about the people. When a task needs a human review or decision, a
bot can only guess whom to ask or address the whole group.

The group `role_text` is a short label of at most 100 characters for one
membership in one group. It has no room for responsibilities and must be
repeated in every group. Display names are not unique, so a name in the reply
text cannot always identify the person to notify.

People need free-form responsibilities, like bots have, without a task tracker
inside bot.Box.

## Options Considered

### Option A — Per-group role text only

- **Pros:** No migration. The field already reaches the roster.
- **Cons:** 100 characters, repeated per group, and no stable target when two
  members share a name.

### Option B — Task cards with assignee and status

- **Pros:** Open handoffs can be tracked and filtered.
- **Cons:** A new card kind with state, permissions and UI. It overlaps with
  the issue trackers teams already use.

### Option C — Workspace role description and @mention handoff

- **Pros:** One description per person, shown in every group. Reuses mentions,
  notifications and the control line pattern of
  [ADR-0027](0027-group-input-requests.md).
- **Cons:** Nothing tracks whether the person acted. The handoff depends on the
  model following the instruction.

## Decision

Use option C.

**Storage.** `workspace_members.role_description` holds free text. The API
trims it and accepts at most 4,000 Unicode code points without NUL characters.
An empty string removes the role. The group `role_text` stays a separate label.

**API and permissions.** `PATCH /api/workspaces/{workspaceID}/members/{userID}`
accepts `role`, `roleDescription`, or both. Owners can edit any member's role
description. Admins can edit members, viewers, and their own. Members can edit
their own. Viewers cannot edit any. Changing the workspace role keeps its
existing rules. Each change writes a `member.role_description_updated` audit
entry with the length, not the text.

**Display.** Workspace settings → Members & access lists the descriptions and
opens the editor. Group member lists return `roleDescription` for people and
bots, which the group details, `@mention` autocomplete, and sidebar show.

**Group context.** The roster lists each person as
`- Name (user, id=<uuid>)` followed by `Role and responsibilities: …`. The
roster header gets half of the 48 KiB group context. Names, IDs and structural
lines are reserved first, then the group goal. Input progress, ask-before
labels, group role labels and descriptions share the rest. Short entries stay
whole, long ones are clipped with `…`, and the context marks the omission.

**Handoff.** The context tells a bot to check human roles when a task needs
review or action. To hand off, the bot `@mention`s the person with a clear
request, ends its reply with the control line
`Handoff to human: ["<user-id>"]`, and ends its turn. The list holds up to
eight roster IDs.

- The worker removes the control line from the stored message, like
  `Request input:`. A malformed line stays visible as ordinary text.
- Listed users who are group members and have not muted the group get a
  mention notification, even without a matching `@Name` in the text.
- A text mention with the same display name as a handoff target notifies only
  that target, not other members with that name. `@all` still reaches every
  member who has not muted the group.
- A handoff creates no card, status, or queued turn. Routing, turn limits and
  approvals are unchanged.

Roles guide model behavior only. They grant no permission and do not change
which bot answers.

## Consequences

- Bots can address the responsible person, and that person gets a
  notification.
- A handoff is a chat message. Following up stays with the people involved.
- Role descriptions are visible to everyone in the workspace and, through the
  roster, to the model provider of every bot in that person's groups. They
  must not contain secrets.
- Descriptions add input tokens to every group turn. Large rosters are clipped
  rather than dropped, so every member keeps a name and ID.
- Without the control line, ordinary mention parsing applies, and every member
  with a matching display name is notified.
- Role changes reach bots on their next turn.
