// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import {
  keepPreviousData,
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { useRef, useState } from 'react';

import { requestJson } from '@/lib/api-client';
import { type ErrorTranslationKey, resolveErrorKey } from '@/lib/errors';
import type { components } from '@/types/openapi.gen';

type Schemas = components['schemas'];
export type KnowledgeAuthor = Schemas['KnowledgeAuthor'];
export type KnowledgeBotPolicy = Schemas['KnowledgeBotPolicy'];
export type KnowledgeEntry = Schemas['KnowledgeEntry'];
export type KnowledgeEntryDetail = Schemas['KnowledgeEntryDetail'];
export type KnowledgeList = Schemas['KnowledgeList'];
export type KnowledgeRevision = Schemas['KnowledgeRevision'];
export type KnowledgeRevisionDetail = Schemas['KnowledgeRevisionDetail'];
export type KnowledgeSuggestion = Schemas['KnowledgeSuggestion'];
export type KnowledgeAuthorFilter = 'all' | 'people' | 'bots';

const PAGE_SIZE = 50;

/** Base path of the knowledge API of one workspace. */
export function knowledgeURL(workspaceId: string, path = ''): string {
  return `/api/workspaces/${encodeURIComponent(workspaceId)}/knowledge${path}`;
}

/** Entry list with the counters of the whole workspace. */
export function useKnowledgeList(
  workspaceId: string,
  filter: { query: string; author: KnowledgeAuthorFilter; tag: string },
) {
  return useInfiniteQuery({
    queryKey: ['knowledge', workspaceId, 'list', filter],
    initialPageParam: 0,
    queryFn: ({ pageParam }) => {
      const params = new URLSearchParams({
        limit: String(PAGE_SIZE),
        offset: String(pageParam),
      });
      if (filter.query.trim()) params.set('q', filter.query.trim());
      if (filter.author !== 'all') params.set('author', filter.author);
      if (filter.tag) params.set('tag', filter.tag);
      return requestJson<KnowledgeList>(
        knowledgeURL(workspaceId, `?${params.toString()}`),
      );
    },
    getNextPageParam: (last, pages) => {
      const loaded = pages.reduce((sum, page) => sum + page.entries.length, 0);
      return last.entries.length > 0 && loaded < last.filteredCount
        ? loaded
        : undefined;
    },
    placeholderData: keepPreviousData,
    // Bots add suggestions while the page is open.
    refetchInterval: 30000,
  });
}

/** One entry with history and readers. Disabled until an entry is selected. */
export function useKnowledgeEntry(workspaceId: string, entryId: string | null) {
  return useQuery({
    queryKey: ['knowledge', workspaceId, 'entry', entryId],
    enabled: entryId !== null,
    queryFn: () =>
      requestJson<KnowledgeEntryDetail>(
        knowledgeURL(workspaceId, `/${encodeURIComponent(entryId ?? '')}`),
      ),
  });
}

/** Pending suggestions that the user may see. */
export function useKnowledgeSuggestions(workspaceId: string) {
  return useQuery({
    queryKey: ['knowledge', workspaceId, 'suggestions'],
    queryFn: () =>
      requestJson<Schemas['KnowledgeSuggestionList']>(
        knowledgeURL(workspaceId, '/suggestions'),
      ),
    refetchInterval: 30000,
  });
}

/**
 * Runs one change at a time and reloads all knowledge of the workspace after
 * it. A double click must not send the same decision twice.
 */
export function useKnowledgeAction(workspaceId: string) {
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
      const result = await action();
      await client.invalidateQueries({ queryKey: ['knowledge', workspaceId] });
      return result;
    } catch (err) {
      setErrorKey(resolveErrorKey(err));
      return null;
    } finally {
      running.current = false;
      setBusy(false);
    }
  }

  return { run, busy, errorKey, clearError: () => setErrorKey(null) };
}
