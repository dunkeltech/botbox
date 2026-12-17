// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useRef, useState } from 'react';

import { requestJson } from '@/lib/api-client';
import { type ErrorTranslationKey, resolveErrorKey } from '@/lib/errors';
import type { components } from '@/types/openapi.gen';

type Schemas = components['schemas'];
export type RoleTemplate = Schemas['RoleTemplate'];
export type RoleTemplateList = Schemas['RoleTemplateList'];

/** Mirrors backend roletemplates.MaxRoleChars: template plus addition. */
export const MAX_ROLE_CHARS = 4000;
/** Mirrors backend roletemplates.MaxNameChars. */
export const MAX_TEMPLATE_NAME_CHARS = 80;

/** Mirrors backend roletemplates.Compose: the complete role text of a bot. */
export function composeRole(template: string, addition: string): string {
  const own = addition.trim();
  return own ? `${template}\n\n${own}` : template;
}

/** Counts characters like the backend does, so an emoji counts as one. */
export function countChars(text: string): number {
  return Array.from(text).length;
}

/** Base path of the role template API of one workspace. */
export function roleTemplatesURL(workspaceId: string, path = ''): string {
  return `/api/workspaces/${encodeURIComponent(workspaceId)}/role-templates${path}`;
}

/** All role templates of the workspace with the bots that use them. */
export function useRoleTemplates(workspaceId: string) {
  return useQuery({
    queryKey: ['role-templates', workspaceId],
    queryFn: () => requestJson<RoleTemplateList>(roleTemplatesURL(workspaceId)),
    retry: false,
  });
}

/** Adds a template. */
export function createRoleTemplate(
  workspaceId: string,
  body: Schemas['CreateRoleTemplateRequest'],
): Promise<RoleTemplate> {
  return requestJson<RoleTemplate>(roleTemplatesURL(workspaceId), {
    method: 'POST',
    body,
  });
}

/**
 * Runs one change at a time and reloads the templates after it. It also reloads
 * after a failure, because a conflict means that the shown data is old.
 */
export function useRoleTemplateAction(workspaceId: string) {
  const client = useQueryClient();
  const running = useRef(false);
  const [busy, setBusy] = useState(false);
  const [errorKey, setErrorKey] = useState<ErrorTranslationKey | null>(null);

  async function run<T>(action: () => Promise<T>): Promise<T | null> {
    if (running.current) return null;
    running.current = true;
    setBusy(true);
    setErrorKey(null);
    try {
      return await action();
    } catch (err) {
      setErrorKey(resolveErrorKey(err));
      return null;
    } finally {
      await client.invalidateQueries({
        queryKey: ['role-templates', workspaceId],
      });
      running.current = false;
      setBusy(false);
    }
  }

  return { run, busy, errorKey, clearError: () => setErrorKey(null) };
}
