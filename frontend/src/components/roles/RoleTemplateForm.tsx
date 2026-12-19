// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { type FormEvent, useState } from 'react';
import { useLocale, useTranslations } from 'next-intl';

import {
  composeRole,
  countChars,
  createRoleTemplate,
  MAX_ROLE_CHARS,
  MAX_TEMPLATE_NAME_CHARS,
  type RoleTemplate,
  roleTemplatesURL,
  useRoleTemplateAction,
} from '@/components/roles/useRoleTemplates';
import { Alert, Button, Input, Textarea } from '@/components/ui';
import { requestJson } from '@/lib/api-client';

/** Creates a template, or edits the given one for all of its bots. */
export function RoleTemplateForm({
  workspaceId,
  template,
  onSaved,
  onCancel,
}: {
  workspaceId: string;
  template?: RoleTemplate;
  onSaved: (template: RoleTemplate) => void;
  onCancel: () => void;
}) {
  const t = useTranslations('roleTemplates');
  const tActions = useTranslations('actions');
  const tErrors = useTranslations('errors');
  const locale = useLocale();
  const { run, busy, errorKey } = useRoleTemplateAction(workspaceId);
  // The list can reload while the form is open. The first version stays the
  // base, so the API notices when somebody else changed the template.
  const [base] = useState(template);
  const [name, setName] = useState(template?.name ?? '');
  const [content, setContent] = useState(template?.content ?? '');

  const bots = template?.bots ?? [];
  const list = (items: typeof bots) =>
    new Intl.ListFormat(locale).format(items.map((bot) => bot.name));
  const tooLong = bots.filter(
    (bot) =>
      countChars(composeRole(content.trim(), bot.roleAddition)) >
      MAX_ROLE_CHARS,
  );

  async function submit(event: FormEvent) {
    event.preventDefault();
    const body = { name: name.trim(), content: content.trim() };
    if (!body.name || !body.content || tooLong.length > 0) return;
    const saved = await run(() =>
      base
        ? requestJson<RoleTemplate>(
            roleTemplatesURL(workspaceId, `/${encodeURIComponent(base.id)}`),
            { method: 'PATCH', body: { ...body, version: base.version } },
          )
        : createRoleTemplate(workspaceId, body),
    );
    if (saved) onSaved(saved);
  }

  return (
    <form
      onSubmit={(event) => void submit(event)}
      className="flex flex-col gap-4"
    >
      <h3 className="text-[22px] font-black leading-[1.3] text-ink">
        {base ? t('editTemplate') : t('newTemplate')}
      </h3>
      {errorKey ? <Alert tone="warning">{tErrors(errorKey)}</Alert> : null}
      <Input
        label={t('nameLabel')}
        placeholder={t('namePlaceholder')}
        value={name}
        required
        maxLength={MAX_TEMPLATE_NAME_CHARS}
        onChange={(event) => setName(event.target.value)}
      />
      <Textarea
        label={t('contentLabel')}
        placeholder={t('contentPlaceholder')}
        helperText={`${t('markdown')} ${t('chars', { count: countChars(content), max: MAX_ROLE_CHARS })}`}
        warning={
          tooLong.length > 0
            ? t('tooLongFor', { names: list(tooLong) })
            : undefined
        }
        value={content}
        required
        rows={11}
        maxLength={MAX_ROLE_CHARS}
        onChange={(event) => setContent(event.target.value)}
      />
      {bots.length > 0 ? (
        <p className="rounded-sm border border-mint-line bg-mint-soft px-4 py-3 text-[14px] leading-[1.5] text-dark">
          {t('affects', { names: list(bots), count: bots.length })}
        </p>
      ) : null}
      <div className="flex flex-wrap justify-end gap-2.5">
        <Button variant="secondary" onClick={onCancel} disabled={busy}>
          {tActions('cancel')}
        </Button>
        <Button
          type="submit"
          disabled={
            busy || !name.trim() || !content.trim() || tooLong.length > 0
          }
        >
          {t('save')}
        </Button>
      </div>
    </form>
  );
}
