// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Check } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { BotAvatar } from '@/components/ui';
import type { Bot, WorkspaceMember } from '@/types/api';
import { initials } from '@/components/team/text';

function statusKey(
  status: Bot['status'],
): 'statusWorking' | 'statusThinking' | 'statusIdle' | 'statusStopped' {
  if (status === 'action') return 'statusWorking';
  if (status === 'thinking') return 'statusThinking';
  if (status === 'stopped') return 'statusStopped';
  return 'statusIdle';
}

/**
 * Toggle grid for bots and people. It reports ids only, because names are not
 * unique in a workspace; the caller owns the selection.
 */
export function MemberPicker({
  bots,
  humans,
  botIds,
  humanIds,
  disabled = false,
  onToggleBot,
  onToggleHuman,
}: {
  bots: Bot[];
  humans: WorkspaceMember[];
  botIds: string[];
  humanIds: string[];
  disabled?: boolean;
  onToggleBot: (id: string) => void;
  onToggleHuman: (id: string) => void;
}) {
  const t = useTranslations('team');
  const roles = useTranslations('roles');
  return (
    <div className="grid gap-2 sm:grid-cols-2">
      {bots.map((bot) => {
        const pressed = botIds.includes(bot.id);
        return (
          <button
            key={bot.id}
            type="button"
            aria-pressed={pressed}
            disabled={disabled}
            onClick={() => onToggleBot(bot.id)}
            className={`flex min-h-[48px] items-center gap-2.5 rounded-sm border-[1.5px] px-3 py-2 text-left transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
              pressed
                ? 'border-green bg-mint-soft'
                : 'border-line bg-paper hover:border-green-light'
            }`}
          >
            <BotAvatar
              seed={bot.avatarSeed}
              mood={bot.mood}
              size={34}
              showStatusDot
              decorative
            />
            <span className="min-w-0 flex-1">
              <span className="block truncate font-black text-ink">
                {bot.name}
              </span>
              <span className="block truncate text-[12px] text-muted">
                {t(statusKey(bot.status))}
                {bot.description ? ` · ${bot.description}` : ''}
              </span>
            </span>
            <span
              aria-hidden="true"
              className={`grid h-[22px] w-[22px] shrink-0 place-items-center rounded-xs border ${
                pressed
                  ? 'border-green-600 bg-green-600 text-paper'
                  : 'border-line-strong bg-paper'
              }`}
            >
              {pressed ? <Check className="h-3.5 w-3.5" /> : null}
            </span>
          </button>
        );
      })}
      {humans.map((human) => {
        const pressed = humanIds.includes(human.userId);
        return (
          <button
            key={human.userId}
            type="button"
            aria-pressed={pressed}
            disabled={disabled}
            onClick={() => onToggleHuman(human.userId)}
            className={`flex min-h-[48px] items-center gap-2.5 rounded-sm border-[1.5px] px-3 py-2 text-left transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
              pressed
                ? 'border-blue bg-blue-tint'
                : 'border-line bg-paper hover:border-blue-line'
            }`}
          >
            <span className="grid h-[34px] w-[34px] shrink-0 place-items-center rounded-sm bg-hex-3 text-[12px] font-black text-paper">
              {initials(human.displayName)}
            </span>
            <span className="min-w-0 flex-1">
              <span className="block truncate font-black text-ink">
                {human.displayName}
              </span>
              <span className="block truncate text-[12px] text-muted">
                {t('humanBadge')} · {roles(human.role)}
                {human.roleDescription?.trim()
                  ? ` · ${human.roleDescription.trim()}`
                  : ''}
              </span>
            </span>
            <span
              aria-hidden="true"
              className={`grid h-[22px] w-[22px] shrink-0 place-items-center rounded-xs border ${
                pressed
                  ? 'border-blue bg-blue text-paper'
                  : 'border-line-strong bg-paper'
              }`}
            >
              {pressed ? <Check className="h-3.5 w-3.5" /> : null}
            </span>
          </button>
        );
      })}
    </div>
  );
}
