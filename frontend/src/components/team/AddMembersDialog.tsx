// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useState, type FormEvent } from 'react';
import { useTranslations } from 'next-intl';
import { Alert, Button, Eyebrow, ModalDialog } from '@/components/ui';
import { MemberPicker } from '@/components/team/MemberPicker';
import type { Bot, WorkspaceMember } from '@/types/api';
import type { components } from '@/types/openapi.gen';

type Group = components['schemas']['Group'];
type Member = components['schemas']['GroupMember'];

/**
 * Adds bots and people to an existing group. It sends only the new members, so
 * it cannot remove somebody whom another person added in the meantime.
 */
export function AddMembersDialog({
  group,
  bots,
  humans,
  ready,
  adding,
  error,
  onClose,
  onAdd,
}: {
  group: Group;
  bots: Bot[];
  humans: WorkspaceMember[];
  /** False until both lists are loaded, so an empty list is not a claim. */
  ready: boolean;
  adding: boolean;
  error: string | null;
  onClose: () => void;
  onAdd: (members: Member[]) => Promise<void>;
}) {
  const t = useTranslations('team');
  const actions = useTranslations('actions');
  const [botIds, setBotIds] = useState<string[]>([]);
  const [humanIds, setHumanIds] = useState<string[]>([]);

  const isMember = (type: Member['type'], id: string) =>
    group.members.some((row) => row.type === type && row.id === id);
  const freeBots = bots.filter((bot) => !isMember('bot', bot.id));
  const freeHumans = humans.filter((human) => !isMember('user', human.userId));
  // The lists refresh in the background. Count only what is still on offer.
  const members: Member[] = [
    ...freeBots
      .filter((bot) => botIds.includes(bot.id))
      .map((bot) => ({ type: 'bot' as const, id: bot.id, roleText: '' })),
    ...freeHumans
      .filter((human) => humanIds.includes(human.userId))
      .map((human) => ({
        type: 'user' as const,
        id: human.userId,
        roleText: '',
      })),
  ];
  const nobodyLeft = ready && freeBots.length === 0 && freeHumans.length === 0;

  const toggle = (id: string) => (current: string[]) =>
    current.includes(id)
      ? current.filter((row) => row !== id)
      : [...current, id];

  function close() {
    // Closing would hide a failure of the request that is still running.
    if (!adding) onClose();
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (members.length === 0 || adding) return;
    await onAdd(members);
  }

  return (
    <ModalDialog
      open
      onClose={close}
      title={t('addMembersTitle', { name: group.name })}
      subtitle={t('addMembersLead')}
      closeLabel={actions('close')}
    >
      <form
        onSubmit={(event) => void submit(event)}
        className="flex max-h-[70vh] flex-col gap-4 overflow-y-auto"
      >
        <Eyebrow>{t('dialogEyebrow')}</Eyebrow>
        {nobodyLeft ? (
          <p className="text-[15px] text-ink-2">{t('addMembersNobodyLeft')}</p>
        ) : (
          <fieldset className="flex flex-col gap-2">
            <legend className="text-[14px] font-bold">
              {t('memberLegend')}{' '}
              <span className="font-normal text-muted">
                {t('memberCount', {
                  bots: members.filter((row) => row.type === 'bot').length,
                  humans: members.filter((row) => row.type === 'user').length,
                })}
              </span>
            </legend>
            <MemberPicker
              bots={freeBots}
              humans={freeHumans}
              botIds={botIds}
              humanIds={humanIds}
              disabled={adding}
              onToggleBot={(id) => setBotIds(toggle(id))}
              onToggleHuman={(id) => setHumanIds(toggle(id))}
            />
          </fieldset>
        )}
        {error ? <Alert tone="warning">{error}</Alert> : null}
        <div className="flex flex-wrap justify-end gap-2">
          <Button
            variant="secondary"
            type="button"
            disabled={adding}
            onClick={close}
          >
            {actions('cancel')}
          </Button>
          <Button type="submit" disabled={members.length === 0 || adding}>
            {adding ? t('addMembersAdding') : t('addMembers')}
          </Button>
        </div>
      </form>
    </ModalDialog>
  );
}
