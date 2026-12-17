// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { User } from 'lucide-react';
import { useFormatter, useTranslations } from 'next-intl';

import { initials } from '@/components/team/text';
import { diffLines } from '@/components/knowledge/textDiff';
import type { KnowledgeAuthor } from '@/components/knowledge/useKnowledge';
import { BotAvatar } from '@/components/ui';

/** Returns the display name, also for deleted bots and former members. */
export function useAuthorName(): (author: KnowledgeAuthor) => string {
  const t = useTranslations('knowledge');
  return (author) =>
    author.name ??
    (author.type === 'bot' ? t('deletedBot') : t('formerMember'));
}

/** Robot avatar for bots, initials for people. Decorative: the name is next to it. */
export function AuthorFace({
  author,
  size,
}: {
  author: KnowledgeAuthor;
  size: number;
}) {
  if (author.type === 'bot' && author.avatarSeed) {
    return <BotAvatar seed={author.avatarSeed} size={size} decorative />;
  }
  return (
    <span
      aria-hidden="true"
      className={`grid shrink-0 place-items-center rounded-xs font-black leading-none text-paper ${
        author.name ? 'bg-dark' : 'bg-muted'
      }`}
      style={{ width: size, height: size, fontSize: Math.round(size * 0.38) }}
    >
      {author.name ? (
        initials(author.name)
      ) : (
        <User style={{ width: size * 0.6, height: size * 0.6 }} />
      )}
    </span>
  );
}

/** Short date with the full time on hover. */
export function KnowledgeDate({ iso }: { iso: string }) {
  const format = useFormatter();
  const date = new Date(iso);
  return (
    <time
      dateTime={iso}
      title={format.dateTime(date, { dateStyle: 'full', timeStyle: 'short' })}
    >
      {format.dateTime(date, {
        month: 'short',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit',
      })}
    </time>
  );
}

/** Line comparison. Signs and hidden words carry the meaning, not only colour. */
export function TextDiff({ before, after }: { before: string; after: string }) {
  const t = useTranslations('knowledge');
  return (
    <div className="overflow-hidden rounded-sm border border-line text-[15px] leading-[1.6]">
      {diffLines(before, after).map((line, index) => (
        <div
          key={index}
          className={`flex gap-3 px-3.5 py-1.5 ${
            line.type === 'added'
              ? 'bg-mint text-ink'
              : line.type === 'removed'
                ? 'bg-amber-tint text-amber'
                : 'bg-paper text-ink'
          }`}
        >
          <span aria-hidden="true" className="w-3 shrink-0 font-mono font-bold">
            {line.type === 'added' ? '+' : line.type === 'removed' ? '−' : ''}
          </span>
          <span
            className={`min-w-0 whitespace-pre-wrap break-words ${
              line.type === 'removed' ? 'line-through' : ''
            }`}
          >
            {line.type === 'same' ? null : (
              <span className="sr-only">
                {line.type === 'added' ? t('diffAdded') : t('diffRemoved')}
              </span>
            )}
            {line.text || ' '}
          </span>
        </div>
      ))}
    </div>
  );
}
