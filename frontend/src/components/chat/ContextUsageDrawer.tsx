// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { X } from 'lucide-react';
import { type ReactNode, useEffect, useRef } from 'react';
import { useTranslations } from 'next-intl';

/** Slide-over sheet for the context usage panel; Escape or the scrim closes it. */
export function ContextUsageDrawer({
  onClose,
  className = '',
  children,
}: {
  onClose: () => void;
  /** Extra classes, for example to hide the sheet where an aside shows the panel. */
  className?: string;
  children: ReactNode;
}) {
  const t = useTranslations('chat.contextUsage');
  const closeRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    closeRef.current?.focus();
    function onKey(event: KeyboardEvent) {
      if (event.key === 'Escape') onClose();
    }
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [onClose]);
  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label={t('title')}
      className={`fixed inset-0 z-50 flex justify-end bg-overlay ${className}`.trim()}
      onClick={onClose}
    >
      <div
        className="flex h-full w-full max-w-[380px] flex-col border-l border-line bg-paper-2 p-4 shadow-card-hover"
        onClick={(event) => event.stopPropagation()}
      >
        <div className="mb-3 flex justify-end">
          <button
            ref={closeRef}
            type="button"
            aria-label={t('closeDrawer')}
            onClick={onClose}
            className="grid h-11 w-11 place-items-center rounded-sm border border-line bg-paper text-ink-2 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            <X className="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto">{children}</div>
      </div>
    </div>
  );
}
