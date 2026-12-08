// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { OctagonX, Square } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useState } from 'react';
import { Alert, Button } from '@/components/ui';
import { requestJson } from '@/lib/api-client';

const FORCE_STOP_REVEAL_MS = 3000;

/** Stops a single running turn and offers a force-stop fallback if stopping hangs. */
export function StopTurnButton({
  path,
  forcePath,
  requested,
  refresh,
  botName,
}: {
  path: string;
  forcePath?: string;
  requested?: boolean;
  refresh: () => Promise<unknown>;
  botName?: string;
}) {
  const t = useTranslations('chat');
  const [stopping, setStopping] = useState(false);
  const [forceReady, setForceReady] = useState(false);
  const [forcing, setForcing] = useState(false);
  const [failed, setFailed] = useState(false);
  const [forceFailed, setForceFailed] = useState(false);
  const pending = stopping || Boolean(requested);
  const resolvedForcePath =
    forcePath ??
    (path.endsWith('/stop') ? `${path.slice(0, -5)}/force-stop` : undefined);
  const showForce = Boolean(resolvedForcePath && (requested || forceReady));

  useEffect(() => {
    if (!pending || requested) {
      setForceReady(false);
      return;
    }
    const timer = window.setTimeout(() => {
      setForceReady(true);
    }, FORCE_STOP_REVEAL_MS);
    return () => {
      window.clearTimeout(timer);
    };
  }, [pending, requested]);

  async function stop() {
    if (pending || forcing) return;
    setStopping(true);
    setFailed(false);
    setForceFailed(false);
    try {
      await requestJson<void>(path, { method: 'POST' });
    } catch {
      setFailed(true);
      setStopping(false);
    }
    // Keep the action disabled until the turn leaves the running state.
    // Query observers can render after the refetch promise resolves.
    await refresh();
  }

  async function forceStop() {
    if (!resolvedForcePath || forcing) return;
    setForcing(true);
    setForceFailed(false);
    try {
      await requestJson<void>(resolvedForcePath, { method: 'POST' });
    } catch {
      setForceFailed(true);
    } finally {
      setForcing(false);
      await refresh();
    }
  }

  return (
    <div className="flex flex-col items-end gap-1">
      <div className="flex flex-wrap items-center justify-end gap-2">
        <Button
          variant="secondary"
          disabled={pending || forcing}
          aria-label={
            botName
              ? t(pending ? 'stoppingBotTurn' : 'stopBotTurn', {
                  name: botName,
                })
              : undefined
          }
          onClick={() => void stop()}
        >
          <Square className="h-4 w-4" aria-hidden="true" />
          {t(pending ? 'stoppingTurn' : 'stopTurn')}
        </Button>
        {showForce ? (
          <Button
            variant="secondary"
            disabled={forcing}
            className="border-amber-line bg-amber-tint text-amber hover:border-amber hover:bg-amber-tint"
            aria-label={
              botName
                ? t(forcing ? 'forcingStopBotTurn' : 'forceStopBotTurn', {
                    name: botName,
                  })
                : undefined
            }
            onClick={() => void forceStop()}
          >
            <OctagonX className="h-4 w-4" aria-hidden="true" />
            {t(forcing ? 'forcingStopTurn' : 'forceStopTurn')}
          </Button>
        ) : null}
      </div>
      {failed ? <Alert tone="warning">{t('stopTurnFailed')}</Alert> : null}
      {forceFailed ? (
        <Alert tone="warning">{t('forceStopTurnFailed')}</Alert>
      ) : null}
    </div>
  );
}
