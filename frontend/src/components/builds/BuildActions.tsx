// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useQueryClient } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { useState } from 'react';

import { Alert, Button, Input, Textarea } from '@/components/ui';
import { resolveErrorKey } from '@/lib/errors';

import { type BuildRun, runAction } from './useBuilds';

type Question = BuildRun['questions'][number];

function useRunAction(workspaceId: string, runId: string) {
  const client = useQueryClient();
  const errors = useTranslations('errors');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  async function act(path: string, body?: unknown) {
    setBusy(true);
    setError(null);
    try {
      await runAction(workspaceId, runId, path, body);
      await client.invalidateQueries({ queryKey: ['build-runs', workspaceId] });
    } catch (err) {
      setError(errors(resolveErrorKey(err)));
    } finally {
      setBusy(false);
    }
  }
  return { busy, error, act };
}

/** Answers the question of a bot with an option or in own words. */
export function AnswerForm({
  workspaceId,
  runId,
  question,
}: {
  workspaceId: string;
  runId: string;
  question: Question;
}) {
  const t = useTranslations('builds.answer');
  const { busy, error, act } = useRunAction(workspaceId, runId);
  const [own, setOwn] = useState('');
  const answer = (text: string) =>
    act(`/questions/${encodeURIComponent(question.id)}/answer`, {
      answer: text,
    });
  return (
    <div className="flex flex-col gap-3">
      {(question.options ?? []).length > 0 ? (
        <div
          className="flex flex-col gap-2"
          role="group"
          aria-label={t('options')}
        >
          {(question.options ?? []).map((option) => (
            <button
              key={option}
              type="button"
              disabled={busy}
              onClick={() => void answer(option)}
              className="min-h-[48px] rounded-sm border-[1.5px] border-line-strong bg-paper px-3.5 py-2 text-left text-[15px] font-bold transition duration-150 hover:border-green-light hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green disabled:cursor-not-allowed"
            >
              {option}
            </button>
          ))}
        </div>
      ) : null}
      <form
        className="flex flex-wrap items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          if (own.trim()) void answer(own.trim());
        }}
      >
        <div className="min-w-0 flex-[1_1_220px]">
          <Input
            label={t('own')}
            value={own}
            maxLength={2000}
            onChange={(e) => setOwn(e.target.value)}
          />
        </div>
        <Button type="submit" disabled={busy || !own.trim()}>
          {t('send')}
        </Button>
      </form>
      {error ? <Alert>{error}</Alert> : null}
    </div>
  );
}

/** Approves or rejects the current commit of a step. */
export function DecisionForm({
  workspaceId,
  runId,
  decisionId,
}: {
  workspaceId: string;
  runId: string;
  decisionId: string;
}) {
  const t = useTranslations('builds.decide');
  const { busy, error, act } = useRunAction(workspaceId, runId);
  const [rejecting, setRejecting] = useState(false);
  const [comment, setComment] = useState('');
  const decide = (approve: boolean) =>
    act(`/decisions/${encodeURIComponent(decisionId)}`, {
      approve,
      comment: comment.trim(),
    });
  return (
    <div className="flex flex-col gap-3">
      {rejecting ? (
        <Textarea
          label={t('comment')}
          value={comment}
          rows={3}
          maxLength={2000}
          helperText={t('commentHelp')}
          onChange={(e) => setComment(e.target.value)}
        />
      ) : null}
      <div className="flex flex-wrap gap-2.5">
        {rejecting ? (
          <>
            <Button disabled={busy} onClick={() => void decide(false)}>
              {t('sendBack')}
            </Button>
            <Button variant="secondary" onClick={() => setRejecting(false)}>
              {t('keep')}
            </Button>
          </>
        ) : (
          <>
            <Button disabled={busy} onClick={() => void decide(true)}>
              {t('approve')}
            </Button>
            <Button
              variant="secondary"
              disabled={busy}
              onClick={() => setRejecting(true)}
            >
              {t('reject')}
            </Button>
          </>
        )}
      </div>
      {error ? <Alert>{error}</Alert> : null}
    </div>
  );
}

/** Lets a waiting run continue, with a new budget when it ran out. */
export function ResumeForm({
  workspaceId,
  run,
}: {
  workspaceId: string;
  run: BuildRun;
}) {
  const t = useTranslations('builds.resume');
  const { busy, error, act } = useRunAction(workspaceId, run.id);
  const [budget, setBudget] = useState(() =>
    String(Math.ceil((run.spentMicros * 2) / 1_000_000) || 10),
  );
  if (run.waitReason === 'budget') {
    const micros = Math.round(Number(budget) * 1_000_000);
    return (
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-end gap-2.5">
          <div className="min-w-0 flex-[1_1_180px]">
            <Input
              label={t('budget')}
              type="number"
              min={0}
              step="0.01"
              value={budget}
              onChange={(e) => setBudget(e.target.value)}
            />
          </div>
          <Button
            disabled={busy || !(micros > run.spentMicros)}
            onClick={() => void act('/resume', { budgetMicros: micros })}
          >
            {t('raise')}
          </Button>
          <Button
            variant="secondary"
            disabled={busy}
            onClick={() => void act('/resume', { removeBudget: true })}
          >
            {t('remove')}
          </Button>
        </div>
        {error ? <Alert>{error}</Alert> : null}
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-3">
      <Button
        className="self-start"
        disabled={busy}
        onClick={() => void act('/resume', {})}
      >
        {t(`action.${run.waitReason ?? 'attempts'}`)}
      </Button>
      {error ? <Alert>{error}</Alert> : null}
    </div>
  );
}

/** Cancels a run after a second click. */
export function CancelButton({
  workspaceId,
  runId,
}: {
  workspaceId: string;
  runId: string;
}) {
  const t = useTranslations('builds.cancel');
  const { busy, error, act } = useRunAction(workspaceId, runId);
  const [sure, setSure] = useState(false);
  return (
    <span className="flex flex-col gap-2">
      <span className="flex flex-wrap gap-2.5">
        {sure ? (
          <>
            <Button disabled={busy} onClick={() => void act('/cancel')}>
              {t('confirm')}
            </Button>
            <Button variant="secondary" onClick={() => setSure(false)}>
              {t('keep')}
            </Button>
          </>
        ) : (
          <Button variant="secondary" onClick={() => setSure(true)}>
            {t('cancel')}
          </Button>
        )}
      </span>
      {error ? <Alert>{error}</Alert> : null}
    </span>
  );
}
