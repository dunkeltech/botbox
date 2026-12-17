// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Pencil, Pin, Trash2 } from 'lucide-react';
import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { useTranslations } from 'next-intl';

import { MarkdownMessage } from '@/components/chat/MarkdownMessage';
import {
  AuthorFace,
  KnowledgeDate,
  useAuthorName,
} from '@/components/knowledge/KnowledgeParts';
import {
  type KnowledgeEntryDetail,
  type KnowledgeRevision,
  type KnowledgeRevisionDetail,
  knowledgeURL,
  useKnowledgeAction,
} from '@/components/knowledge/useKnowledge';
import { Alert, Button, ModalDialog } from '@/components/ui';
import { requestJson } from '@/lib/api-client';

/** Pill that says when bots read an entry. */
export function ModePill({ always }: { always: boolean }) {
  const t = useTranslations('knowledge');
  return (
    <span
      className={`inline-flex items-center gap-1.5 rounded-pill border px-2.5 py-0.5 text-[13px] font-bold ${
        always
          ? 'border-mint-line bg-mint-soft text-green-600'
          : 'border-blue-line bg-blue-tint text-blue'
      }`}
    >
      {always ? <Pin className="h-3.5 w-3.5" aria-hidden="true" /> : null}
      {always ? t('pillAlways') : t('pillOnDemand')}
    </span>
  );
}

/** Reader for one entry with tags, readers, history, restore and delete. */
export function KnowledgeEntryView({
  workspaceId,
  detail,
  onEdit,
  onDeleted,
  onTag,
}: {
  workspaceId: string;
  detail: KnowledgeEntryDetail;
  onEdit: () => void;
  onDeleted: () => void;
  onTag: (tag: string) => void;
}) {
  const t = useTranslations('knowledge');
  const tActions = useTranslations('actions');
  const tErrors = useTranslations('errors');
  const authorName = useAuthorName();
  const { run, busy, errorKey, clearError } = useKnowledgeAction(workspaceId);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [oldVersion, setOldVersion] = useState<number | null>(null);
  const { entry, history, readers } = detail;
  const path = `/${encodeURIComponent(entry.id)}`;
  const always = entry.mode === 'always';

  const revision = useQuery({
    queryKey: ['knowledge', workspaceId, 'revision', entry.id, oldVersion],
    enabled: oldVersion !== null,
    queryFn: () =>
      requestJson<KnowledgeRevisionDetail>(
        knowledgeURL(workspaceId, `${path}/revisions/${oldVersion}`),
      ),
  });

  function describe(rev: KnowledgeRevision): string {
    const what =
      rev.action === 'created'
        ? t('historyCreated')
        : rev.action === 'restored'
          ? t('historyRestored')
          : rev.changedFields.length > 0
            ? t('historyChanged', {
                fields: rev.changedFields
                  .map((field) => t(`historyField.${field}`))
                  .join(', '),
              })
            : t('historyEdited');
    return rev.approvedBy
      ? t('historyApproved', { what, name: authorName(rev.approvedBy) })
      : what;
  }

  async function remove() {
    const done = await run(async () => {
      await requestJson<void>(knowledgeURL(workspaceId, path), {
        method: 'DELETE',
      });
      return true;
    });
    if (done) {
      setConfirmDelete(false);
      onDeleted();
    }
  }

  async function restore() {
    const done = await run(() =>
      requestJson<KnowledgeEntryDetail>(
        knowledgeURL(workspaceId, `${path}/restore`),
        {
          method: 'POST',
          body: { version: entry.version, restoreVersion: oldVersion },
        },
      ),
    );
    if (done) setOldVersion(null);
  }

  return (
    <article className="flex flex-col gap-6">
      <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3.5">
        <div className="flex min-w-0 flex-[1_1_340px] flex-col gap-2.5">
          <h2 className="break-words text-[26px] font-black leading-[1.2] tracking-[-0.01em] text-ink sm:text-[30px]">
            {entry.title}
          </h2>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2 text-[14px] text-muted">
            <span className="inline-flex items-center gap-2">
              <AuthorFace author={entry.author} size={24} />
              <span>
                <strong className="text-ink">{authorName(entry.author)}</strong>
                {' · '}
                <KnowledgeDate iso={entry.updatedAt} />
              </span>
            </span>
            <ModePill always={always} />
            <span className="font-mono text-[13px]">
              {t('tokens', { count: entry.tokenEstimate })}
            </span>
          </div>
        </div>
        <div className="flex gap-2">
          {detail.canEdit ? (
            <Button variant="secondary" onClick={onEdit}>
              <Pencil className="h-4 w-4" aria-hidden="true" />
              {t('edit')}
            </Button>
          ) : null}
          {detail.canDelete ? (
            <button
              type="button"
              aria-label={t('delete')}
              onClick={() => {
                clearError();
                setConfirmDelete(true);
              }}
              className="inline-flex h-11 w-11 items-center justify-center rounded-sm border-[1.5px] border-amber-line bg-paper text-amber transition duration-150 hover:bg-amber-tint focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-amber"
            >
              <Trash2 className="h-4 w-4" aria-hidden="true" />
            </button>
          ) : null}
        </div>
      </div>

      <MarkdownMessage
        content={detail.content}
        className="max-w-[720px] text-[17px] leading-[1.65] text-ink"
      />

      {entry.tags.length > 0 ? (
        <div className="flex flex-wrap gap-2">
          {entry.tags.map((tag) => (
            <button
              key={tag}
              type="button"
              aria-label={t('showTag', { tag })}
              onClick={() => onTag(tag)}
              className="min-h-[44px] rounded-xs border border-line bg-paper-2 px-3 font-mono text-[13px] text-ink-2 transition duration-150 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              {`#${tag}`}
            </button>
          ))}
        </div>
      ) : null}

      <div className="flex flex-wrap gap-x-10 gap-y-6 border-t border-line pt-6">
        <section className="flex-[1_1_200px]">
          <h3 className="mb-3 text-[18px] font-black text-ink">
            {always ? t('readersAlwaysTitle') : t('readersTitle')}
          </h3>
          {always ? (
            <p className="text-[14px] text-muted">{t('readersAlways')}</p>
          ) : readers.length === 0 ? (
            <p className="text-[14px] text-muted">{t('readersNone')}</p>
          ) : (
            <ul className="flex flex-col gap-2.5">
              {readers.map((reader) => (
                <li
                  key={reader.id}
                  className="flex items-center gap-2.5 text-[15px] text-ink"
                >
                  <AuthorFace author={reader} size={28} />
                  {authorName(reader)}
                </li>
              ))}
            </ul>
          )}
        </section>
        <section className="flex-[2_1_320px]">
          <h3 className="mb-3 text-[18px] font-black text-ink">
            {t('historyTitle')}
          </h3>
          <ol className="flex flex-col gap-3">
            {history.map((rev) => (
              <li
                key={rev.version}
                className="flex items-start gap-2.5 text-[15px] leading-[1.45] text-ink"
              >
                <AuthorFace author={rev.author} size={28} />
                <div className="min-w-0 flex-1">
                  <p>{describe(rev)}</p>
                  <p className="text-[13px] text-muted">
                    {authorName(rev.author)}
                    {' · '}
                    <KnowledgeDate iso={rev.createdAt} />
                  </p>
                </div>
                {rev.version !== entry.version ? (
                  <button
                    type="button"
                    aria-label={t('showVersionAria', { version: rev.version })}
                    onClick={() => {
                      clearError();
                      setOldVersion(rev.version);
                    }}
                    className="inline-flex min-h-[44px] shrink-0 items-center rounded-sm px-2 text-[14px] font-bold text-green-600 hover:underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                  >
                    {t('showVersion')}
                  </button>
                ) : null}
              </li>
            ))}
          </ol>
        </section>
      </div>

      <ModalDialog
        open={confirmDelete}
        onClose={() => setConfirmDelete(false)}
        title={t('deleteTitle', { title: entry.title })}
        closeLabel={tActions('close')}
      >
        <div className="flex flex-col gap-4">
          {errorKey ? <Alert tone="warning">{tErrors(errorKey)}</Alert> : null}
          <p className="text-[15px] text-ink-2">{t('deleteBody')}</p>
          <div className="flex flex-wrap justify-end gap-2.5">
            <Button
              variant="secondary"
              onClick={() => setConfirmDelete(false)}
              disabled={busy}
            >
              {t('keep')}
            </Button>
            <Button onClick={() => void remove()} disabled={busy}>
              {t('deleteConfirm')}
            </Button>
          </div>
        </div>
      </ModalDialog>

      <ModalDialog
        open={oldVersion !== null}
        onClose={() => setOldVersion(null)}
        title={t('versionTitle', { version: oldVersion ?? 0 })}
        closeLabel={tActions('close')}
      >
        <div className="flex flex-col gap-4">
          {errorKey ? <Alert tone="warning">{tErrors(errorKey)}</Alert> : null}
          {revision.isError ? (
            <Alert tone="warning">{t('loadFailed')}</Alert>
          ) : revision.data ? (
            <div className="flex max-h-[50vh] flex-col gap-2 overflow-y-auto">
              <h3 className="text-[18px] font-black text-ink">
                {revision.data.title}
              </h3>
              <MarkdownMessage content={revision.data.content} />
            </div>
          ) : (
            <p role="status" className="text-[14px] text-muted">
              {tActions('loading')}
            </p>
          )}
          {detail.canEdit ? (
            <div className="flex justify-end">
              <Button
                onClick={() => void restore()}
                disabled={busy || !revision.data}
              >
                {t('restore')}
              </Button>
            </div>
          ) : null}
        </div>
      </ModalDialog>
    </article>
  );
}
