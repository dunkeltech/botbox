// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { ArrowLeft, ArrowRight, Monitor } from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';
import { type ReactNode, useEffect, useState } from 'react';

import { formatTimeLabel } from '@/components/chat/chatDate';
import { Eyebrow } from '@/components/ui';
import { fetchDesktopActionScreenshot } from '@/lib/api-client';
import type { DesktopAction, EnvironmentStatus } from '@/types/api';

const RECENT_ACTION_LIMIT = 3;

export interface WorkspaceActivityStripProps {
  workspaceId: string;
  botId: string;
  botName: string;
  envStatus: EnvironmentStatus;
  /** Desktop actions, newest first, as the API returns them. */
  actions: DesktopAction[];
  cpuPercent: number;
  cpuVcpus: number;
  memoryUsedMiB: number;
  memoryLimitMiB: number;
  memoryPercent: number;
  /** When set, the strip shows this tool trace instead of the activity. */
  toolPanel: ReactNode | null;
  onCloseTools: () => void;
  onOpenSplit: (tab: 'desktop' | 'toolCalls') => void;
}

/**
 * Keeps the computer in view while the chat uses the wide layout. It never
 * opens a VNC session: the preview is the latest stored action screenshot,
 * so the chat view costs no desktop stream.
 */
export function WorkspaceActivityStrip({
  workspaceId,
  botId,
  botName,
  envStatus,
  actions,
  cpuPercent,
  cpuVcpus,
  memoryUsedMiB,
  memoryLimitMiB,
  memoryPercent,
  toolPanel,
  onCloseTools,
  onOpenSplit,
}: WorkspaceActivityStripProps) {
  const t = useTranslations('workspace');
  const locale = useLocale();
  const running = envStatus === 'running';
  const latestShotId = running
    ? (actions.find((action) => action.hasScreenshot)?.id ?? '')
    : '';
  const [preview, setPreview] = useState<{ id: string; url: string } | null>(
    null,
  );

  useEffect(() => {
    if (!latestShotId || typeof URL.createObjectURL !== 'function') {
      return;
    }
    let cancelled = false;
    let objectUrl: string | null = null;
    fetchDesktopActionScreenshot(workspaceId, botId, latestShotId)
      .then((blob) => {
        if (cancelled) {
          return;
        }
        objectUrl = URL.createObjectURL(blob);
        setPreview({ id: latestShotId, url: objectUrl });
      })
      // The preview is optional. A missing or expired screenshot falls back
      // to the placeholder instead of an error banner over the chat.
      .catch(() => {});
    return () => {
      cancelled = true;
      if (objectUrl) {
        URL.revokeObjectURL(objectUrl);
      }
    };
  }, [workspaceId, botId, latestShotId]);

  const previewUrl =
    preview && preview.id === latestShotId ? preview.url : null;
  const recent = running ? actions.slice(0, RECENT_ACTION_LIMIT) : [];

  return (
    <aside
      aria-label={t('activity.regionLabel', { name: botName })}
      className="hidden h-[clamp(38rem,calc(100dvh-16rem),56rem)] w-[320px] shrink-0 flex-col gap-4 overflow-y-auto rounded-lg border border-line bg-paper-2 p-4 lg:flex"
    >
      {toolPanel ? (
        <>
          <div className="flex items-center justify-between gap-2">
            <Eyebrow>{t('activity.toolsEyebrow')}</Eyebrow>
            <button
              type="button"
              onClick={onCloseTools}
              className="inline-flex min-h-[44px] items-center gap-1.5 rounded-sm px-2 text-[13px] font-bold text-green-600 transition duration-150 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              <ArrowLeft className="h-4 w-4" aria-hidden="true" />
              <span>{t('activity.back')}</span>
            </button>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto">{toolPanel}</div>
          <button
            type="button"
            onClick={() => onOpenSplit('toolCalls')}
            className="inline-flex min-h-[44px] items-center justify-center gap-2 rounded-sm border-[1.5px] border-line bg-paper px-4 text-[14px] font-bold text-green-600 transition duration-150 hover:border-green-light hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            <span>{t('activity.openToolsInSplit')}</span>
            <ArrowRight className="h-4 w-4" aria-hidden="true" />
          </button>
        </>
      ) : (
        <>
          <Eyebrow>{t('activity.eyebrow')}</Eyebrow>

          <button
            type="button"
            onClick={() => onOpenSplit('desktop')}
            className="flex flex-col overflow-hidden rounded-md border border-dark bg-terminal text-left transition duration-150 hover:border-green-light focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            <span className="grid aspect-[16/10] w-full place-items-center bg-terminal">
              {previewUrl ? (
                // The blob URL comes from an authenticated fetch in this session.
                // eslint-disable-next-line @next/next/no-img-element
                <img
                  src={previewUrl}
                  alt={t('activity.previewAlt', { name: botName })}
                  className="h-full w-full object-cover"
                />
              ) : (
                <span className="flex flex-col items-center gap-2 px-4 text-center text-[13px] font-bold text-on-dark-muted">
                  <Monitor className="h-6 w-6" aria-hidden="true" />
                  {running
                    ? t('activity.previewEmpty')
                    : t('activity.previewStopped')}
                </span>
              )}
            </span>
            <span className="flex items-center justify-between gap-2 bg-dark-2 px-3 py-2.5 text-[14px] font-bold text-paper">
              <span>{t('activity.openSplit')}</span>
              <ArrowRight className="h-4 w-4" aria-hidden="true" />
            </span>
          </button>

          <section
            aria-label={t('activity.recentActions')}
            className="flex flex-col gap-2"
          >
            <h3 className="text-[13px] font-black text-ink-2">
              {t('activity.recentActions')}
            </h3>
            {recent.length === 0 ? (
              <p className="rounded-sm border border-dashed border-line bg-paper px-3 py-2 text-[13px] text-ink-2">
                {t('activity.noActions')}
              </p>
            ) : (
              <ol className="flex flex-col gap-1.5">
                {recent.map((action) => {
                  const failed = action.errorCode !== '';
                  return (
                    <li
                      key={action.id}
                      className={`flex items-center gap-2 rounded-sm border px-3 py-2 text-[13px] ${
                        failed
                          ? 'border-dashed border-amber-line bg-amber-tint'
                          : 'border-line bg-paper'
                      }`}
                    >
                      <span
                        className={`font-bold ${failed ? 'text-amber' : 'text-green-600'}`}
                      >
                        {failed
                          ? t('activity.actionFailed')
                          : t('activity.actionDone')}
                      </span>
                      <span className="min-w-0 flex-1 truncate font-mono text-ink">
                        {action.kind}
                      </span>
                      <time
                        dateTime={action.createdAt}
                        className="font-mono text-[12px] text-muted"
                      >
                        {formatTimeLabel(action.createdAt, locale)}
                      </time>
                    </li>
                  );
                })}
              </ol>
            )}
          </section>

          <div className="mt-auto flex flex-col gap-2.5">
            {[
              {
                key: 'cpu',
                label: t('meters.cpuLabel'),
                value: t('activity.cpuValue', {
                  percent: cpuPercent,
                  vcpus: cpuVcpus,
                }),
                percent: cpuPercent,
                barClass: 'bg-green',
              },
              {
                key: 'memory',
                label: t('meters.memoryLabel'),
                value: t('activity.memoryValue', {
                  used: memoryUsedMiB,
                  limit: memoryLimitMiB,
                }),
                percent: memoryPercent,
                barClass: 'bg-blue',
              },
            ].map((meter) => (
              <div key={meter.key} className="flex flex-col gap-1">
                <div className="flex items-baseline justify-between gap-2 text-[12px]">
                  <span className="font-bold uppercase tracking-[0.04em] text-muted">
                    {meter.label}
                  </span>
                  <span className="font-mono text-ink">{meter.value}</span>
                </div>
                <div
                  role="progressbar"
                  aria-label={meter.label}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={meter.percent}
                  className="h-1.5 overflow-hidden rounded-pill bg-line"
                >
                  <div
                    className={`h-full ${meter.barClass}`}
                    style={{ width: `${meter.percent}%` }}
                  />
                </div>
              </div>
            ))}
          </div>
        </>
      )}
    </aside>
  );
}

/**
 * Small-screen stand-in for the activity strip: one row with the sandbox
 * state and a way back to the computer, so the wide chat never hides that a
 * desktop is running.
 */
export function WorkspaceComputerBar({
  stateLabel,
  running,
  onShowComputer,
}: {
  stateLabel: string;
  running: boolean;
  onShowComputer: () => void;
}) {
  const t = useTranslations('workspace.activity');
  return (
    <div className="flex items-center gap-3 rounded-md bg-dark-2 px-4 py-2 lg:hidden">
      <span
        aria-hidden="true"
        className={`h-2 w-2 shrink-0 rounded-full ${running ? 'bg-green-light' : 'bg-on-dark-faint'}`}
      />
      <span className="min-w-0 flex-1 truncate text-[13px] font-bold text-on-dark">
        {t('barLabel', { state: stateLabel })}
      </span>
      <button
        type="button"
        onClick={onShowComputer}
        className="inline-flex min-h-[44px] items-center gap-1.5 rounded-sm px-2 text-[13px] font-bold text-paper transition duration-150 hover:bg-dark focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green-light"
      >
        <span>{t('showComputer')}</span>
        <ArrowRight className="h-4 w-4" aria-hidden="true" />
      </button>
    </div>
  );
}
