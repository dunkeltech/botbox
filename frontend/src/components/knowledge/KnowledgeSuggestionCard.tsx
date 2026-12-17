// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { BookOpen, Pencil } from 'lucide-react';
import Link from 'next/link';
import { useState } from 'react';
import { useTranslations } from 'next-intl';

import { MarkdownMessage } from '@/components/chat/MarkdownMessage';
import {
  AuthorFace,
  KnowledgeDate,
  TextDiff,
  useAuthorName,
} from '@/components/knowledge/KnowledgeParts';
import {
  type KnowledgeSuggestion,
  knowledgeURL,
  useKnowledgeAction,
} from '@/components/knowledge/useKnowledge';
import { Alert, Button, Input, Textarea } from '@/components/ui';
import { requestJson } from '@/lib/api-client';

/**
 * Suggestion from a bot with the decision. The chat and the review page use the
 * same card. `onChanged` runs after every answer of the server, also after a
 * conflict, so the caller can load the current state.
 */
export function KnowledgeSuggestionCard({
  workspaceId,
  suggestion,
  inChat = false,
  onChanged,
  className = '',
}: {
  workspaceId: string;
  suggestion: KnowledgeSuggestion;
  inChat?: boolean;
  onChanged?: (updated: KnowledgeSuggestion | null) => Promise<void> | void;
  className?: string;
}) {
  const t = useTranslations('knowledge.suggestion');
  const tErrors = useTranslations('errors');
  const authorName = useAuthorName();
  const { run, busy, errorKey } = useKnowledgeAction(workspaceId);
  const [editing, setEditing] = useState(false);
  const [title, setTitle] = useState(suggestion.title);
  const [content, setContent] = useState(suggestion.content);

  const { status, entry, isNew } = suggestion;
  const pending = status === 'pending';
  const bot = authorName(suggestion.bot);
  const tagsChanged =
    !isNew && entry && entry.tags.join() !== suggestion.tags.join();

  async function send(action: 'approve' | 'decline' | 'undo', body?: unknown) {
    const updated = await run(() =>
      requestJson<KnowledgeSuggestion>(
        knowledgeURL(
          workspaceId,
          `/suggestions/${encodeURIComponent(suggestion.id)}/${action}`,
        ),
        { method: 'POST', body },
      ),
    );
    if (updated) setEditing(false);
    await onChanged?.(updated);
  }

  function approve() {
    void send('approve', {
      // The API refuses the approval if the entry has changed since then.
      ...(!isNew && entry ? { entryVersion: entry.version } : {}),
      ...(editing ? { title: title.trim(), content: content.trim() } : {}),
    });
  }

  const source =
    suggestion.conversationType === 'group'
      ? `/team?group=${encodeURIComponent(suggestion.conversationId)}`
      : `/team?dm=${encodeURIComponent(suggestion.bot.id)}`;
  const decider = suggestion.decidedBy ? authorName(suggestion.decidedBy) : '';
  const result =
    status === 'declined'
      ? t('declined', { name: decider })
      : suggestion.publishedByPolicy
        ? t('published', { bot })
        : t('approved', { name: decider });

  return (
    <article
      aria-label={t('aria', { title: suggestion.title })}
      aria-busy={busy || undefined}
      className={`flex flex-col gap-4 rounded-lg border border-line bg-paper shadow-card ${
        inChat ? 'max-w-[620px] p-4' : 'p-5 sm:p-7'
      } ${className}`.trim()}
    >
      <div className={`flex gap-3 ${inChat ? 'items-center' : 'items-start'}`}>
        {inChat ? (
          <span className="grid h-10 w-10 shrink-0 place-items-center rounded-sm bg-mint-soft text-green-600">
            <BookOpen className="h-5 w-5" aria-hidden="true" />
          </span>
        ) : (
          <AuthorFace author={suggestion.bot} size={40} />
        )}
        <p className="min-w-0 flex-1 text-[15px] leading-[1.45] text-ink">
          {isNew ? t('leadNew', { bot }) : t('leadChange', { bot })}
          {inChat ? null : (
            <span className="block text-[13px] text-muted">
              <KnowledgeDate iso={suggestion.createdAt} />
              {' · '}
              <Link
                href={source}
                className="font-bold text-green-600 underline-offset-2 hover:underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              >
                {suggestion.conversationType === 'group'
                  ? t('sourceGroup', {
                      name: suggestion.conversationName ?? '',
                    })
                  : t('sourceDirect')}
              </Link>
            </span>
          )}
        </p>
      </div>

      {editing ? (
        <div className="flex flex-col gap-4">
          <Input
            label={t('fieldTitle')}
            value={title}
            maxLength={160}
            onChange={(event) => setTitle(event.target.value)}
            disabled={busy}
          />
          <Textarea
            label={t('fieldContent')}
            value={content}
            maxLength={4000}
            rows={8}
            onChange={(event) => setContent(event.target.value)}
            disabled={busy}
          />
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          <h3
            className={`break-words font-black leading-[1.3] text-ink ${
              inChat ? 'text-[16px]' : 'text-[20px] sm:text-[22px]'
            }`}
          >
            {pending && entry && entry.title !== suggestion.title ? (
              <>
                <span className="sr-only">{t('titleBefore')}</span>
                <del className="block text-[0.85em] font-bold text-amber">
                  {entry.title}
                </del>
                <span className="sr-only">{t('titleAfter')}</span>
              </>
            ) : null}
            {suggestion.title}
          </h3>
          {pending && entry ? (
            <TextDiff before={entry.content} after={suggestion.content} />
          ) : (
            <MarkdownMessage
              content={suggestion.content}
              className="rounded-sm border border-line bg-paper-2 px-4 py-2 text-[15px] text-ink"
            />
          )}
          {pending && tagsChanged ? (
            <p className="text-[14px] text-ink-2">
              {t('tagsAfter', {
                tags:
                  suggestion.tags.map((tag) => `#${tag}`).join(' ') ||
                  t('noTags'),
              })}
            </p>
          ) : null}
        </div>
      )}

      <p className="break-words text-[15px] leading-[1.55] text-ink-2">
        <strong className="text-ink">{t('why')}</strong> {suggestion.reason}
      </p>

      <div aria-live="polite" className="empty:hidden">
        {errorKey ? <Alert tone="warning">{tErrors(errorKey)}</Alert> : null}
      </div>

      {pending ? (
        suggestion.canDecide ? (
          <div className="flex flex-wrap gap-2.5">
            <Button
              onClick={approve}
              disabled={busy || (editing && (!title.trim() || !content.trim()))}
            >
              {isNew ? t('add') : t('apply')}
            </Button>
            {editing ? null : (
              <Button
                variant="secondary"
                onClick={() => {
                  setTitle(suggestion.title);
                  setContent(suggestion.content);
                  setEditing(true);
                }}
                disabled={busy}
              >
                <Pencil className="h-4 w-4" aria-hidden="true" />
                {t('editFirst')}
              </Button>
            )}
            <button
              type="button"
              onClick={() => void send('decline')}
              disabled={busy}
              className="inline-flex min-h-[44px] items-center rounded-sm border-[1.5px] border-amber-line bg-paper px-4 text-[15px] font-bold text-amber transition duration-150 hover:bg-amber-tint focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-amber disabled:cursor-not-allowed disabled:opacity-70"
            >
              {t('decline')}
            </button>
          </div>
        ) : (
          <p className="text-[14px] text-muted">
            {entry?.mode === 'always' ? t('needsManager') : t('waiting')}
          </p>
        )
      ) : (
        <div
          role="status"
          className={`flex flex-wrap items-center gap-x-3.5 gap-y-2 rounded-sm border px-3.5 py-2 text-[15px] text-ink ${
            status === 'approved'
              ? 'border-mint-line bg-mint-soft'
              : 'border-line bg-paper-2'
          }`}
        >
          <span className="flex-[1_1_220px]">{result}</span>
          {status === 'approved' && entry ? (
            <Link
              href={`/knowledge?entry=${encodeURIComponent(entry.id)}`}
              className="inline-flex min-h-[44px] items-center font-bold text-green-600 underline-offset-2 hover:underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              {t('openEntry')}
            </Link>
          ) : null}
          {suggestion.canDecide ? (
            <Button
              variant="secondary"
              onClick={() => void send('undo')}
              disabled={busy}
            >
              {t('undo')}
            </Button>
          ) : null}
        </div>
      )}
    </article>
  );
}
