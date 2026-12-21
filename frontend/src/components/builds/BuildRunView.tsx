// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import {
  AlertTriangle,
  ArrowLeft,
  Check,
  Clock,
  MessageSquare,
} from 'lucide-react';
import { useFormatter, useTranslations } from 'next-intl';
import Link from 'next/link';
import { useState } from 'react';

import { MarkdownMessage } from '@/components/chat/MarkdownMessage';
import { Alert, BotAvatar, Card } from '@/components/ui';
import { resolveErrorKey } from '@/lib/errors';

import {
  AnswerForm,
  CancelButton,
  DecisionForm,
  ResumeForm,
} from './BuildActions';
import { RunStatusChip } from './RunStatusChip';
import { type BuildRun, isActive, useBuildRun } from './useBuilds';

const GATE_STYLE = {
  passed: {
    icon: Check,
    box: 'bg-mint text-dark',
    text: 'text-green-600',
    row: '',
  },
  failed: {
    icon: AlertTriangle,
    box: 'bg-amber-tint text-amber',
    text: 'text-amber',
    row: 'bg-amber-tint',
  },
  error: {
    icon: AlertTriangle,
    box: 'bg-amber-tint text-amber',
    text: 'text-amber',
    row: '',
  },
  pending: {
    icon: Clock,
    box: 'bg-blue-tint text-blue',
    text: 'text-blue',
    row: '',
  },
} as const;

function Meter({
  label,
  value,
  max,
  text,
}: {
  label: string;
  value: number;
  max: number;
  text: string;
}) {
  const pct = max > 0 ? Math.min(100, Math.round((value / max) * 100)) : 0;
  return (
    <div>
      <div className="flex justify-between gap-2 text-[14px]">
        <strong>{label}</strong>
        <span className="font-mono text-[13px]">{text}</span>
      </div>
      <div
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={max}
        aria-valuenow={value}
        className="mt-2 h-[7px] overflow-hidden rounded-pill bg-line"
      >
        <div
          className={`h-full ${pct >= 80 ? 'bg-amber' : 'bg-green'}`}
          style={{ width: `${pct}%` }}
        />
      </div>
    </div>
  );
}

function WaitPanel({
  workspaceId,
  run,
}: {
  workspaceId: string;
  run: BuildRun;
}) {
  const t = useTranslations('builds.run');
  if (run.status !== 'waiting') return null;
  const open = run.questions.filter((q) => q.open);
  const decision = run.decisions.find((d) => d.status === 'pending');
  const reason = run.waitReason ?? 'question';
  return (
    <section
      aria-label={t('needsYou')}
      className="flex flex-col gap-3 rounded-lg border-[1.5px] border-blue bg-blue-tint p-5"
    >
      <h2 className="text-[18px] font-black">{t(`wait.${reason}`)}</h2>
      {reason === 'question'
        ? open.map((q) => (
            <div key={q.id} className="flex flex-col gap-2.5">
              <div className="text-[15px]">
                <strong>{q.botName}:</strong>{' '}
                {q.question ? (
                  <MarkdownMessage
                    content={q.question}
                    className="mt-1 text-[15px] leading-[1.5]"
                  />
                ) : (
                  t('questionHidden')
                )}
              </div>
              {run.canDecide ? (
                <AnswerForm
                  workspaceId={workspaceId}
                  runId={run.id}
                  question={q}
                />
              ) : null}
            </div>
          ))
        : null}
      {reason === 'approval' && decision ? (
        <>
          <p className="text-[15px]">
            {decision.sha
              ? t('approveCommit', { sha: decision.sha.slice(0, 8) })
              : t('approveStep')}
          </p>
          {run.canDecide ? (
            <DecisionForm
              workspaceId={workspaceId}
              runId={run.id}
              decisionId={decision.id}
            />
          ) : (
            <p className="text-[14px] text-ink-2">{t('noRight')}</p>
          )}
        </>
      ) : null}
      {reason !== 'question' && reason !== 'approval' ? (
        <>
          <p className="text-[15px] text-ink-2">{t(`waitText.${reason}`)}</p>
          {run.canManage ? (
            <ResumeForm workspaceId={workspaceId} run={run} />
          ) : (
            <p className="text-[14px] text-ink-2">{t('noManage')}</p>
          )}
        </>
      ) : null}
    </section>
  );
}

/** One run: steps, gates with their evidence, what happened and who works (ADR-0070). */
export function BuildRunView({
  workspaceId,
  runId,
}: {
  workspaceId: string;
  runId: string;
}) {
  const t = useTranslations('builds.run');
  const tGate = useTranslations('builds.gates');
  const errors = useTranslations('errors');
  const format = useFormatter();
  const query = useBuildRun(workspaceId, runId);
  const [picked, setPicked] = useState<string | null>(null);
  if (query.isError) {
    return (
      <div className="mx-auto w-full max-w-[1360px] px-4 py-8 sm:px-6">
        <Alert>{errors(resolveErrorKey(query.error))}</Alert>
      </div>
    );
  }
  const run = query.data;
  if (!run) return null;
  const selected = picked ?? run.stepKey ?? run.steps[0]?.key ?? '';
  const step = run.steps.find((s) => s.key === selected);
  const gates = run.gates.filter((g) => g.step === selected);
  const results = run.results.filter((r) => r.step === selected);
  const botNames = new Map(run.bots.map((b) => [b.id, b.name]));
  const minutes = run.timeLimitMinutes ?? 0;
  const left = run.deadlineAt
    ? Math.max(
        0,
        Math.round((new Date(run.deadlineAt).getTime() - Date.now()) / 60000),
      )
    : minutes;
  return (
    <div className="mx-auto flex w-full max-w-[1360px] flex-col gap-6 px-4 py-8 sm:px-6">
      <div className="flex flex-col gap-1.5">
        <Link
          href="/builds"
          className="inline-flex min-h-[44px] items-center gap-2 self-start text-[15px] font-bold text-green-600"
        >
          <ArrowLeft className="h-4 w-4" aria-hidden="true" />
          {run.lineName}
        </Link>
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div className="flex min-w-0 flex-col gap-2">
            <h1 className="text-[28px] font-black leading-[1.15] tracking-[-0.01em] sm:text-[36px]">
              {run.issueTitle}
            </h1>
            <div className="flex flex-wrap items-center gap-x-3.5 gap-y-2 text-[14px] text-muted">
              <RunStatusChip run={run} />
              <a
                href={run.issueUrl}
                target="_blank"
                rel="noreferrer"
                className="font-mono text-[13px] text-green-600 underline-offset-2 hover:underline"
              >
                #{run.issueNumber}
              </a>
              {run.mergeRequestUrl ? (
                <a
                  href={run.mergeRequestUrl}
                  target="_blank"
                  rel="noreferrer"
                  className="font-mono text-[13px] text-green-600 underline-offset-2 hover:underline"
                >
                  {t('mergeRequest', { number: run.mergeRequest ?? 0 })}
                </a>
              ) : null}
              {run.headSha ? (
                <span className="font-mono text-[13px]">
                  {run.headSha.slice(0, 8)}
                </span>
              ) : null}
            </div>
          </div>
          <div className="flex flex-wrap gap-2.5">
            <Link
              href={`/team?group=${encodeURIComponent(run.conversationId)}`}
              className="inline-flex min-h-[44px] items-center gap-2 rounded-sm border-[1.5px] border-line bg-paper px-4 text-[15px] font-bold text-green-600 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              <MessageSquare className="h-4 w-4" aria-hidden="true" />
              {t('openChat')}
            </Link>
            {run.canManage && isActive(run) ? (
              <CancelButton workspaceId={workspaceId} runId={run.id} />
            ) : null}
          </div>
        </div>
      </div>
      <WaitPanel workspaceId={workspaceId} run={run} />
      {run.feedback && isActive(run) ? (
        <Alert title={t('lastCheck')}>
          <MarkdownMessage
            content={run.feedback}
            className="text-[14px] leading-[1.5]"
          />
        </Alert>
      ) : null}
      <nav aria-label={t('stepsAria')} className="flex flex-wrap gap-3">
        {run.steps.map((s, i) => {
          const on = s.key === selected;
          return (
            <button
              key={s.key}
              type="button"
              aria-pressed={on}
              onClick={() => setPicked(s.key)}
              className={`flex min-w-0 flex-[1_1_200px] gap-3 rounded-lg border-2 p-4 text-left focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${on ? 'border-green bg-mint-soft' : 'border-line bg-paper'}`}
            >
              <span
                className={`grid h-8 w-8 shrink-0 place-items-center rounded-sm font-black ${s.state === 'done' ? 'bg-mint text-dark' : s.state === 'current' ? 'bg-green-600 text-paper' : 'bg-line text-ink-2'}`}
              >
                {s.state === 'done' ? (
                  <Check className="h-4 w-4" aria-hidden="true" />
                ) : (
                  i + 1
                )}
              </span>
              <span className="min-w-0">
                <strong className="block text-[18px] font-black leading-[1.4]">
                  {s.name}
                </strong>
                <span className="block text-[14px] leading-[1.45] text-ink-2">
                  {t(`stepState.${s.state}`)}
                  {s.failures > 0
                    ? ` · ${t('failures', { count: s.failures, max: s.maxAttempts })}`
                    : ''}
                </span>
              </span>
            </button>
          );
        })}
      </nav>
      <div className="flex flex-wrap items-start gap-5">
        <div className="flex min-w-0 flex-[999_1_600px] flex-col gap-5">
          {run.parts.length > 0 && selected === run.stepKey ? (
            <Card className="overflow-hidden !p-0">
              <div className="px-6 pb-4 pt-5">
                <h2 className="text-[22px] font-black">
                  {t('parts', { count: run.parts.length })}
                </h2>
                <p className="text-[14px] text-muted">{t('partsHelp')}</p>
              </div>
              <ul>
                {run.parts.map((p) => (
                  <li
                    key={p.branch}
                    className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line px-6 py-3.5"
                  >
                    <span className="min-w-0 flex-[1_1_260px]">
                      <strong className="block leading-[1.45]">
                        {p.title}
                      </strong>
                      <span className="text-[14px] text-muted">
                        {p.botName ?? t('noBotYet')} ·{' '}
                        <span className="font-mono text-[13px]">
                          {p.branch}
                        </span>
                      </span>
                    </span>
                    <span
                      className={`inline-flex items-center rounded-pill border px-2.5 py-0.5 text-[13px] font-bold ${p.state === 'done' ? 'border-dark bg-dark text-paper' : p.state === 'working' ? 'border-mint-line bg-mint-soft text-green-600' : 'border-line bg-paper-2 text-muted'}`}
                    >
                      {t(`partState.${p.state}`)}
                    </span>
                  </li>
                ))}
              </ul>
            </Card>
          ) : null}
          <Card className="overflow-hidden !p-0">
            <div className="px-6 pb-4 pt-5">
              <h2 className="text-[22px] font-black">
                {t('gatesOf', { step: step?.name ?? '' })}
              </h2>
              <p className="text-[14px] text-muted">
                {gates.length === 0 ? t('gatesNotChecked') : t('gatesHelp')}
              </p>
            </div>
            <ul>
              {gates.map((g) => {
                const style = GATE_STYLE[g.status];
                const Icon = style.icon;
                return (
                  <li
                    key={g.type}
                    className={`flex items-start gap-3.5 border-t border-line px-6 py-3.5 ${style.row}`}
                  >
                    <span
                      className={`grid h-[26px] w-[26px] shrink-0 place-items-center rounded-xs ${style.box}`}
                    >
                      <Icon className="h-4 w-4" aria-hidden="true" />
                    </span>
                    <div className="min-w-0 flex-1">
                      <strong className="block text-[15px] leading-[1.6]">
                        {tGate(`${g.type}.label`)}
                      </strong>
                      <MarkdownMessage
                        content={g.detail}
                        className="text-[14px] leading-[1.45] text-muted"
                      />
                    </div>
                    <span
                      className={`shrink-0 text-[14px] font-bold ${style.text}`}
                    >
                      {t(`gateState.${g.status}`)}
                    </span>
                  </li>
                );
              })}
            </ul>
          </Card>
          {results.length > 0 ? (
            <Card className="flex flex-col gap-4 p-6">
              <h2 className="text-[22px] font-black">{t('results')}</h2>
              {results.map((r) => (
                <article
                  key={r.createdAt + r.botId}
                  className="flex flex-col gap-1.5 border-t border-line pt-3 first:border-t-0 first:pt-0"
                >
                  <p className="text-[14px] text-muted">
                    <strong className="text-ink">
                      {botNames.get(r.botId) ?? t('formerBot')}
                    </strong>{' '}
                    ·{' '}
                    {format.dateTime(new Date(r.createdAt), {
                      hour: '2-digit',
                      minute: '2-digit',
                    })}
                    {r.verdict ? ` · ${t(`verdict.${r.verdict}`)}` : ''}
                  </p>
                  <MarkdownMessage
                    content={r.summary}
                    className="text-[15px] leading-[1.55]"
                  />
                  {r.acceptanceCriteria && r.acceptanceCriteria.length > 0 ? (
                    <div className="mt-1 flex flex-col gap-1">
                      <h3 className="text-[14px] font-bold text-ink">
                        {t('acceptanceCriteria')}
                      </h3>
                      <ol className="ml-5 list-decimal space-y-1 text-[15px]">
                        {r.acceptanceCriteria.map((c) => (
                          <li key={c}>
                            <MarkdownMessage content={c} />
                          </li>
                        ))}
                      </ol>
                    </div>
                  ) : null}
                  {r.testPlan ? (
                    <div className="mt-1 flex flex-col gap-1">
                      <h3 className="text-[14px] font-bold text-ink">
                        {t('testPlan')}
                      </h3>
                      <MarkdownMessage
                        content={r.testPlan}
                        className="text-[15px] leading-[1.55]"
                      />
                    </div>
                  ) : null}
                </article>
              ))}
            </Card>
          ) : null}
          <Card className="flex flex-col gap-4 p-6">
            <h2 className="text-[22px] font-black">{t('happened')}</h2>
            <ol className="flex flex-col gap-3">
              {run.events.map((e, i) => (
                <li
                  key={`${e.createdAt}-${i}`}
                  className="flex gap-3.5 text-[15px] leading-[1.5]"
                >
                  <span className="w-[68px] shrink-0 whitespace-nowrap font-mono text-[13px] leading-[1.7] text-muted">
                    {format.dateTime(new Date(e.createdAt), {
                      hour: '2-digit',
                      minute: '2-digit',
                    })}
                  </span>
                  <div className="min-w-0 flex-1">
                    {e.text.includes('\n') ? (
                      <>
                        <strong className="block">{e.actor}</strong>
                        <MarkdownMessage
                          content={e.text}
                          className="mt-1 text-[14px] leading-[1.5]"
                        />
                      </>
                    ) : (
                      <>
                        <strong>{e.actor}</strong>{' '}
                        <MarkdownMessage
                          content={e.text}
                          className="inline [&>p]:my-0 [&>p]:inline"
                        />
                      </>
                    )}
                  </div>
                </li>
              ))}
            </ol>
          </Card>
        </div>
        <aside className="flex min-w-0 flex-[1_1_290px] flex-col gap-5">
          <Card className="flex flex-col gap-3.5 p-5">
            <h2 className="text-[18px] font-black">{t('thisRun')}</h2>
            {run.budgetMicros ? (
              <Meter
                label={t('budget')}
                value={run.spentMicros}
                max={run.budgetMicros}
                text={`${format.number(run.spentMicros / 1_000_000, { style: 'currency', currency: 'USD' })} / ${format.number(run.budgetMicros / 1_000_000, { style: 'currency', currency: 'USD' })}`}
              />
            ) : (
              <p className="text-[14px]">
                {t('spent', {
                  amount: format.number(run.spentMicros / 1_000_000, {
                    style: 'currency',
                    currency: 'USD',
                  }),
                })}
              </p>
            )}
            {minutes > 0 ? (
              <Meter
                label={t('time')}
                value={minutes - left}
                max={minutes}
                text={t('timeLeft', { minutes: left })}
              />
            ) : null}
            <p className="text-[14px] leading-[1.5] text-ink-2">
              {t('rulesFixed')}
            </p>
          </Card>
          <Card className="flex flex-col gap-3 p-5">
            <h2 className="text-[18px] font-black">{t('bots')}</h2>
            <ul className="flex flex-col gap-3">
              {run.bots.map((b) => (
                <li
                  key={b.id}
                  className="flex items-center gap-2.5 text-[15px]"
                >
                  <BotAvatar
                    seed={b.avatarSeed}
                    size={32}
                    mood={b.working ? 'action' : 'idle'}
                    decorative
                  />
                  <span className="min-w-0 flex-1 leading-[1.35]">
                    <strong>{b.name}</strong>
                    <span className="block text-[13px] text-muted">
                      {b.role}
                    </span>
                  </span>
                  <span
                    className={`text-[13px] font-bold ${b.working ? 'text-green-600' : 'text-muted'}`}
                  >
                    {b.working ? t('working') : t('idle')}
                  </span>
                </li>
              ))}
            </ul>
          </Card>
        </aside>
      </div>
    </div>
  );
}
