// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { ArrowRight, GitBranch } from 'lucide-react';
import { useTranslations } from 'next-intl';

import type { components } from '@/types/openapi.gen';

type ChatMessageGitChanges = components['schemas']['ChatMessageGitChanges'];
type GitFileStatus = components['schemas']['GitFileStatus'];

/** Returns STYLEGUIDE-compliant badge colors (no red anywhere). */
export function fileStatusBadgeStyle(status: GitFileStatus): string {
  switch (status) {
    case 'added':
      return 'border border-mint-line bg-mint-soft text-green-600';
    case 'modified':
      return 'border border-blue-line bg-blue-tint text-blue';
    case 'deleted':
      return 'border border-dashed border-amber-line bg-amber-tint text-amber';
    case 'renamed':
      return 'border border-line bg-paper-2 text-ink-2';
    case 'untracked':
      return 'border border-line-strong bg-paper-2 text-muted';
  }
}

/** Inline chat summary card showing files a bot changed during one turn. */
export function GitChangeCard({
  changes,
  botName,
  selectedFilePath,
  selectedSnapshotId,
  className = '',
  onInspect,
}: {
  changes: ChatMessageGitChanges;
  botName?: string;
  selectedFilePath?: string | null;
  selectedSnapshotId?: string | null;
  className?: string;
  onInspect?: (changes: ChatMessageGitChanges, filePath?: string) => void;
}) {
  const t = useTranslations('gitChanges');
  const isCardSelected = selectedSnapshotId === changes.snapshotId;
  const visibleFiles = changes.files.slice(0, 5);
  const remainingCount = Math.max(
    0,
    changes.filesChanged - visibleFiles.length,
  );

  return (
    <section
      aria-label={t('turnEyebrow')}
      className={`rounded-lg border border-line bg-paper p-3.5 shadow-card ${className}`.trim()}
    >
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-2.5">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <GitBranch
            className="h-4 w-4 shrink-0 text-green-600"
            aria-hidden="true"
          />
          <span className="font-mono text-[13px] font-bold text-ink">
            {botName ? `${botName} · ${changes.repoName}` : changes.repoName}
          </span>
          {changes.branch ? (
            <span className="rounded-xs border border-line bg-paper-2 px-2 py-0.5 font-mono text-[12px] text-ink-2">
              {changes.branch}
            </span>
          ) : null}
        </div>
        <div className="flex items-center gap-2 font-mono text-[13px] font-bold">
          <span className="text-green-600">+{changes.additions}</span>
          <span className="text-amber">−{changes.deletions}</span>
        </div>
      </div>

      {visibleFiles.length > 0 ? (
        <ul className="mt-2 flex flex-col gap-1">
          {visibleFiles.map((file) => {
            const active =
              isCardSelected &&
              selectedFilePath &&
              selectedFilePath === file.path;
            return (
              <li key={file.path}>
                <button
                  type="button"
                  onClick={() => onInspect?.(changes, file.path)}
                  className={`flex min-h-[44px] w-full items-center justify-between gap-2 rounded-xs px-2 py-1.5 text-left transition-colors duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                    active
                      ? 'border-l-[3px] border-l-green bg-mint-soft'
                      : 'hover:bg-paper-2'
                  }`}
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <span
                      className={`inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-xs px-1 font-mono text-[11px] font-bold ${fileStatusBadgeStyle(file.status)}`}
                      aria-label={t(`status.${file.status}`)}
                    >
                      {t(`statusShort.${file.status}`)}
                    </span>
                    <span className="truncate font-mono text-[13px] text-ink">
                      {file.path}
                    </span>
                  </span>
                  <span className="shrink-0 font-mono text-[12px] font-bold">
                    {file.additions > 0 ? (
                      <span className="text-green-600">+{file.additions}</span>
                    ) : null}
                    {file.deletions > 0 ? (
                      <span className="ml-1.5 text-amber">
                        −{file.deletions}
                      </span>
                    ) : null}
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
      ) : null}

      <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2.5">
        <span className="text-[13px] text-muted">
          {t('filesChangedCount', { count: changes.filesChanged })}
          {remainingCount > 0
            ? ` · ${t('moreFiles', { count: remainingCount })}`
            : ''}
        </span>
        <button
          type="button"
          onClick={() => onInspect?.(changes, visibleFiles[0]?.path)}
          className="inline-flex min-h-[44px] items-center gap-1.5 rounded-sm border border-line bg-paper px-3.5 text-[14px] font-bold text-green-600 transition duration-150 hover:border-green-light hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
        >
          <span>{t('viewDiff')}</span>
          <ArrowRight className="h-4 w-4 shrink-0" aria-hidden="true" />
        </button>
      </div>
    </section>
  );
}
