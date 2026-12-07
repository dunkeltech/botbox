// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { requestJson } from '@/lib/api-client';
import type { components } from '@/types/openapi.gen';

type BotChat = components['schemas']['BotChat'];
type ChatSettings = components['schemas']['BotChatSettings'];

/** Loads private chats while preserving the original default DM for existing callers. */
export function useBotChats(
  workspaceId: string,
  userId: string,
  botId: string,
  canChat: boolean,
  onSwitch: () => void,
) {
  const client = useQueryClient();
  const base = `/api/workspaces/${workspaceId}/bots/${botId}`;
  const path = `${base}/chats`;
  const [selection, setSelection] = useState<{
    path: string;
    userId: string;
    id: string;
  }>();
  const ready = Boolean(workspaceId && userId && botId);
  const defaultChat = useQuery({
    queryKey: ['dm', workspaceId, userId, botId],
    enabled: ready && canChat,
    queryFn: () =>
      requestJson<components['schemas']['ChatConversation']>(`${base}/dm`, {
        method: 'POST',
      }),
  });
  const listKey = ['bot-chats', workspaceId, userId, botId];
  const list = useQuery({
    queryKey: listKey,
    enabled: ready && (!canChat || !defaultChat.isPending),
    queryFn: async ({ signal }) => {
      const chats = await requestJson<BotChat[]>(path, { signal });
      if (!Array.isArray(chats)) throw new Error('Invalid bot chat list');
      return chats;
    },
  });
  const chats = list.data ?? [];
  const defaultId = defaultChat.data?.id;
  const items =
    defaultId && !chats.some((chat) => chat.id === defaultId)
      ? [
          {
            id: defaultId,
            botId,
            name: '',
            instructions: '',
            isDefault: true,
            createdAt: '',
          },
          ...chats,
        ]
      : chats;
  const active =
    (selection?.path === path && selection.userId === userId
      ? items.find((chat) => chat.id === selection.id)
      : undefined) ?? items[0];

  function select(id: string) {
    if (active?.id === id) return;
    setSelection({ path, userId, id });
    onSwitch();
  }

  async function save(settings: ChatSettings, chatId?: string) {
    const saved = await requestJson<BotChat>(
      chatId ? `${path}/${chatId}` : path,
      {
        method: chatId ? 'PATCH' : 'POST',
        body: settings,
      },
    );
    await client.cancelQueries({ queryKey: listKey, exact: true });
    client.setQueryData<BotChat[]>(listKey, (previous) => {
      const current = previous ?? [];
      if (current.some((chat) => chat.id === saved.id)) {
        return current.map((chat) => (chat.id === saved.id ? saved : chat));
      }
      return saved.isDefault
        ? [saved, ...current]
        : [
            ...current.filter((chat) => chat.isDefault),
            saved,
            ...current.filter((chat) => !chat.isDefault),
          ];
    });
    if (!chatId) select(saved.id);
    void client.invalidateQueries({ queryKey: listKey, exact: true });
  }

  function retry() {
    if (canChat && defaultChat.isError) {
      void defaultChat.refetch().then(() => list.refetch());
    } else {
      void list.refetch();
    }
  }

  return {
    items,
    active,
    select,
    save,
    retry,
    error: defaultChat.isError || list.isError,
    loading: !active && (defaultChat.isFetching || list.isPending),
  };
}
