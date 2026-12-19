// SPDX-License-Identifier: AGPL-3.0-only

import type { Bot, WorkspaceRole } from '@/types/api';

/**
 * Returns true when the workspace role can create bots.
 */
export function canCreateBot(role: WorkspaceRole | undefined): boolean {
  return role === 'owner' || role === 'admin' || role === 'member';
}

/**
 * Mirrors backend workspaces.Can(role, ActionManageBot, isBotOwner):
 * owners and admins manage any bot; members manage bots they own; viewers are read-only.
 */
export function canManageBot(
  role: WorkspaceRole | undefined,
  userId: string | undefined,
  bot: Pick<Bot, 'ownerUserId'> | undefined,
): boolean {
  if (role === 'owner' || role === 'admin') {
    return true;
  }
  if (role === 'member' && userId && bot?.ownerUserId) {
    return bot.ownerUserId === userId;
  }
  return false;
}

/**
 * Returns true when the role can claim interactive desktop control on workspace bots.
 */
export function canTakeDesktopControl(
  role: WorkspaceRole | undefined,
): boolean {
  return role === 'owner' || role === 'admin' || role === 'member';
}

/**
 * Mirrors backend ActionWriteKnowledge: create and edit workspace knowledge and
 * decide suggestions from bots.
 */
export function canWriteKnowledge(role: WorkspaceRole | undefined): boolean {
  return role === 'owner' || role === 'admin' || role === 'member';
}

/**
 * Mirrors backend ActionManageKnowledge: always-in-context entries and the bot
 * policy affect every bot, so members cannot change them.
 */
export function canManageKnowledge(role: WorkspaceRole | undefined): boolean {
  return role === 'owner' || role === 'admin';
}

/**
 * Mirrors backend ActionManageRoleTemplates: a template change reaches bots of
 * other people, so members can only use templates.
 */
export function canManageRoleTemplates(
  role: WorkspaceRole | undefined,
): boolean {
  return role === 'owner' || role === 'admin';
}

/**
 * Returns true when the role can invite teammates, change member roles, or revoke invitations.
 */
export function canManageMembers(role: WorkspaceRole | undefined): boolean {
  return role === 'owner' || role === 'admin';
}

/**
 * Mirrors backend workspaces.CanEditMemberRoleDescription:
 * owners edit any member; admins edit members, viewers, and themselves;
 * members edit their own role; viewers are read-only.
 */
export function canEditMemberRoleDescription(
  actorRole: WorkspaceRole | undefined,
  targetRole: WorkspaceRole,
  isSelf: boolean,
): boolean {
  if (actorRole === 'owner') {
    return true;
  }
  if (actorRole === 'admin') {
    return isSelf || targetRole === 'member' || targetRole === 'viewer';
  }
  if (actorRole === 'member') {
    return isSelf;
  }
  return false;
}
