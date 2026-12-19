<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0071. Add group members after creation

- **Date:** 2026-12-18
- **Status:** Accepted
- **Extends:** [ADR-0015](0015-group-chat-orchestration.md)

## Context

People choose the members of a group when they create it. The settings request
(`PATCH /groups/{groupID}`) can change them later, but it replaces the whole
member list and the UI never offered it. Every settings change in the UI also
sent the member list the browser had loaded. Once members change during the
life of a group, a stale browser tab would silently remove new members when
somebody only flips a switch.

Membership is the only read path to a group, so adding a person also decides
who can read its history.

## Options

1. Use the settings request. No new endpoint, but two people who add members at
   the same time undo each other's change.
2. Add a request that only adds members, and let settings requests leave the
   member list out.
3. Let new members see only messages from after they joined. This needs a start
   position in every history, thread, attachment and search query, and in the
   brief of each bot.

## Decision

Option 2.

- `POST /api/workspaces/{workspaceID}/groups/{groupID}/members` adds people and
  bots by ID. It never removes anybody. Existing members keep their role text,
  so a repeated request is harmless.
- Group members with the owner, admin or member workspace role may add others,
  the same rule as for the group settings. Workspace admins outside the group
  get 404 and cannot add themselves.
- The conversation row is locked while members are counted, so parallel
  requests cannot pass the limit of 50. The caller's membership is checked
  again under that lock.
- Each addition writes a `group.members_added` audit entry with the new member
  IDs in the same transaction.
- `members` is optional in the settings request. Without it the members stay,
  and the lead must be one of them. The UI no longer sends it.
- New members can read the whole history, and the dialog says so. Their read
  cursor starts at the latest message, so old messages are not unread.

## Consequences

- A new bot takes part from the next message on. Its first turn gets the normal
  full group brief.
- Open browsers of other members show the new members with the next refresh of
  the group list, at most ten seconds later.
- Somebody who wants to keep earlier messages private has to create a new group.
- The UI still cannot remove members. The settings request can.
