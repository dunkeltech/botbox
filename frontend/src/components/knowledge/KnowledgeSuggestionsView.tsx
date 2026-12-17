// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { ArrowLeft } from 'lucide-react';
import Link from 'next/link';
import { useState } from 'react';
import { useTranslations } from 'next-intl';

import { KnowledgeSuggestionCard } from '@/components/knowledge/KnowledgeSuggestionCard';
import {
  type KnowledgeBotPolicy,
  type KnowledgeSuggestion,
  knowledgeURL,
  useKnowledgeAction,
  useKnowledgeList,
  useKnowledgeSuggestions,
} from '@/components/knowledge/useKnowledge';
import { Alert, Button, Card, RadioCardGroup } from '@/components/ui';
import { requestJson } from '@/lib/api-client';
import { canManageKnowledge } from '@/lib/rbac';
import type { WorkspaceRole } from '@/types/api';

const NO_FILTER = { query: '', author: 'all', tag: '' } as const;

/** Review page for suggestions from bots, with the bot policy next to it. */
export function KnowledgeSuggestionsView({
  workspaceId,
  role,
}: {
  workspaceId: string;
  role: WorkspaceRole;
}) {
  const t = useTranslations('knowledge.suggestion');
  const tKnowledge = useTranslations('knowledge');
  const tActions = useTranslations('actions');
  const tErrors = useTranslations('errors');
  const suggestions = useKnowledgeSuggestions(workspaceId);
  const list = useKnowledgeList(workspaceId, NO_FILTER);
  const policyAction = useKnowledgeAction(workspaceId);
  // Decided cards stay on the page with Undo until the person leaves it.
  const [decided, setDecided] = useState<KnowledgeSuggestion[]>([]);

  const policy = list.data?.pages[0]?.summary.botPolicy;
  const open = (suggestions.data?.suggestions ?? []).filter(
    (item) => !decided.some((done) => done.id === item.id),
  );
  const cards = [...open, ...decided].sort((a, b) =>
    b.createdAt.localeCompare(a.createdAt),
  );

  function remember(updated: KnowledgeSuggestion | null) {
    if (!updated) {
      // Conflict: the entry or the suggestion changed. Show what is true now.
      void suggestions.refetch();
      return;
    }
    setDecided((current) => [
      ...current.filter((item) => item.id !== updated.id),
      ...(updated.status === 'pending' ? [] : [updated]),
    ]);
  }

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-col items-start gap-1.5">
        <Link
          href="/knowledge"
          className="inline-flex min-h-[44px] items-center gap-2 text-[15px] font-bold text-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
        >
          <ArrowLeft className="h-[17px] w-[17px]" aria-hidden="true" />
          {tKnowledge('back')}
        </Link>
        <h1 className="text-[32px] font-black leading-[1.15] tracking-[-0.01em] text-ink sm:text-[44px]">
          {t('title')}
        </h1>
        <p role="status" className="text-[16px] text-ink-2">
          {suggestions.isPending
            ? tActions('loading')
            : t('count', { count: open.length })}
        </p>
      </header>

      <div className="flex flex-wrap items-start gap-5">
        <div className="flex w-full min-w-0 flex-col gap-5 lg:w-auto lg:flex-[999_1_560px]">
          {suggestions.isError ? (
            <Alert
              tone="warning"
              action={
                <Button
                  variant="secondary"
                  onClick={() => void suggestions.refetch()}
                >
                  {tKnowledge('retry')}
                </Button>
              }
            >
              {t('loadFailed')}
            </Alert>
          ) : null}
          {cards.map((item) => (
            <KnowledgeSuggestionCard
              key={item.id}
              workspaceId={workspaceId}
              suggestion={item}
              onChanged={remember}
            />
          ))}
          {suggestions.data && cards.length === 0 ? (
            <Card className="p-7">
              <p className="max-w-[560px] text-[16px] leading-[1.6] text-ink-2">
                {t('empty')}
              </p>
            </Card>
          ) : null}
        </div>

        <aside
          aria-label={t('policyTitle')}
          className="w-full min-w-0 lg:w-auto lg:flex-[1_1_320px]"
        >
          <Card className="flex flex-col gap-3.5 p-5">
            {policyAction.errorKey ? (
              <Alert tone="warning">{tErrors(policyAction.errorKey)}</Alert>
            ) : null}
            <RadioCardGroup<KnowledgeBotPolicy>
              legend={t('policyTitle')}
              name="knowledge-policy"
              stacked
              value={policy ?? 'suggest'}
              disabled={
                !canManageKnowledge(role) || !policy || policyAction.busy
              }
              onChange={(next) =>
                void policyAction.run(() =>
                  requestJson<void>(knowledgeURL(workspaceId, '/policy'), {
                    method: 'PUT',
                    body: { botPolicy: next },
                  }),
                )
              }
              options={[
                {
                  value: 'suggest',
                  title: t('policySuggest'),
                  description: t('policySuggestHelp'),
                },
                {
                  value: 'add_new',
                  title: t('policyAddNew'),
                  description: t('policyAddNewHelp'),
                },
              ]}
            />
            <p className="text-[14px] leading-[1.5] text-muted">
              {t('policyRisk')}
            </p>
            {canManageKnowledge(role) ? null : (
              <p className="text-[14px] leading-[1.5] text-muted">
                {t('policyRole')}
              </p>
            )}
          </Card>
        </aside>
      </div>
    </div>
  );
}
