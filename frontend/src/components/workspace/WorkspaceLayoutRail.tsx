// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Columns2, MessageSquareText } from 'lucide-react';
import { useTranslations } from 'next-intl';

export type WorkspaceView = 'chat' | 'computer';

/**
 * Switches the bot workspace between the wide chat and the split view with
 * the computer. It is a vertical rail on large screens and a compact row on
 * small ones, so the switch stays one tap away on every viewport.
 */
export function WorkspaceLayoutRail({
  value,
  onChange,
}: {
  value: WorkspaceView;
  onChange: (next: WorkspaceView) => void;
}) {
  const t = useTranslations('workspace');
  const options = [
    {
      value: 'chat' as const,
      label: t('layout.chat'),
      Icon: MessageSquareText,
    },
    { value: 'computer' as const, label: t('layout.split'), Icon: Columns2 },
  ];

  return (
    <div
      role="group"
      aria-label={t('viewLabel')}
      className="flex shrink-0 gap-1 self-start rounded-md border border-line bg-paper p-1 lg:sticky lg:top-4 lg:w-[80px] lg:flex-col lg:items-center lg:gap-1.5 lg:rounded-lg lg:p-2"
    >
      {options.map(({ value: option, label, Icon }) => {
        const selected = value === option;
        return (
          <button
            key={option}
            type="button"
            aria-pressed={selected}
            onClick={() => onChange(option)}
            className={`inline-flex min-h-[44px] items-center gap-2 rounded-sm px-3.5 text-[14px] font-bold transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green lg:h-14 lg:w-16 lg:flex-col lg:justify-center lg:gap-0.5 lg:px-0 lg:text-[12px] ${
              selected
                ? 'bg-dark text-paper'
                : 'text-ink-2 hover:bg-paper-2 hover:text-ink'
            }`}
          >
            <Icon className="h-5 w-5" aria-hidden="true" />
            <span>{label}</span>
          </button>
        );
      })}
    </div>
  );
}
