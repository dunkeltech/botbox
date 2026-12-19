// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { ArrowLeft, Inbox, Pin, Plus, Search, X } from 'lucide-react';
import Link from 'next/link';
import { useCallback, useState } from 'react';
import { useFormatter, useTranslations } from 'next-intl';

import { KnowledgeEntryForm } from '@/components/knowledge/KnowledgeEntryForm';
import { KnowledgeEntryView } from '@/components/knowledge/KnowledgeEntryView';
import {
  AuthorFace,
  KnowledgeDate,
  useAuthorName,
} from '@/components/knowledge/KnowledgeParts';
import {
  type KnowledgeAuthorFilter,
  type KnowledgeEntryDetail,
  useKnowledgeEntry,
  useKnowledgeList,
} from '@/components/knowledge/useKnowledge';
import {
  Alert,
  Button,
  Card,
  Eyebrow,
  ModalDialog,
  SegmentedControl,
} from '@/components/ui';
import { ApiClientError } from '@/lib/api-client';
import { canManageKnowledge, canWriteKnowledge } from '@/lib/rbac';
import type { WorkspaceRole } from '@/types/api';

type Pane = 'read' | 'edit' | 'new';

/**
 * Shared knowledge of a workspace: searchable list on the left, reader or editor
 * on the right. Below `lg` only one of the two is visible.
 */
export function KnowledgeView({
  workspaceId,
  workspaceName,
  role,
  entryId,
  onSelect,
}: {
  workspaceId: string;
  workspaceName: string;
  role: WorkspaceRole;
  /** Entry from the URL. Null selects the first entry on wide screens. */
  entryId: string | null;
  onSelect: (entryId: string | null) => void;
}) {
  const t = useTranslations('knowledge');
  const tActions = useTranslations('actions');
  const format = useFormatter();
  const authorName = useAuthorName();
  const canWrite = canWriteKnowledge(role);

  const [query, setQuery] = useState('');
  const [author, setAuthor] = useState<KnowledgeAuthorFilter>('all');
  const [tag, setTag] = useState('');
  const [pane, setPane] = useState<Pane>('read');
  const [notice, setNotice] = useState<'saved' | 'deleted' | null>(null);
  const [dirty, setDirty] = useState(false);
  // What to do once the person agrees to lose the draft.
  const [blocked, setBlocked] = useState<(() => void) | null>(null);

  const list = useKnowledgeList(workspaceId, { query, author, tag });
  const pages = list.data?.pages ?? [];
  const entries = pages.flatMap((page) => page.entries);
  const summary = pages[0]?.summary;
  const tags = pages[0]?.tags ?? [];
  const selectedId = entryId ?? entries[0]?.id ?? null;
  const entry = useKnowledgeEntry(workspaceId, selectedId);

  const onDirtyChange = useCallback((value: boolean) => setDirty(value), []);

  function leave(next: () => void) {
    if (dirty) setBlocked(() => next);
    else next();
  }

  function open(id: string | null) {
    leave(() => {
      setPane('read');
      setNotice(null);
      onSelect(id);
    });
  }

  function saved(detail: KnowledgeEntryDetail) {
    setPane('read');
    setNotice('saved');
    onSelect(detail.entry.id);
  }

  // On a phone the entry replaces the list as soon as one is chosen.
  const paneOpen = entryId !== null || pane !== 'read';
  const used = summary?.alwaysTokens ?? 0;
  const limit = summary?.alwaysTokenLimit ?? 0;
  const percent = limit > 0 ? Math.min(100, (used / limit) * 100) : 0;
  const filtered = query.trim() !== '' || author !== 'all' || tag !== '';
  const empty = summary?.totalCount === 0;
  const notFound =
    entry.error instanceof ApiClientError && entry.error.status === 404;

  const newEntryButton = (
    <Button
      onClick={() =>
        leave(() => {
          setNotice(null);
          setPane('new');
        })
      }
    >
      <Plus className="h-[18px] w-[18px]" aria-hidden="true" />
      {t('newEntry')}
    </Button>
  );

  return (
    <div className="flex flex-col gap-6">
      <header
        className={`flex-wrap items-end justify-between gap-x-8 gap-y-4 ${
          paneOpen ? 'hidden lg:flex' : 'flex'
        }`}
      >
        <div className="flex min-w-0 flex-[1_1_420px] flex-col gap-1.5">
          <Eyebrow>{t('eyebrow')}</Eyebrow>
          <h1 className="text-[32px] font-black leading-[1.15] tracking-[-0.01em] text-ink sm:text-[44px]">
            {t('title')}
          </h1>
          <p className="max-w-[620px] text-[16px] leading-[1.6] text-ink-2">
            {t('lead', { workspace: workspaceName })}
          </p>
        </div>
        <div className="flex flex-wrap gap-2.5">
          <Link
            href="/knowledge/suggestions"
            className="inline-flex min-h-[44px] items-center gap-2 rounded-sm border-[1.5px] border-line bg-paper px-4 text-[15px] font-bold text-green-600 transition duration-150 hover:border-green-light hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            <Inbox className="h-[18px] w-[18px]" aria-hidden="true" />
            {t('reviewSuggestions')}
            {summary && summary.openSuggestions > 0 ? (
              <span className="grid h-5 min-w-[20px] place-items-center rounded-pill bg-amber px-1.5 text-[12px] font-black text-paper">
                {summary.openSuggestions}
              </span>
            ) : null}
          </Link>
          {canWrite ? newEntryButton : null}
        </div>
      </header>

      {list.isError ? (
        <Alert
          tone="warning"
          action={
            <Button variant="secondary" onClick={() => void list.refetch()}>
              {t('retry')}
            </Button>
          }
        >
          {t('loadFailed')}
        </Alert>
      ) : null}

      <div className="flex flex-wrap items-start gap-5">
        <section
          aria-label={t('listAria')}
          className={`w-full min-w-0 overflow-hidden rounded-lg border border-line bg-paper shadow-card lg:w-auto lg:flex-[1_1_340px] ${
            paneOpen ? 'hidden lg:block' : 'block'
          }`}
        >
          <div className="flex flex-col gap-3 border-b border-line p-4">
            <label className="flex min-h-[44px] items-center gap-2.5 rounded-sm border-[1.5px] border-line-strong px-3 text-muted focus-within:border-green-600">
              <Search className="h-[17px] w-[17px] shrink-0" aria-hidden />
              <span className="sr-only">{t('searchLabel')}</span>
              <input
                type="search"
                value={query}
                maxLength={100}
                placeholder={t('searchPlaceholder')}
                onChange={(event) => setQuery(event.target.value)}
                className="min-h-[40px] w-full min-w-0 bg-transparent text-[15px] text-ink outline-none placeholder:text-muted"
              />
            </label>
            <SegmentedControl<KnowledgeAuthorFilter>
              ariaLabel={t('authorAria')}
              value={author}
              onChange={setAuthor}
              options={[
                {
                  value: 'all',
                  label: t('authorAll', { count: summary?.totalCount ?? 0 }),
                },
                {
                  value: 'people',
                  label: t('authorPeople', {
                    count: summary?.peopleCount ?? 0,
                  }),
                },
                {
                  value: 'bots',
                  label: t('authorBots', { count: summary?.botCount ?? 0 }),
                },
              ]}
            />
            {tag ? (
              <button
                type="button"
                onClick={() => setTag('')}
                aria-label={t('clearTag', { tag })}
                className="inline-flex min-h-[44px] items-center gap-2 self-start rounded-xs border border-dark bg-dark px-3 font-mono text-[13px] font-bold text-paper focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              >
                {`#${tag}`}
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            ) : tags.length > 0 ? (
              <label className="flex items-center gap-2 text-[13px] font-bold text-muted">
                {t('tagLabel')}
                <select
                  value=""
                  onChange={(event) => setTag(event.target.value)}
                  className="min-h-[44px] min-w-0 flex-1 rounded-sm border-[1.5px] border-line-strong bg-paper px-2.5 text-[14px] font-normal text-ink focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                >
                  <option value="">{t('tagAll')}</option>
                  {tags.map((name) => (
                    <option key={name} value={name}>
                      {`#${name}`}
                    </option>
                  ))}
                </select>
              </label>
            ) : null}
          </div>

          {list.isPending ? (
            <div
              role="status"
              aria-label={tActions('loading')}
              className="flex flex-col"
            >
              {[0, 1, 2, 3].map((row) => (
                <div
                  key={row}
                  aria-hidden="true"
                  className="flex gap-3 border-b border-line px-4 py-3.5"
                >
                  <div className="h-8 w-8 rounded-xs bg-line" />
                  <div className="flex flex-1 flex-col gap-2 pt-1">
                    <div className="h-3.5 w-3/4 rounded-xs bg-line" />
                    <div className="h-3 w-1/3 rounded-xs bg-line" />
                  </div>
                </div>
              ))}
            </div>
          ) : null}

          <ul>
            {entries.map((item) => {
              const current = item.id === selectedId && pane !== 'new';
              return (
                <li key={item.id} className="border-b border-line">
                  <button
                    type="button"
                    aria-current={current ? 'true' : undefined}
                    onClick={() => open(item.id)}
                    className={`flex w-full items-start gap-3 px-4 py-3 text-left transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-green ${
                      current ? 'bg-paper lg:bg-mint-soft' : 'hover:bg-paper-2'
                    }`}
                  >
                    <span className="pt-0.5">
                      <AuthorFace author={item.author} size={32} />
                    </span>
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span className="break-words text-[15px] font-black leading-[1.4] text-ink">
                        {item.title}
                      </span>
                      <span className="text-[13px] text-muted">
                        {authorName(item.author)}
                        {' · '}
                        <KnowledgeDate iso={item.updatedAt} />
                      </span>
                    </span>
                    {item.mode === 'always' ? (
                      <span className="inline-flex shrink-0 items-center gap-1 pt-0.5 text-[13px] font-bold text-green-600">
                        <Pin className="h-3.5 w-3.5" aria-hidden="true" />
                        {t('badgeAlways')}
                      </span>
                    ) : null}
                  </button>
                </li>
              );
            })}
          </ul>

          {list.data && entries.length === 0 ? (
            <div className="flex flex-col items-center gap-3 border-b border-line px-5 py-8 text-center">
              <p className="text-[15px] text-ink-2">
                {filtered && !empty
                  ? t('noMatch')
                  : canWrite
                    ? t('emptyWriter')
                    : t('emptyViewer')}
              </p>
            </div>
          ) : null}

          {list.hasNextPage ? (
            <div className="border-b border-line p-3 text-center">
              <Button
                variant="secondary"
                onClick={() => void list.fetchNextPage()}
                disabled={list.isFetchingNextPage}
              >
                {t('showMore')}
              </Button>
            </div>
          ) : null}

          {summary ? (
            <div className="bg-paper-2 px-4 pb-4 pt-3.5">
              <div className="flex flex-wrap justify-between gap-x-3 text-[14px]">
                <span className="font-bold text-ink">{t('budgetTitle')}</span>
                <span className="font-mono text-[13px] text-ink-2">
                  {t('budgetValue', {
                    used: format.number(used),
                    limit: format.number(limit),
                  })}
                </span>
              </div>
              <div
                role="progressbar"
                aria-label={t('budgetTitle')}
                aria-valuemin={0}
                aria-valuemax={limit}
                aria-valuenow={used}
                className="my-2 h-[7px] overflow-hidden rounded-pill bg-line"
              >
                <div
                  className={`h-full rounded-pill ${
                    percent >= 80 ? 'bg-amber' : 'bg-green'
                  }`}
                  style={{ width: `${percent}%` }}
                />
              </div>
              <p className="text-[13px] leading-[1.5] text-muted">
                {percent >= 80 ? t('budgetWarning') : t('budgetHelp')}
              </p>
            </div>
          ) : null}
        </section>

        <Card
          className={`w-full min-w-0 p-4 sm:p-7 lg:w-auto lg:flex-[999_1_560px] lg:p-9 ${
            paneOpen ? 'block' : 'hidden lg:block'
          }`}
        >
          <button
            type="button"
            onClick={() => open(null)}
            className="mb-3 inline-flex min-h-[44px] items-center gap-2 text-[15px] font-bold text-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green lg:hidden"
          >
            <ArrowLeft className="h-[17px] w-[17px]" aria-hidden="true" />
            {t('back')}
          </button>
          <div aria-live="polite">
            {notice && pane === 'read' ? (
              <Alert tone="success" className="mb-5">
                {notice === 'saved' ? t('savedNotice') : t('deletedNotice')}
              </Alert>
            ) : null}
          </div>
          {pane === 'new' ? (
            <KnowledgeEntryForm
              key="new"
              workspaceId={workspaceId}
              canManage={canManageKnowledge(role)}
              onSaved={saved}
              onCancel={() => setPane('read')}
              onDirtyChange={onDirtyChange}
            />
          ) : pane === 'edit' && entry.data ? (
            <KnowledgeEntryForm
              key={entry.data.entry.id}
              workspaceId={workspaceId}
              detail={entry.data}
              canManage={canManageKnowledge(role)}
              onSaved={saved}
              onCancel={() => setPane('read')}
              onDirtyChange={onDirtyChange}
            />
          ) : entry.data ? (
            <KnowledgeEntryView
              key={entry.data.entry.id}
              workspaceId={workspaceId}
              detail={entry.data}
              onEdit={() => {
                setNotice(null);
                setPane('edit');
              }}
              onDeleted={() => {
                setNotice('deleted');
                onSelect(null);
              }}
              onTag={(name) => {
                setTag(name);
                setQuery('');
                setAuthor('all');
                onSelect(null);
              }}
            />
          ) : entry.isError ? (
            <Alert tone="warning">
              {notFound ? t('entryGone') : t('loadFailed')}
            </Alert>
          ) : selectedId ? (
            <p role="status" className="text-[15px] text-muted">
              {tActions('loading')}
            </p>
          ) : empty ? (
            <div className="flex flex-col items-start gap-4 py-6">
              <h2 className="text-[22px] font-black leading-[1.3] text-ink">
                {t('emptyTitle')}
              </h2>
              <p className="max-w-[560px] text-[16px] leading-[1.6] text-ink-2">
                {t('emptyBody')}
              </p>
              {canWrite ? newEntryButton : null}
            </div>
          ) : (
            <p className="text-[15px] text-muted">{t('nothingSelected')}</p>
          )}
        </Card>
      </div>

      <ModalDialog
        open={blocked !== null}
        onClose={() => setBlocked(null)}
        title={t('discardTitle')}
        closeLabel={tActions('close')}
      >
        <div className="flex flex-col gap-4">
          <p className="text-[15px] text-ink-2">{t('discardBody')}</p>
          <div className="flex flex-wrap justify-end gap-2.5">
            <Button variant="secondary" onClick={() => setBlocked(null)}>
              {t('keepEditing')}
            </Button>
            <Button
              onClick={() => {
                const next = blocked;
                setBlocked(null);
                setDirty(false);
                next?.();
              }}
            >
              {t('discardDraft')}
            </Button>
          </div>
        </div>
      </ModalDialog>
    </div>
  );
}
