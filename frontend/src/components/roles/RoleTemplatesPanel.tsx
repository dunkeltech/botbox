// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Pencil, Plus, Trash2 } from 'lucide-react';
import Link from 'next/link';
import { useState } from 'react';
import { useFormatter, useLocale, useTranslations } from 'next-intl';

import { MarkdownMessage } from '@/components/chat/MarkdownMessage';
import { AssignBotsDialog } from '@/components/roles/AssignBotsDialog';
import { RoleTemplateForm } from '@/components/roles/RoleTemplateForm';
import {
  type RoleTemplate,
  roleTemplatesURL,
  useRoleTemplateAction,
  useRoleTemplates,
} from '@/components/roles/useRoleTemplates';
import { Alert, BotAvatar, Button, Card, ModalDialog } from '@/components/ui';
import { requestJson } from '@/lib/api-client';
import { canCreateBot, canManageRoleTemplates } from '@/lib/rbac';
import type { WorkspaceRole } from '@/types/api';

const FACES = 4;

function TemplateView({
  workspaceId,
  role,
  template,
  templates,
  onEdit,
  onDeleted,
}: {
  workspaceId: string;
  role: WorkspaceRole;
  template: RoleTemplate;
  templates: RoleTemplate[];
  onEdit: () => void;
  onDeleted: () => void;
}) {
  const t = useTranslations('roleTemplates');
  const tActions = useTranslations('actions');
  const tErrors = useTranslations('errors');
  const format = useFormatter();
  const locale = useLocale();
  const { run, busy, errorKey, clearError } =
    useRoleTemplateAction(workspaceId);
  const [dialog, setDialog] = useState<'assign' | 'delete' | null>(null);
  const manage = canManageRoleTemplates(role);
  const date = format.dateTime(new Date(template.updatedAt), {
    dateStyle: 'medium',
  });

  async function remove() {
    const done = await run(async () => {
      await requestJson<void>(
        roleTemplatesURL(workspaceId, `/${encodeURIComponent(template.id)}`),
        { method: 'DELETE' },
      );
      return true;
    });
    if (done) {
      setDialog(null);
      onDeleted();
    }
  }

  return (
    <article className="flex flex-col gap-5">
      <div className="flex flex-wrap items-start justify-between gap-x-5 gap-y-3">
        <div className="min-w-0 flex-[1_1_240px]">
          <h3 className="break-words text-[26px] font-black leading-[1.2] tracking-[-0.01em] text-ink">
            {template.name}
          </h3>
          <p className="pt-1 text-[14px] text-muted">
            {template.updatedByName
              ? t('editedBy', { name: template.updatedByName, date })
              : t('edited', { date })}
          </p>
        </div>
        {manage ? (
          <div className="flex gap-2">
            <Button variant="secondary" onClick={onEdit}>
              <Pencil className="h-4 w-4" aria-hidden="true" />
              {t('edit')}
            </Button>
            <Button
              variant="icon"
              aria-label={t('deleteTemplate')}
              onClick={() => {
                clearError();
                setDialog('delete');
              }}
            >
              <Trash2 className="h-4 w-4" aria-hidden="true" />
            </Button>
          </div>
        ) : null}
      </div>

      <MarkdownMessage
        content={template.content}
        className="max-w-[640px] text-[16px] leading-[1.6] text-ink"
      />

      <section className="flex flex-col gap-3 border-t border-line pt-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h4 className="text-[18px] font-black leading-[1.3] text-ink">
            {t('botsTitle')}
          </h4>
          {canCreateBot(role) ? (
            <Button variant="secondary" onClick={() => setDialog('assign')}>
              <Plus className="h-4 w-4" aria-hidden="true" />
              {t('assignBots')}
            </Button>
          ) : null}
        </div>
        {template.bots.length === 0 ? (
          <p className="text-[15px] text-ink-2">{t('unused')}</p>
        ) : (
          <ul className="flex flex-col">
            {template.bots.map((bot) => (
              <li key={bot.id}>
                <Link
                  href={`/bots/${bot.id}/settings`}
                  className="flex min-h-[56px] items-center gap-3 rounded-sm py-1.5 hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                >
                  <BotAvatar
                    seed={bot.avatarSeed}
                    size={36}
                    mood="idle"
                    decorative
                  />
                  <span className="min-w-0 leading-[1.4]">
                    <strong className="block break-words text-[15px] font-black text-ink">
                      {bot.name}
                    </strong>
                    <span className="text-[14px] text-muted">
                      {bot.roleAddition ? t('withAddition') : t('templateOnly')}
                    </span>
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        )}
      </section>

      {dialog === 'assign' ? (
        <AssignBotsDialog
          workspaceId={workspaceId}
          role={role}
          template={template}
          templates={templates}
          onClose={() => setDialog(null)}
        />
      ) : null}
      <ModalDialog
        open={dialog === 'delete'}
        onClose={() => setDialog(null)}
        title={t('deleteTitle', { name: template.name })}
        closeLabel={tActions('close')}
      >
        <div className="flex flex-col gap-4">
          {errorKey ? <Alert tone="warning">{tErrors(errorKey)}</Alert> : null}
          <p className="text-[15px] leading-[1.5] text-ink-2">
            {template.bots.length > 0
              ? t('deleteBody', {
                  names: new Intl.ListFormat(locale).format(
                    template.bots.map((bot) => bot.name),
                  ),
                  count: template.bots.length,
                })
              : t('deleteUnused')}
          </p>
          <div className="flex flex-wrap justify-end gap-2.5">
            <Button
              variant="secondary"
              disabled={busy}
              onClick={() => setDialog(null)}
            >
              {tActions('cancel')}
            </Button>
            <button
              type="button"
              disabled={busy}
              onClick={() => void remove()}
              className="inline-flex min-h-[44px] items-center gap-2 rounded-sm border-[1.5px] border-dashed border-amber-line bg-paper px-4 text-[15px] font-bold text-amber transition duration-150 hover:bg-amber-tint focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-amber disabled:cursor-not-allowed"
            >
              <Trash2 className="h-4 w-4" aria-hidden="true" />
              {t('deleteTemplate')}
            </button>
          </div>
        </div>
      </ModalDialog>
    </article>
  );
}

/** Lists, edits and assigns the role templates of a workspace (ADR-0069). */
export function RoleTemplatesPanel({
  workspaceId,
  role,
  templateId,
  onSelect,
}: {
  workspaceId: string;
  role: WorkspaceRole;
  /** Open template. The first one opens when it is missing or unknown. */
  templateId: string | null;
  onSelect: (id: string | null) => void;
}) {
  const t = useTranslations('roleTemplates');
  const tActions = useTranslations('actions');
  const query = useRoleTemplates(workspaceId);
  const [form, setForm] = useState<'new' | 'edit' | null>(null);
  const manage = canManageRoleTemplates(role);
  const templates = query.data?.templates ?? [];
  const current =
    templates.find((item) => item.id === templateId) ?? templates[0];

  return (
    <Card className="overflow-hidden !p-0">
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3.5 border-b border-line px-6 py-5">
        <div className="min-w-0 flex-[1_1_320px]">
          <h2 className="text-[22px] font-black leading-[1.3] text-ink">
            {t('title')}
          </h2>
          <p className="max-w-[560px] pt-1 text-[15px] leading-[1.5] text-ink-2">
            {t('lead')}
          </p>
        </div>
        {manage ? (
          <Button onClick={() => setForm('new')}>
            <Plus className="h-4 w-4" aria-hidden="true" />
            {t('newTemplate')}
          </Button>
        ) : null}
      </div>

      {query.isError && !query.data ? (
        <div className="p-6">
          <Alert tone="warning">{t('loadFailed')}</Alert>
        </div>
      ) : !query.data ? (
        <p role="status" className="p-6 text-[14px] text-muted">
          {tActions('loading')}
        </p>
      ) : (
        <div className="flex flex-col md:flex-row">
          {templates.length > 0 ? (
            <ul
              aria-label={t('listAria')}
              className="shrink-0 border-b border-line md:w-[280px] md:border-b-0 md:border-r"
            >
              {templates.map((item) => {
                const active = form !== 'new' && item.id === current?.id;
                return (
                  <li key={item.id}>
                    <button
                      type="button"
                      aria-current={active ? 'true' : undefined}
                      onClick={() => {
                        setForm(null);
                        onSelect(item.id);
                      }}
                      className={`flex min-h-[84px] w-full flex-col justify-center gap-2 border-b border-line px-5 py-3 text-left transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-green ${
                        active ? 'bg-mint-soft' : 'bg-paper hover:bg-paper-2'
                      }`}
                    >
                      <span className="break-words font-black leading-[1.4] text-ink">
                        {item.name}
                      </span>
                      <span className="flex min-h-[26px] items-center gap-1 text-[14px] text-muted">
                        {item.bots.slice(0, FACES).map((bot) => (
                          <BotAvatar
                            key={bot.id}
                            seed={bot.avatarSeed}
                            size={26}
                            mood="idle"
                            decorative
                          />
                        ))}
                        <span className={item.bots.length > 0 ? 'pl-1.5' : ''}>
                          {t('botCount', { count: item.bots.length })}
                        </span>
                      </span>
                    </button>
                  </li>
                );
              })}
            </ul>
          ) : null}
          <div className="min-w-0 flex-1 p-6">
            {form === 'new' ? (
              <RoleTemplateForm
                key="new"
                workspaceId={workspaceId}
                onCancel={() => setForm(null)}
                onSaved={(saved) => {
                  setForm(null);
                  onSelect(saved.id);
                }}
              />
            ) : !current ? (
              <p className="text-[15px] text-ink-2">
                {manage ? t('empty') : t('emptyReadOnly')}
              </p>
            ) : form === 'edit' ? (
              <RoleTemplateForm
                key={current.id}
                workspaceId={workspaceId}
                template={current}
                onCancel={() => setForm(null)}
                onSaved={() => setForm(null)}
              />
            ) : (
              <TemplateView
                key={current.id}
                workspaceId={workspaceId}
                role={role}
                template={current}
                templates={templates}
                onEdit={() => setForm('edit')}
                onDeleted={() => onSelect(null)}
              />
            )}
          </div>
        </div>
      )}
    </Card>
  );
}
