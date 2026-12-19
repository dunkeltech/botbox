// SPDX-License-Identifier: AGPL-3.0-only

import Link from 'next/link';
import { useTranslations } from 'next-intl';

import { Alert } from '@/components/ui';

/**
 * Non-blocking amber notice on a bot's pages when settled usage records have
 * an unknown cost awaiting owner/admin reconciliation.
 */
export function UnresolvedUsageNotice({
  count,
  canManageBudgets,
}: {
  count: number;
  canManageBudgets: boolean;
}) {
  const t = useTranslations('workspace.unresolvedUsage');
  return (
    <Alert tone="warning">
      <span>{t('notice', { count })}</span>{' '}
      {canManageBudgets ? (
        <Link
          href="/settings/budgets#subscription-reconciliation"
          className="inline-flex min-h-[44px] items-center font-bold underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-green"
        >
          {t('openSettings')}
        </Link>
      ) : (
        <span>{t('askAdmin')}</span>
      )}
    </Alert>
  );
}
