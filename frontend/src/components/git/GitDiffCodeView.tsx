// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Check, Copy } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useMemo, useState } from 'react';

import {
  type DiffLine,
  type ParsedFileDiff,
  parseUnifiedDiff,
  toSplitRows,
} from '@/components/git/diffParser';
import { fileStatusBadgeStyle } from '@/components/git/GitChangeCard';
import type { components } from '@/types/openapi.gen';

type GitFileSummary = components['schemas']['GitFileSummary'];

function lineSurfaceClass(type: DiffLine['type'] | undefined): string {
  switch (type) {
    case 'add':
      return 'bg-[#5eab60]/15 text-mint';
    case 'del':
      return 'bg-[#f0b46a]/12 text-amber-on-dark';
    default:
      return 'text-on-dark';
  }
}

function linePrefix(type: DiffLine['type'] | undefined): string {
  switch (type) {
    case 'add':
      return '+';
    case 'del':
      return '−';
    default:
      return ' ';
  }
}

/**
 * Dark `terminal` (`#14201a`) code diff surface supporting unified and split modes
 * while strictly adhering to bot.Box's zero-red amber deletion palette.
 */
export function GitDiffCodeView({
  diffText,
  selectedFile,
  mode = 'unified',
  beforeLabel,
  afterLabel,
  compact = false,
  showHeader = true,
}: {
  diffText: string;
  selectedFile?: GitFileSummary | null;
  mode?: 'unified' | 'split';
  beforeLabel?: string;
  afterLabel?: string;
  compact?: boolean;
  showHeader?: boolean;
}) {
  const t = useTranslations('gitChanges');
  const [copied, setCopied] = useState(false);

  const parsedFiles = useMemo(() => parseUnifiedDiff(diffText), [diffText]);
  const activeParsed: ParsedFileDiff | undefined = useMemo(() => {
    if (!selectedFile) {
      return parsedFiles[0];
    }
    return (
      parsedFiles.find((f) => f.path === selectedFile.path) ??
      parsedFiles.find((f) => f.oldPath === selectedFile.oldPath)
    );
  }, [parsedFiles, selectedFile]);

  const handleCopyPath = async () => {
    const pathToCopy = selectedFile?.path ?? activeParsed?.path;
    if (
      !pathToCopy ||
      typeof navigator === 'undefined' ||
      !navigator.clipboard
    ) {
      return;
    }
    try {
      await navigator.clipboard.writeText(pathToCopy);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      // Clipboard permissions vary in headless browsers; fail silently.
    }
  };

  const displayPath = selectedFile?.path ?? activeParsed?.path ?? '';
  const isBinary = Boolean(selectedFile?.binary || activeParsed?.binary);
  const isTruncated = Boolean(
    selectedFile?.truncated || activeParsed?.truncated,
  );
  const hunks = activeParsed?.hunks ?? [];

  return (
    <div className="overflow-hidden rounded-md border border-dark bg-terminal text-on-dark">
      {showHeader ? (
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-dark bg-dark-2 px-3.5 py-2.5">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="truncate font-mono text-[13px] font-bold text-paper">
              {displayPath}
            </span>
            {selectedFile ? (
              <>
                <span
                  className={`rounded-xs px-2 py-0.5 text-[12px] font-bold ${fileStatusBadgeStyle(selectedFile.status)}`}
                >
                  {t(`status.${selectedFile.status}`)}
                </span>
                <span className="font-mono text-[12px] font-bold text-green-light">
                  +{selectedFile.additions}
                </span>
                <span className="font-mono text-[12px] font-bold text-amber-on-dark">
                  −{selectedFile.deletions}
                </span>
              </>
            ) : null}
          </div>
          {displayPath ? (
            <button
              type="button"
              onClick={() => void handleCopyPath()}
              className="inline-flex min-h-[44px] items-center gap-1.5 rounded-sm border border-paper/25 px-3 text-[13px] font-bold text-on-dark transition hover:bg-dark focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              {copied ? (
                <Check
                  className="h-4 w-4 text-green-light"
                  aria-hidden="true"
                />
              ) : (
                <Copy className="h-4 w-4" aria-hidden="true" />
              )}
              <span>{copied ? t('copied') : t('copyPath')}</span>
            </button>
          ) : null}
        </div>
      ) : null}

      {selectedFile?.oldPath && selectedFile.oldPath !== selectedFile.path ? (
        <div className="border-b border-dark bg-dark-2/70 px-3.5 py-1.5 font-mono text-[12px] text-on-dark-muted">
          {t('renamedFrom', { oldPath: selectedFile.oldPath })}
        </div>
      ) : null}

      {isTruncated ? (
        <div className="border-b border-dark bg-amber-tint/10 px-3.5 py-2 text-[13px] text-amber-on-dark">
          {t('truncatedBanner')}
        </div>
      ) : null}

      {isBinary ? (
        <div className="px-4 py-6 text-[13px] text-on-dark-muted">
          {t('binaryNotice')}
        </div>
      ) : hunks.length === 0 ? (
        <div className="px-4 py-6 text-[13px] text-on-dark-muted">
          {t('emptyDiff')}
        </div>
      ) : mode === 'split' ? (
        <div className="overflow-x-auto font-mono text-[13px] leading-[1.55]">
          <div className="grid min-w-[720px] grid-cols-2 border-b border-dark bg-dark-2/60 text-[12px] font-bold text-on-dark-muted">
            <div className="border-r border-dark px-3 py-2">
              {beforeLabel ?? t('beforeHeader', { ref: 'HEAD~1' })}
            </div>
            <div className="px-3 py-2">
              {afterLabel ?? t('afterHeader', { label: t('afterCurrent') })}
            </div>
          </div>
          {hunks.map((hunk, hIdx) => (
            <div key={`${hIdx}-${hunk.header}`} className="min-w-[720px]">
              <div className="border-y border-dark bg-dark-2/80 px-3 py-1 text-[12px] text-hex-1">
                {hunk.header}
              </div>
              {toSplitRows(hunk).map((row, rIdx) => (
                <div
                  key={`${hIdx}-${rIdx}`}
                  className="grid grid-cols-2 border-b border-dark/40"
                >
                  <div
                    className={`flex min-w-0 border-r border-dark px-2 py-0.5 ${
                      row.left
                        ? lineSurfaceClass(row.left.type)
                        : 'bg-dark-2/25'
                    }`}
                  >
                    <span className="w-10 shrink-0 select-none pr-2 text-right text-on-dark-muted">
                      {row.left?.oldLine ?? ''}
                    </span>
                    <span className="w-4 shrink-0 select-none">
                      {row.left ? linePrefix(row.left.type) : ''}
                    </span>
                    <span className="whitespace-pre">
                      {row.left?.content ?? ''}
                    </span>
                  </div>
                  <div
                    className={`flex min-w-0 px-2 py-0.5 ${
                      row.right
                        ? lineSurfaceClass(row.right.type)
                        : 'bg-dark-2/25'
                    }`}
                  >
                    <span className="w-10 shrink-0 select-none pr-2 text-right text-on-dark-muted">
                      {row.right?.newLine ?? ''}
                    </span>
                    <span className="w-4 shrink-0 select-none">
                      {row.right ? linePrefix(row.right.type) : ''}
                    </span>
                    <span className="whitespace-pre">
                      {row.right?.content ?? ''}
                    </span>
                  </div>
                </div>
              ))}
            </div>
          ))}
        </div>
      ) : (
        <div
          className={`overflow-x-auto font-mono ${compact ? 'text-[12px]' : 'text-[13px]'} leading-[1.55]`}
        >
          {hunks.map((hunk, hIdx) => (
            <div key={`${hIdx}-${hunk.header}`} className="min-w-max">
              <div className="border-y border-dark bg-dark-2/80 px-3 py-1 text-[12px] text-hex-1">
                {hunk.header}
              </div>
              {hunk.lines.map((line, lIdx) => (
                <div
                  key={`${hIdx}-${lIdx}`}
                  className={`flex px-2 py-0.5 ${lineSurfaceClass(line.type)}`}
                >
                  {!compact ? (
                    <span className="w-10 shrink-0 select-none pr-2 text-right text-on-dark-muted">
                      {line.oldLine ?? ''}
                    </span>
                  ) : null}
                  <span className="w-10 shrink-0 select-none pr-2 text-right text-on-dark-muted">
                    {line.newLine ?? line.oldLine ?? ''}
                  </span>
                  <span className="w-4 shrink-0 select-none">
                    {linePrefix(line.type)}
                  </span>
                  <span className="whitespace-pre">{line.content}</span>
                </div>
              ))}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
