// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { LayoutTemplate } from 'lucide-react';
import Link from 'next/link';
import { useState } from 'react';
import { useLocale, useTranslations } from 'next-intl';

import { MarkdownMessage } from '@/components/chat/MarkdownMessage';
import {
  composeRole,
  countChars,
  createRoleTemplate,
  MAX_ROLE_CHARS,
  MAX_TEMPLATE_NAME_CHARS,
  type RoleTemplate,
  useRoleTemplateAction,
  useRoleTemplates,
} from '@/components/roles/useRoleTemplates';
import {
  Alert,
  Button,
  Input,
  SegmentedControl,
  Select,
  Textarea,
} from '@/components/ui';
import { canManageRoleTemplates } from '@/lib/rbac';
import type { Bot, WorkspaceSummary } from '@/types/api';

/** Role part of the bot form. Switching the mode keeps both drafts. */
export interface BotRoleDraft {
  mode: 'template' | 'own';
  templateId: string;
  addition: string;
  description: string;
  /** Name of the template that the own text was copied from. */
  copiedFrom?: string;
}

/** Draft that shows the saved role of a bot. */
export function roleDraftFromBot(bot?: Bot): BotRoleDraft {
  return {
    mode: bot?.roleTemplateId ? 'template' : 'own',
    templateId: bot?.roleTemplateId ?? '',
    addition: bot?.roleAddition ?? '',
    description: bot?.description ?? '',
  };
}

/**
 * Request fields for the draft. A bot that is saved with a template must be
 * detached explicitly before the API accepts an own text.
 */
export function roleRequestFields(draft: BotRoleDraft, linked: boolean) {
  if (draft.mode === 'template') {
    return {
      roleTemplateId: draft.templateId,
      roleAddition: draft.addition.trim(),
    };
  }
  return {
    description: draft.description.trim(),
    ...(linked ? { clearRoleTemplate: true } : {}),
  };
}

/**
 * Lets a bot follow a role template or have its own role text (ADR-0069). The
 * template choice stays hidden while the workspace has no templates.
 */
export function BotRoleField({
  workspace,
  botId,
  botName,
  draft,
  onChange,
  disabled,
}: {
  workspace: WorkspaceSummary;
  botId?: string;
  botName: string;
  draft: BotRoleDraft;
  onChange: (draft: BotRoleDraft) => void;
  disabled: boolean;
}) {
  const t = useTranslations('roleTemplates');
  const tBuilder = useTranslations('builder');
  const tActions = useTranslations('actions');
  const tErrors = useTranslations('errors');
  const locale = useLocale();
  const query = useRoleTemplates(workspace.id);
  const { run, busy, errorKey, clearError } = useRoleTemplateAction(
    workspace.id,
  );
  const [newName, setNewName] = useState<string | null>(null);

  const templates = query.data?.templates ?? [];
  const current = templates.find((item) => item.id === draft.templateId);
  const manage = canManageRoleTemplates(workspace.role) && !disabled;
  const fromTemplate = draft.mode === 'template';
  const who = botName.trim() || t('thisBot');

  const others = (current?.bots ?? [])
    .filter((bot) => bot.id !== botId)
    .map((bot) => bot.name);
  const total = current
    ? countChars(composeRole(current.content, draft.addition))
    : 0;

  function switchMode(mode: BotRoleDraft['mode']) {
    if (mode === draft.mode || disabled) return;
    setNewName(null);
    if (mode === 'own' && current) {
      onChange({
        ...draft,
        mode,
        description: composeRole(current.content, draft.addition),
        copiedFrom: current.name,
      });
      return;
    }
    onChange({ ...draft, mode, copiedFrom: undefined });
  }

  async function saveAsTemplate() {
    const name = (newName ?? '').trim();
    const content = draft.description.trim();
    if (!name || !content) return;
    const created = await run<RoleTemplate>(() =>
      createRoleTemplate(workspace.id, { name, content }),
    );
    if (!created) return;
    setNewName(null);
    onChange({
      ...draft,
      mode: 'template',
      templateId: created.id,
      addition: '',
      copiedFrom: undefined,
    });
  }

  return (
    <div className="flex flex-col gap-4">
      {templates.length > 0 || fromTemplate ? (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0 flex-[1_1_240px]">
            <p className="text-[14px] font-bold text-ink">
              {tBuilder('descriptionLabel')}
            </p>
            <p className="text-[14px] leading-[1.5] text-muted">
              {t('appliesEverywhere')}
            </p>
          </div>
          {disabled ? null : (
            <SegmentedControl
              ariaLabel={t('sourceAria')}
              value={draft.mode}
              onChange={switchMode}
              options={[
                { value: 'template', label: t('fromTemplate') },
                { value: 'own', label: t('ownText') },
              ]}
            />
          )}
        </div>
      ) : null}

      {fromTemplate ? (
        <>
          {query.isError ? (
            <Alert tone="warning">{t('loadFailed')}</Alert>
          ) : null}
          <Select
            label={t('templateLabel')}
            value={draft.templateId}
            required
            disabled={disabled || !query.data}
            onChange={(event) =>
              onChange({ ...draft, templateId: event.target.value })
            }
          >
            <option value="" disabled>
              {query.isPending ? tActions('loading') : t('choose')}
            </option>
            {templates.map((item) => (
              <option key={item.id} value={item.id}>
                {item.name}
              </option>
            ))}
          </Select>
          {current ? (
            <section
              aria-label={t('previewAria', { name: current.name })}
              className="rounded-md border border-line bg-paper-2"
            >
              <MarkdownMessage
                content={current.content}
                className="max-h-[320px] overflow-y-auto px-4 py-3.5 text-[15px] leading-[1.55]"
              />
              <div className="flex flex-wrap items-center justify-between gap-x-4 border-t border-line px-4 py-1">
                <span className="text-[14px] text-muted">
                  {others.length > 0
                    ? t('sharedWith', {
                        names: new Intl.ListFormat(locale).format(others),
                        count: others.length,
                      })
                    : t('sharedWithNone')}
                </span>
                {manage ? (
                  <Link
                    href={`/settings/role-templates?template=${encodeURIComponent(current.id)}`}
                    className="inline-flex min-h-[44px] items-center rounded-sm text-[14px] font-bold text-green-600 hover:underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                  >
                    {t('editTemplate')}
                  </Link>
                ) : null}
              </div>
            </section>
          ) : null}
          <Textarea
            label={t('additionLabel', { name: who })}
            value={draft.addition}
            disabled={disabled}
            rows={3}
            maxLength={MAX_ROLE_CHARS}
            helperText={`${t('additionHelp')} ${t('totalChars', { count: total, max: MAX_ROLE_CHARS })}`}
            warning={total > MAX_ROLE_CHARS ? t('roleTooLong') : undefined}
            onChange={(event) =>
              onChange({ ...draft, addition: event.target.value })
            }
          />
        </>
      ) : (
        <>
          {draft.copiedFrom ? (
            <Alert tone="warning">
              {t('copied', { template: draft.copiedFrom, name: who })}
            </Alert>
          ) : null}
          <Textarea
            label={tBuilder('descriptionLabel')}
            placeholder={tBuilder('descriptionPlaceholder')}
            helperText={tBuilder('descriptionHelp')}
            value={draft.description}
            disabled={disabled}
            rows={5}
            maxLength={MAX_ROLE_CHARS}
            onChange={(event) =>
              onChange({ ...draft, description: event.target.value })
            }
          />
          {manage && newName === null && draft.description.trim() ? (
            <div>
              <Button
                variant="secondary"
                onClick={() => {
                  clearError();
                  setNewName('');
                }}
              >
                <LayoutTemplate className="h-4 w-4" aria-hidden="true" />
                {t('saveAsTemplate')}
              </Button>
            </div>
          ) : null}
          {manage && newName !== null ? (
            <div className="flex flex-col gap-3 rounded-md border border-line bg-paper-2 p-4">
              {errorKey ? (
                <Alert tone="warning">{tErrors(errorKey)}</Alert>
              ) : null}
              <div className="flex flex-wrap items-end gap-2.5">
                <div className="min-w-0 flex-[1_1_220px]">
                  <Input
                    label={t('nameLabel')}
                    placeholder={t('namePlaceholder')}
                    value={newName}
                    maxLength={MAX_TEMPLATE_NAME_CHARS}
                    onChange={(event) => setNewName(event.target.value)}
                    onKeyDown={(event) => {
                      // This field sits inside the bot form. Enter must create
                      // the template, not save the bot.
                      if (event.key === 'Enter') {
                        event.preventDefault();
                        void saveAsTemplate();
                      }
                    }}
                  />
                </div>
                <Button
                  variant="secondary"
                  disabled={busy}
                  onClick={() => setNewName(null)}
                >
                  {tActions('cancel')}
                </Button>
                <Button
                  disabled={
                    busy || !newName.trim() || !draft.description.trim()
                  }
                  onClick={() => void saveAsTemplate()}
                >
                  {t('createAndUse')}
                </Button>
              </div>
              <p className="text-[14px] leading-[1.5] text-muted">
                {t('createAndUseHelp')}
              </p>
            </div>
          ) : null}
        </>
      )}
    </div>
  );
}
