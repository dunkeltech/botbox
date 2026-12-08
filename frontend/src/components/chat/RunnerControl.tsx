// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { OctagonX, Pause, Play } from 'lucide-react';
import { useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { Alert, Button } from '@/components/ui';
import { requestJson } from '@/lib/api-client';
import type { components } from '@/types/openapi.gen';

type Runtime = components['schemas']['BotRuntime'];

/** Pauses the bot across conversations and exposes a force-stop fallback for stuck turns. */
export function RunnerControl({
  workspaceId,
  botId,
  userId,
  canManage,
}: {
  workspaceId: string;
  botId: string;
  userId: string;
  canManage: boolean;
}) {
  const t = useTranslations('runner');
  const client = useQueryClient();
  const [saving, setSaving] = useState(false);
  const [forcing, setForcing] = useState(false);
  const [failed, setFailed] = useState(false);
  const [forceFailed, setForceFailed] = useState(false);
  const key = ['runner', workspaceId, botId, userId];
  const path = `/api/workspaces/${workspaceId}/bots/${botId}/runtime`;
  const forcePath = `${path}/force-stop`;
  const state = useQuery({
    queryKey: key,
    queryFn: () => requestJson<Runtime>(path),
    refetchInterval: 3000,
  });

  async function toggle() {
    if (!state.data || saving) return;
    setSaving(true);
    setFailed(false);
    try {
      const updated = await requestJson<Runtime>(path, {
        method: 'PUT',
        body: { paused: !state.data.paused },
      });
      client.setQueryData(key, updated);
    } catch {
      // A failed response can follow a committed pause; reload authoritative state.
      setFailed(true);
      await client.invalidateQueries({ queryKey: key });
    } finally {
      setSaving(false);
    }
  }

  async function forceStopTurn() {
    if (!state.data?.runningTurn || forcing) return;
    setForcing(true);
    setForceFailed(false);
    try {
      const updated = await requestJson<Runtime>(forcePath, { method: 'POST' });
      client.setQueryData(key, updated);
      await Promise.all([
        client.invalidateQueries({ queryKey: ['chat', workspaceId] }),
        client.invalidateQueries({ queryKey: ['chat-thread', workspaceId] }),
        client.invalidateQueries({ queryKey: ['group-messages', workspaceId] }),
        client.invalidateQueries({ queryKey: ['bots', workspaceId] }),
      ]);
    } catch {
      setForceFailed(true);
      await client.invalidateQueries({ queryKey: key });
    } finally {
      setForcing(false);
    }
  }

  return (
    <div className="flex flex-col items-start gap-1.5 sm:items-end">
      <div className="flex flex-wrap items-center gap-2.5">
        <span
          role="status"
          className={`inline-flex items-center gap-1.5 rounded-pill border px-2.5 py-0.5 text-[12px] font-bold ${
            state.data?.paused
              ? 'border-amber-line bg-amber-tint text-amber'
              : 'border-line bg-paper text-ink-2'
          }`}
        >
          {t(state.data?.paused ? 'paused' : state.data ? 'ready' : 'loading')}
        </span>
        {canManage ? (
          <>
            {state.data?.runningTurn ? (
              <Button
                variant="secondary"
                disabled={forcing}
                className="border-amber-line bg-amber-tint text-amber hover:border-amber hover:bg-amber-tint"
                onClick={() => void forceStopTurn()}
              >
                <OctagonX className="h-4 w-4" aria-hidden="true" />
                <span>{t(forcing ? 'forcingStopTurn' : 'forceStopTurn')}</span>
              </Button>
            ) : null}
            <Button
              variant="secondary"
              disabled={!state.data || saving}
              onClick={() => void toggle()}
            >
              {state.data?.paused ? (
                <Play className="h-4 w-4" aria-hidden="true" />
              ) : (
                <Pause className="h-4 w-4" aria-hidden="true" />
              )}
              <span>{t(state.data?.paused ? 'resume' : 'pause')}</span>
            </Button>
          </>
        ) : null}
      </div>
      {state.data?.paused ? (
        <p className="text-[12px] text-ink-2">{t('queuePreserved')}</p>
      ) : null}
      {failed || state.isError ? (
        <Alert tone="warning">{t('failed')}</Alert>
      ) : null}
      {forceFailed ? (
        <Alert tone="warning">{t('forceStopFailed')}</Alert>
      ) : null}
    </div>
  );
}
