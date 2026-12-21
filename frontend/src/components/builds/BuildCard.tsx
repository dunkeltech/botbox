// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useTranslations } from 'next-intl';
import Link from 'next/link';

import { MarkdownMessage } from '@/components/chat/MarkdownMessage';

import { AnswerForm, DecisionForm } from './BuildActions';
import { type ChatMessageBuildCard, useBuildRun } from './useBuilds';

/**
 * A question of a bot or an approval request of a build run in the chat
 * (ADR-0070). It reads the current state from the run, so a decision made
 * elsewhere shows here too.
 */
export function BuildCard({
  workspaceId,
  card,
  content,
  className = '',
}: {
  workspaceId: string;
  card: ChatMessageBuildCard;
  content: string;
  className?: string;
}) {
  const t = useTranslations('builds.card');
  const run = useBuildRun(workspaceId, card.runId);
  const question = card.questionId
    ? run.data?.questions.find((q) => q.id === card.questionId)
    : undefined;
  const decision = card.decisionId
    ? run.data?.decisions.find((d) => d.id === card.decisionId)
    : undefined;
  const pending =
    card.type === 'question'
      ? !!question?.open
      : decision?.status === 'pending';
  const canDecide = !!run.data?.canDecide && run.data.status !== 'cancelled';
  let state: string | null = null;
  if (card.type === 'question' && question && !question.open) {
    state = question.answer
      ? t('answered', {
          name: question.answeredByName ?? '',
          answer: question.answer,
        })
      : t('answeredHidden');
  } else if (
    card.type === 'approval' &&
    decision &&
    decision.status !== 'pending'
  ) {
    state = t(`decision.${decision.status}`, {
      name: decision.decidedByName ?? '',
    });
  }
  return (
    <section
      aria-label={
        card.type === 'question' ? t('questionAria') : t('approvalAria')
      }
      className={`flex max-w-[620px] flex-col gap-3.5 rounded-lg border-[1.5px] p-[18px] ${pending ? (card.type === 'question' ? 'border-blue bg-blue-tint' : 'border-dashed border-amber-line bg-amber-tint') : 'border-mint-line bg-mint-soft'} ${className}`.trim()}
    >
      <div>
        <p
          className={`text-[13px] font-bold ${pending ? (card.type === 'question' ? 'text-blue' : 'text-amber') : 'text-green-600'}`}
        >
          {card.type === 'question'
            ? pending
              ? t('questionOpen')
              : t('questionDone')
            : pending
              ? t('approvalOpen')
              : t('approvalDone')}
        </p>
        <MarkdownMessage
          content={question?.question ?? content}
          className="mt-0.5 text-[15px] font-bold leading-[1.45]"
        />
      </div>
      {pending && canDecide && question && card.type === 'question' ? (
        <AnswerForm
          workspaceId={workspaceId}
          runId={card.runId}
          question={question}
        />
      ) : null}
      {pending && canDecide && decision && card.type === 'approval' ? (
        <DecisionForm
          workspaceId={workspaceId}
          runId={card.runId}
          decisionId={decision.id}
        />
      ) : null}
      {pending && !canDecide && run.data ? (
        <p className="text-[14px] text-ink-2">{t('noRight')}</p>
      ) : null}
      {state ? (
        <p role="status" className="text-[15px]">
          {state}
        </p>
      ) : null}
      <Link
        href={`/builds/runs/${card.runId}`}
        className="self-start text-[14px] font-bold text-green-600 underline-offset-2 hover:underline"
      >
        {t('openRun')}
      </Link>
    </section>
  );
}
