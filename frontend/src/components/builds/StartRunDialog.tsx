// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useTranslations } from 'next-intl';
import { useRouter } from 'next/navigation';
import { useState } from 'react';

import { Alert, Button, Input, ModalDialog } from '@/components/ui';
import { resolveErrorKey } from '@/lib/errors';

import {
  type BuildLine,
  startRun,
  useBuildsRefresh,
  useLineIssues,
} from './useBuilds';

/** Picks an open issue of the line's repository and starts a run for it. */
export function StartRunDialog({
  workspaceId,
  line,
  open,
  onClose,
}: {
  workspaceId: string;
  line: BuildLine;
  open: boolean;
  onClose: () => void;
}) {
  const t = useTranslations('builds.startRun');
  const errors = useTranslations('errors');
  const actions = useTranslations('actions');
  const router = useRouter();
  const refresh = useBuildsRefresh(workspaceId);
  const [query, setQuery] = useState('');
  const [picked, setPicked] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const issues = useLineIssues(workspaceId, line.id, query, open);

  async function start() {
    if (picked === null) return;
    setBusy(true);
    setError(null);
    try {
      const run = await startRun(workspaceId, line.id, picked);
      await refresh();
      onClose();
      router.push(`/builds/runs/${run.id}`);
    } catch (err) {
      setError(errors(resolveErrorKey(err)));
    } finally {
      setBusy(false);
    }
  }

  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title={t('title', { line: line.name })}
      subtitle={line.projectPath}
      closeLabel={actions('close')}
    >
      <div className="flex flex-col gap-4">
        <Input
          label={t('search')}
          type="search"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        {issues.isError ? (
          <Alert>{errors(resolveErrorKey(issues.error))}</Alert>
        ) : null}
        {issues.isPending ? (
          <p className="text-[14px] text-muted">{actions('loading')}</p>
        ) : null}
        {issues.data && issues.data.issues.length === 0 ? (
          <p className="text-[14px] text-ink-2">{t('none')}</p>
        ) : null}
        <fieldset className="flex max-h-[360px] flex-col overflow-y-auto rounded-md border border-line">
          <legend className="sr-only">{t('legend')}</legend>
          {issues.data?.issues.map((issue) => (
            <label
              key={issue.number}
              className={`flex min-h-[44px] cursor-pointer items-start gap-3 border-b border-line px-4 py-3 last:border-b-0 ${picked === issue.number ? 'bg-mint-soft' : 'bg-paper'}`}
            >
              <input
                type="radio"
                name="issue"
                className="mt-1 h-4 w-4 accent-green-600"
                checked={picked === issue.number}
                onChange={() => setPicked(issue.number)}
              />
              <span className="min-w-0">
                <strong className="block leading-[1.45]">{issue.title}</strong>
                <span className="font-mono text-[13px] text-muted">
                  #{issue.number}
                  {issue.labels.length > 0
                    ? ` · ${issue.labels.join(', ')}`
                    : ''}
                </span>
              </span>
            </label>
          ))}
        </fieldset>
        {error ? <Alert>{error}</Alert> : null}
        <div className="flex justify-end gap-2.5">
          <Button variant="secondary" onClick={onClose}>
            {actions('cancel')}
          </Button>
          <Button
            disabled={picked === null || busy}
            arrow
            onClick={() => void start()}
          >
            {busy ? t('starting') : t('start')}
          </Button>
        </div>
      </div>
    </ModalDialog>
  );
}
