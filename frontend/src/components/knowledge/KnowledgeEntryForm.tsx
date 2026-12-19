// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { type FormEvent, useEffect, useState } from 'react';
import { useTranslations } from 'next-intl';

import { TextDiff } from '@/components/knowledge/KnowledgeParts';
import { parseTags } from '@/components/knowledge/textDiff';
import {
  type KnowledgeEntryDetail,
  knowledgeURL,
  useKnowledgeAction,
} from '@/components/knowledge/useKnowledge';
import {
  Alert,
  Button,
  Input,
  RadioCardGroup,
  Textarea,
} from '@/components/ui';
import { requestJson } from '@/lib/api-client';
import type { components } from '@/types/openapi.gen';

type Mode = components['schemas']['BotMemoryMode'];

/**
 * Form for a new or an existing entry. When somebody else saved first, it keeps
 * the draft, shows the difference and lets the person decide.
 */
export function KnowledgeEntryForm({
  workspaceId,
  detail,
  canManage,
  onSaved,
  onCancel,
  onDirtyChange,
}: {
  workspaceId: string;
  /** The entry to edit. Without it the form creates a new one. */
  detail?: KnowledgeEntryDetail;
  canManage: boolean;
  onSaved: (saved: KnowledgeEntryDetail) => void;
  onCancel: () => void;
  onDirtyChange: (dirty: boolean) => void;
}) {
  const t = useTranslations('knowledge');
  const tActions = useTranslations('actions');
  const tErrors = useTranslations('errors');
  const { run, busy, errorKey } = useKnowledgeAction(workspaceId);
  // The version that the draft is based on. It changes only when the person has
  // seen the newer text.
  const [base, setBase] = useState(detail);
  const [newer, setNewer] = useState<KnowledgeEntryDetail | null>(null);
  const [title, setTitle] = useState(detail?.entry.title ?? '');
  const [content, setContent] = useState(detail?.content ?? '');
  const [tags, setTags] = useState((detail?.entry.tags ?? []).join(', '));
  const [mode, setMode] = useState<Mode>(detail?.entry.mode ?? 'on_demand');

  const dirty =
    title !== (base?.entry.title ?? '') ||
    content !== (base?.content ?? '') ||
    tags !== (base?.entry.tags ?? []).join(', ') ||
    mode !== (base?.entry.mode ?? 'on_demand');
  useEffect(() => {
    onDirtyChange(dirty);
    return () => onDirtyChange(false);
  }, [dirty, onDirtyChange]);

  const entryPath = base ? `/${encodeURIComponent(base.entry.id)}` : '';

  useEffect(() => {
    if (errorKey !== 'knowledgeVersionConflict') return;
    let cancelled = false;
    requestJson<KnowledgeEntryDetail>(knowledgeURL(workspaceId, entryPath))
      .then((current) => {
        if (cancelled) return;
        setNewer(current);
        setBase(current);
      })
      // The conflict message stays visible, so the person can try again.
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [errorKey, workspaceId, entryPath]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const fields = {
      title: title.trim(),
      content: content.trim(),
      tags: parseTags(tags),
      mode,
    };
    const saved = await run(() =>
      requestJson<KnowledgeEntryDetail>(knowledgeURL(workspaceId, entryPath), {
        method: base ? 'PATCH' : 'POST',
        body: base ? { ...fields, version: base.entry.version } : fields,
      }),
    );
    if (saved) onSaved(saved);
  }

  const replacing =
    newer !== null && newer.entry.version === base?.entry.version;

  return (
    <form
      onSubmit={(event) => void submit(event)}
      className="flex flex-col gap-5"
    >
      <h2 className="text-[22px] font-black leading-[1.3] text-ink">
        {detail ? t('editTitle') : t('newEntry')}
      </h2>
      {errorKey && errorKey !== 'knowledgeVersionConflict' ? (
        <Alert tone="warning">{tErrors(errorKey)}</Alert>
      ) : null}
      {replacing || errorKey === 'knowledgeVersionConflict' ? (
        <Alert tone="warning" title={t('conflictTitle')}>
          <p>{t('conflictBody')}</p>
        </Alert>
      ) : null}
      {replacing ? (
        <section aria-label={t('conflictDiff')} className="flex flex-col gap-2">
          <h3 className="text-[15px] font-bold text-ink">
            {t('conflictDiff')}
          </h3>
          <TextDiff before={newer.content} after={content.trim()} />
        </section>
      ) : null}
      <Input
        label={t('fieldTitle')}
        helperText={t('fieldTitleHelp')}
        value={title}
        onChange={(event) => setTitle(event.target.value)}
        maxLength={160}
        required
        disabled={busy}
      />
      <Textarea
        label={t('fieldContent')}
        helperText={t('fieldContentHelp')}
        value={content}
        onChange={(event) => setContent(event.target.value)}
        maxLength={4000}
        rows={10}
        required
        disabled={busy}
      />
      <Input
        label={t('fieldTags')}
        helperText={t('fieldTagsHelp')}
        value={tags}
        onChange={(event) => setTags(event.target.value)}
        mono
        disabled={busy}
      />
      <RadioCardGroup<Mode>
        legend={t('fieldMode')}
        name="knowledge-mode"
        value={mode}
        onChange={setMode}
        disabled={busy}
        options={[
          {
            value: 'on_demand',
            title: t('modeOnDemand'),
            description: t('modeOnDemandHelp'),
          },
          {
            value: 'always',
            title: t('modeAlways'),
            description: canManage ? t('modeAlwaysHelp') : t('modeAlwaysRole'),
            disabled: !canManage,
          },
        ]}
      />
      <div className="flex flex-wrap justify-end gap-2.5 border-t border-line pt-5">
        <Button variant="secondary" onClick={onCancel} disabled={busy}>
          {replacing ? t('discardDraft') : tActions('cancel')}
        </Button>
        <Button
          type="submit"
          disabled={busy || !title.trim() || !content.trim()}
        >
          {busy ? t('saving') : replacing ? t('saveAnyway') : t('save')}
        </Button>
      </div>
    </form>
  );
}
