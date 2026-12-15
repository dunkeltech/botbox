// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Loader2, X } from 'lucide-react';
import { useTranslations } from 'next-intl';
import type {
  AttachmentErrorKey,
  StagedDraftAttachment,
} from '@/components/chat/useAttachmentComposer';

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${Math.round(kb)} KB`;
  return `${(kb / 1024).toFixed(1)} MB`;
}

/**
 * Displays pending image thumbnails above a composer input with upload state,
 * 44px accessible remove buttons, and amber validation/upload alerts.
 */
export function ComposerAttachmentsBar({
  items,
  errorKey,
  onRemove,
  onDismissError,
}: {
  items: StagedDraftAttachment[];
  errorKey: AttachmentErrorKey | null;
  onRemove: (localId: string) => void;
  onDismissError: () => void;
}) {
  const t = useTranslations('chat.attachments');

  if (items.length === 0 && !errorKey) return null;

  return (
    <div className="space-y-2 border-b border-line px-3 py-2.5">
      {errorKey ? (
        <div
          role="alert"
          className="flex items-center justify-between gap-2 rounded-sm border border-amber-line bg-amber-tint px-3 py-1.5 text-[13px] font-bold text-amber"
        >
          <span>{t(`errors.${errorKey}`)}</span>
          <button
            type="button"
            onClick={onDismissError}
            aria-label={t('dismissError')}
            className="grid h-11 w-11 shrink-0 place-items-center rounded-sm text-amber transition-colors hover:bg-paper focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            <X className="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
      ) : null}

      {items.length > 0 ? (
        <ul
          className="flex flex-wrap gap-2.5"
          aria-label={t('stagedListLabel')}
        >
          {items.map((item) => (
            <li
              key={item.localId}
              className="group relative flex items-center gap-2 rounded-sm border border-line bg-paper-2 p-1.5 pr-1"
            >
              <div className="relative h-12 w-12 shrink-0 overflow-hidden rounded-xs border border-line bg-paper">
                {/* Blob preview object URL from local file selection. */}
                {/* eslint-disable-next-line @next/next/no-img-element */}
                <img
                  src={item.previewUrl}
                  alt={item.filename}
                  className="h-full w-full object-cover"
                />
                {item.status === 'uploading' ? (
                  <span
                    aria-label={t('uploading', { name: item.filename })}
                    className="absolute inset-0 grid place-items-center bg-dark/50 text-paper"
                  >
                    <Loader2
                      className="h-4 w-4 animate-spin"
                      aria-hidden="true"
                    />
                  </span>
                ) : null}
              </div>
              <div className="min-w-0 max-w-[140px]">
                <p className="truncate text-[12px] font-bold text-ink">
                  {item.filename}
                </p>
                <p className="text-[11px] text-muted">
                  {item.status === 'uploading'
                    ? t('uploadingShort')
                    : formatBytes(item.sizeBytes)}
                </p>
              </div>
              <button
                type="button"
                onClick={() => onRemove(item.localId)}
                aria-label={t('remove', { name: item.filename })}
                className="grid h-11 w-11 shrink-0 place-items-center rounded-sm text-muted transition-colors hover:bg-paper hover:text-ink focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}
