// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useTranslations } from 'next-intl';

import type { BuildRunSummary } from './useBuilds';

const TONE = {
  ok: 'border-mint-line bg-mint-soft text-green-600',
  ask: 'border-amber-line bg-amber-tint text-amber',
  quiet: 'border-line bg-paper-2 text-muted',
  done: 'border-dark bg-dark text-paper',
} as const;

/** The state of a run in words, coloured but never by colour alone. */
export function RunStatusChip({
  run,
}: {
  run: Pick<BuildRunSummary, 'status' | 'waitReason' | 'stepName'>;
}) {
  const t = useTranslations('builds.status');
  let tone: keyof typeof TONE = 'quiet';
  let text = t(run.status);
  if (run.status === 'running') {
    tone = 'ok';
    text = t('runningStep', { step: run.stepName });
  } else if (run.status === 'waiting') {
    tone = 'ask';
    text = t(`wait.${run.waitReason ?? 'question'}`);
  } else if (run.status === 'succeeded') {
    tone = 'done';
  }
  return (
    <span
      className={`inline-flex items-center gap-1.5 rounded-pill border px-2.5 py-0.5 text-[13px] font-bold ${TONE[tone]}`}
    >
      {text}
    </span>
  );
}
