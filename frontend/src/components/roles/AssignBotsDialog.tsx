// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { useTranslations } from 'next-intl';

import {
  type RoleTemplate,
  roleTemplatesURL,
  useRoleTemplateAction,
} from '@/components/roles/useRoleTemplates';
import { Alert, BotAvatar, Button, ModalDialog } from '@/components/ui';
import { useAuth } from '@/context/AuthContext';
import { listBots, requestJson } from '@/lib/api-client';
import { canManageBot } from '@/lib/rbac';
import type { Bot, WorkspaceRole } from '@/types/api';

/**
 * Gives one template to several bots. Each row says what the bot loses, because
 * assigning replaces a role text that somebody wrote for this bot.
 */
export function AssignBotsDialog({
  workspaceId,
  role,
  template,
  templates,
  onClose,
}: {
  workspaceId: string;
  role: WorkspaceRole;
  template: RoleTemplate;
  templates: RoleTemplate[];
  onClose: () => void;
}) {
  const t = useTranslations('roleTemplates');
  const tActions = useTranslations('actions');
  const tErrors = useTranslations('errors');
  const { user } = useAuth();
  const { run, busy, errorKey } = useRoleTemplateAction(workspaceId);
  const bots = useQuery({
    queryKey: ['role-templates', workspaceId, 'bots'],
    queryFn: () => listBots(workspaceId),
    retry: false,
  });
  // Only the user's own clicks are kept, so a reload cannot undo them.
  const [choice, setChoice] = useState<Record<string, boolean>>({});

  const has = (bot: Bot) => bot.roleTemplateId === template.id;
  const wants = (bot: Bot) => choice[bot.id] ?? has(bot);
  const changed = (bots.data?.bots ?? []).filter(
    (bot) => has(bot) !== wants(bot),
  );

  function note(bot: Bot): { text: string; warn: boolean } {
    const on = wants(bot);
    if (has(bot)) {
      return on
        ? { text: t('noteHas'), warn: false }
        : { text: t('noteLoses'), warn: true };
    }
    if (bot.roleTemplateId) {
      const name =
        templates.find((item) => item.id === bot.roleTemplateId)?.name ??
        t('otherTemplate');
      return {
        text: t(on ? 'noteReplaces' : 'noteOther', { template: name }),
        warn: on,
      };
    }
    if (bot.description.trim()) {
      return {
        text: on ? t('noteReplacesOwn', { name: bot.name }) : t('noteOwn'),
        warn: on,
      };
    }
    return { text: t('noteNone'), warn: false };
  }

  async function save() {
    if (changed.length === 0) {
      onClose();
      return;
    }
    const ids = (on: boolean) =>
      changed.filter((bot) => wants(bot) === on).map((bot) => bot.id);
    const done = await run(async () => {
      await requestJson<void>(
        roleTemplatesURL(
          workspaceId,
          `/${encodeURIComponent(template.id)}/assignments`,
        ),
        { method: 'POST', body: { assign: ids(true), unassign: ids(false) } },
      );
      return true;
    });
    if (done) onClose();
  }

  return (
    <ModalDialog
      open
      onClose={onClose}
      title={t('assignTitle', { name: template.name })}
      closeLabel={tActions('close')}
    >
      <div className="flex flex-col gap-4">
        {errorKey ? <Alert tone="warning">{tErrors(errorKey)}</Alert> : null}
        {bots.isError ? (
          <Alert tone="warning">{t('botsFailed')}</Alert>
        ) : !bots.data ? (
          <p role="status" className="text-[14px] text-muted">
            {tActions('loading')}
          </p>
        ) : bots.data.bots.length === 0 ? (
          <p className="text-[15px] text-ink-2">{t('noBots')}</p>
        ) : (
          <ul className="flex max-h-[50vh] flex-col gap-1 overflow-y-auto p-0.5">
            {bots.data.bots.map((bot) => {
              const allowed = canManageBot(role, user?.id, bot);
              const { text, warn } = note(bot);
              return (
                <li key={bot.id}>
                  <label
                    className={`flex min-h-[60px] items-center gap-3.5 rounded-sm px-3 py-2 ${
                      wants(bot) ? 'bg-mint-soft' : ''
                    } ${allowed ? 'cursor-pointer' : 'cursor-not-allowed'}`}
                  >
                    <input
                      type="checkbox"
                      checked={wants(bot)}
                      disabled={!allowed || busy}
                      onChange={(event) =>
                        setChoice({ ...choice, [bot.id]: event.target.checked })
                      }
                      aria-label={bot.name}
                      aria-describedby={`assign-note-${bot.id}`}
                      className="h-[22px] w-[22px] shrink-0 accent-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                    />
                    <BotAvatar
                      seed={bot.avatarSeed}
                      size={36}
                      mood="idle"
                      decorative
                    />
                    <span className="min-w-0 flex-1 leading-[1.4]">
                      <strong className="block break-words text-[15px] font-black text-ink">
                        {bot.name}
                      </strong>
                      <span
                        id={`assign-note-${bot.id}`}
                        className={`text-[14px] ${warn ? 'text-amber' : 'text-muted'}`}
                      >
                        {allowed ? text : t('noteForbidden', { note: text })}
                      </span>
                    </span>
                  </label>
                </li>
              );
            })}
          </ul>
        )}
        <div className="flex flex-wrap justify-end gap-2.5">
          <Button variant="secondary" onClick={onClose} disabled={busy}>
            {tActions('cancel')}
          </Button>
          <Button onClick={() => void save()} disabled={busy || !bots.data}>
            {t('saveAssignment')}
          </Button>
        </div>
      </div>
    </ModalDialog>
  );
}
