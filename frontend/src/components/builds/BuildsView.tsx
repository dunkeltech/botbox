// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { MessageSquare, Plus } from 'lucide-react';
import { useTranslations } from 'next-intl';
import Link from 'next/link';
import { useState } from 'react';

import { Alert, Card, Eyebrow } from '@/components/ui';
import { resolveErrorKey } from '@/lib/errors';
import type { WorkspaceRole } from '@/types/api';

import { RunStatusChip } from './RunStatusChip';
import { StartRunDialog } from './StartRunDialog';
import {
  type BuildLine,
  type BuildRunSummary,
  canManageLine,
  isActive,
  needsPerson,
  useBuildLines,
  useBuildRuns,
} from './useBuilds';

const linkButton =
  'inline-flex min-h-[44px] items-center justify-center gap-2 rounded-sm border-[1.5px] border-line bg-paper px-4 text-[15px] font-bold text-green-600 transition duration-150 hover:border-green-light hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green';

function RunRow({ run, line }: { run: BuildRunSummary; line: BuildLine }) {
  const t = useTranslations('builds.overview');
  const current = line.steps.findIndex((s) => s.key === run.stepKey);
  const done =
    run.status === 'succeeded' ? line.steps.length : Math.max(current, 0);
  return (
    <li>
      <Link
        href={`/builds/runs/${run.id}`}
        className="flex flex-wrap items-center gap-x-5 gap-y-2 border-t border-line px-6 py-4 text-ink hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-green"
      >
        <span className="min-w-0 flex-[1_1_280px]">
          <strong className="block leading-[1.45]">{run.issueTitle}</strong>
          <span className="font-mono text-[13px] text-muted">
            #{run.issueNumber}
          </span>
        </span>
        <span
          className="flex flex-[0_1_160px] gap-1"
          role="img"
          aria-label={t('progress', { done, total: line.steps.length })}
        >
          {line.steps.map((s, i) => (
            <span
              key={s.key}
              className={`h-[7px] flex-1 rounded-pill ${i < done ? 'bg-green' : 'bg-line'}`}
            />
          ))}
        </span>
        <span className="flex-[0_0_210px]">
          <RunStatusChip run={run} />
        </span>
      </Link>
    </li>
  );
}

function LineCard({
  workspaceId,
  line,
  runs,
  canManage,
}: {
  workspaceId: string;
  line: BuildLine;
  runs: BuildRunSummary[];
  canManage: boolean;
}) {
  const t = useTranslations('builds.overview');
  const [starting, setStarting] = useState(false);
  const bots = line.roles.reduce((n, r) => n + r.bots.length, 0);
  const shown = [
    ...runs.filter(isActive),
    ...runs.filter((r) => !isActive(r)).slice(0, 5),
  ];
  return (
    <Card className="overflow-hidden !p-0" role="region" aria-label={line.name}>
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 px-6 py-5">
        <div className="min-w-0">
          <h2 className="text-[22px] font-black">{line.name}</h2>
          <p className="text-[14px] text-muted">
            <span className="font-mono">{line.projectPath}</span> ·{' '}
            {t('info', {
              bots,
              steps: line.steps.length,
              parallel: line.maxParallelRuns,
            })}
            {line.autoLabel ? (
              <>
                {' · '}
                {t('picksUp', { label: line.autoLabel })}
              </>
            ) : null}
          </p>
          {!line.ready ? (
            <p className="mt-1 text-[14px] font-bold text-amber">
              {line.gitTokenSecretId ? t('notReady') : t('noToken')}
            </p>
          ) : null}
        </div>
        <div className="flex flex-wrap gap-2.5">
          <Link
            href={`/team?group=${encodeURIComponent(line.conversationId)}`}
            className={linkButton}
          >
            <MessageSquare className="h-4 w-4" aria-hidden="true" />
            {t('chat')}
          </Link>
          {canManage ? (
            <>
              <Link href={`/builds/${line.id}/edit`} className={linkButton}>
                {t('edit')}
              </Link>
              <button
                type="button"
                className={linkButton}
                disabled={!line.ready}
                onClick={() => setStarting(true)}
              >
                <Plus className="h-4 w-4" aria-hidden="true" />
                {t('addIssue')}
              </button>
            </>
          ) : null}
        </div>
      </div>
      {shown.length > 0 ? (
        <ul aria-label={t('runsOf', { line: line.name })}>
          {shown.map((run) => (
            <RunRow key={run.id} run={run} line={line} />
          ))}
        </ul>
      ) : (
        <p className="border-t border-line px-6 py-4 text-[14px] text-muted">
          {t('noRuns')}
        </p>
      )}
      {starting ? (
        <StartRunDialog
          workspaceId={workspaceId}
          line={line}
          open={starting}
          onClose={() => setStarting(false)}
        />
      ) : null}
    </Card>
  );
}

/** All build lines with their runs (ADR-0070). */
export function BuildsView({
  workspaceId,
  role,
  userId,
}: {
  workspaceId: string;
  role: WorkspaceRole;
  userId: string;
}) {
  const t = useTranslations('builds.overview');
  const errors = useTranslations('errors');
  const lines = useBuildLines(workspaceId);
  const runs = useBuildRuns(workspaceId);
  const all = runs.data?.runs ?? [];
  const waiting = all.filter(needsPerson).length;
  const working = all.filter((r) => r.status === 'running').length;
  const queued = all.filter((r) => r.status === 'queued').length;
  return (
    <div className="mx-auto flex w-full max-w-[1360px] flex-col gap-6 px-4 py-8 sm:px-6">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div className="flex flex-col gap-1.5">
          <Eyebrow>{t('eyebrow')}</Eyebrow>
          <h1 className="text-[32px] font-black leading-[1.15] tracking-[-0.01em] sm:text-[44px]">
            {t('title')}
          </h1>
          <p className="text-ink-2">
            {t('summary', { waiting, working, queued })}
          </p>
        </div>
        {role !== 'viewer' ? (
          <Link
            href="/builds/new"
            className="inline-flex min-h-[44px] items-center gap-2 rounded-sm bg-green-600 px-5 text-[15px] font-bold text-paper transition duration-150 hover:bg-dark focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            <Plus className="h-4 w-4" aria-hidden="true" />
            {t('new')}
          </Link>
        ) : null}
      </div>
      {lines.isError ? (
        <Alert>{errors(resolveErrorKey(lines.error))}</Alert>
      ) : null}
      {lines.data && lines.data.lines.length === 0 ? (
        <Card className="p-6">
          <h2 className="text-[22px] font-black">{t('emptyTitle')}</h2>
          <p className="mt-1 text-ink-2">{t('emptyText')}</p>
        </Card>
      ) : null}
      {lines.data?.lines.map((line) => (
        <LineCard
          key={line.id}
          workspaceId={workspaceId}
          line={line}
          runs={all.filter((r) => r.lineId === line.id)}
          canManage={canManageLine(role, line, userId)}
        />
      ))}
    </div>
  );
}
