// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { ChevronLeft, ChevronRight, Download, ImageOff, X } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { requestBlob } from '@/lib/api-client';
import type { components } from '@/types/openapi.gen';

type ChatAttachment = components['schemas']['ChatAttachment'];

function AttachmentThumbnail({
  attachment,
  basePath,
  tone,
  onOpen,
  url,
  failed,
}: {
  attachment: ChatAttachment;
  basePath: string;
  tone: 'light' | 'dark';
  onOpen: () => void;
  url: string | undefined;
  failed: boolean;
}) {
  const t = useTranslations('chat.attachments');
  const borderClass =
    tone === 'dark'
      ? 'border-paper/20 bg-paper/10 text-paper'
      : 'border-line bg-paper-2 text-ink';

  return (
    <button
      type="button"
      onClick={onOpen}
      data-testid={`chat-attachment-${attachment.id}`}
      aria-label={t('open', { name: attachment.filename })}
      className={`group relative flex min-h-11 min-w-11 max-w-[260px] flex-col overflow-hidden rounded-sm border text-left transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${borderClass}`}
      data-attachment-path={`${basePath}/${attachment.id}`}
    >
      {url ? (
        // Authenticated blob object URL fetched via requestBlob.
        // eslint-disable-next-line @next/next/no-img-element
        <img
          src={url}
          alt={attachment.filename}
          className="max-h-56 w-auto max-w-full object-contain"
        />
      ) : failed ? (
        <span className="flex h-24 w-40 flex-col items-center justify-center gap-1 px-3 text-[12px] text-amber">
          <ImageOff className="h-5 w-5" aria-hidden="true" />
          <span className="truncate max-w-full">{t('loadFailed')}</span>
        </span>
      ) : (
        <span
          aria-hidden="true"
          className="block h-28 w-44 animate-pulse bg-line/40"
        />
      )}
    </button>
  );
}

/**
 * Renders 1-4 image attachments inside a chat message bubble using authenticated
 * blob object URLs and opens an accessible modal Lightbox on activation.
 */
export function MessageAttachments({
  attachments,
  basePath,
  tone = 'light',
}: {
  attachments?: ChatAttachment[];
  basePath?: string;
  tone?: 'light' | 'dark';
}) {
  const t = useTranslations('chat.attachments');
  const [blobUrls, setBlobUrls] = useState<Record<string, string>>({});
  const [failedIds, setFailedIds] = useState<Record<string, boolean>>({});
  const [activeIndex, setActiveIndex] = useState<number | null>(null);
  const openerRef = useRef<HTMLButtonElement | null>(null);
  const closeButtonRef = useRef<HTMLButtonElement | null>(null);

  const list = attachments ?? [];
  const idsKey = list.map((a) => a.id).join(',');

  useEffect(() => {
    if (!basePath || list.length === 0) return;
    let active = true;
    const created: string[] = [];

    for (const att of list) {
      const path = `${basePath}/${encodeURIComponent(att.id)}`;
      void requestBlob(path)
        .then((blob) => {
          const objectUrl = URL.createObjectURL(blob);
          if (!active) {
            URL.revokeObjectURL(objectUrl);
            return;
          }
          created.push(objectUrl);
          setBlobUrls((prev) => ({ ...prev, [att.id]: objectUrl }));
        })
        .catch(() => {
          if (!active) return;
          setFailedIds((prev) => ({ ...prev, [att.id]: true }));
        });
    }

    return () => {
      active = false;
      for (const u of created) {
        URL.revokeObjectURL(u);
      }
      setBlobUrls({});
      setFailedIds({});
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [basePath, idsKey]);

  const count = list.length;

  useEffect(() => {
    if (activeIndex === null) return;
    closeButtonRef.current?.focus();

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        setActiveIndex(null);
      } else if (event.key === 'ArrowLeft' && count > 1) {
        event.preventDefault();
        setActiveIndex((prev) =>
          prev === null ? null : (prev - 1 + count) % count,
        );
      } else if (event.key === 'ArrowRight' && count > 1) {
        event.preventDefault();
        setActiveIndex((prev) => (prev === null ? null : (prev + 1) % count));
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      openerRef.current?.focus();
    };
  }, [activeIndex, count]);

  if (!basePath || list.length === 0) return null;

  const activeAttachment =
    activeIndex !== null && activeIndex >= 0 && activeIndex < list.length
      ? list[activeIndex]
      : null;
  const activeUrl = activeAttachment
    ? blobUrls[activeAttachment.id]
    : undefined;

  return (
    <>
      <div
        className="mt-1.5 flex flex-wrap gap-2"
        data-testid="message-attachments"
      >
        {list.map((att, index) => (
          <AttachmentThumbnail
            key={att.id}
            attachment={att}
            basePath={basePath}
            tone={tone}
            url={blobUrls[att.id]}
            failed={Boolean(failedIds[att.id])}
            onOpen={() => {
              openerRef.current = document.activeElement as HTMLButtonElement;
              setActiveIndex(index);
            }}
          />
        ))}
      </div>

      {activeAttachment && typeof document !== 'undefined'
        ? createPortal(
            <div
              role="dialog"
              aria-modal="true"
              aria-label={activeAttachment.filename}
              className="fixed inset-0 z-50 flex flex-col items-center justify-center bg-dark/80 p-4"
              onClick={(event) => {
                if (event.target === event.currentTarget) {
                  setActiveIndex(null);
                }
              }}
            >
              <div className="mb-3 flex w-full max-w-4xl items-center justify-between gap-3 rounded-sm bg-paper px-3 py-2 text-ink">
                <div className="min-w-0 flex-1">
                  <p className="truncate text-[14px] font-black">
                    {activeAttachment.filename}
                  </p>
                  <p className="text-[12px] text-muted">
                    {activeAttachment.width} × {activeAttachment.height}
                  </p>
                </div>
                <div className="flex items-center gap-1.5">
                  {activeUrl ? (
                    <a
                      href={activeUrl}
                      download={activeAttachment.filename}
                      aria-label={t('download', {
                        name: activeAttachment.filename,
                      })}
                      className="inline-flex h-11 min-w-11 items-center gap-1.5 rounded-sm border border-line px-3 text-[13px] font-bold text-ink transition-colors hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                    >
                      <Download className="h-4 w-4" aria-hidden="true" />
                      <span>{t('downloadLabel')}</span>
                    </a>
                  ) : null}
                  <button
                    ref={closeButtonRef}
                    type="button"
                    onClick={() => setActiveIndex(null)}
                    aria-label={t('close')}
                    className="grid h-11 w-11 place-items-center rounded-sm text-ink transition-colors hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                  >
                    <X className="h-5 w-5" aria-hidden="true" />
                  </button>
                </div>
              </div>

              <div className="relative flex max-h-[80vh] w-full max-w-4xl items-center justify-center">
                {count > 1 ? (
                  <button
                    type="button"
                    aria-label={t('previous')}
                    onClick={() =>
                      setActiveIndex((prev) =>
                        prev === null ? 0 : (prev - 1 + count) % count,
                      )
                    }
                    className="mr-2 grid h-11 w-11 shrink-0 place-items-center rounded-sm bg-paper text-ink shadow transition-colors hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                  >
                    <ChevronLeft className="h-5 w-5" aria-hidden="true" />
                  </button>
                ) : null}

                <div className="flex max-h-[80vh] flex-1 items-center justify-center overflow-hidden rounded-sm bg-paper-2 p-2">
                  {activeUrl ? (
                    // Authenticated blob URL loaded in Lightbox dialog.
                    // eslint-disable-next-line @next/next/no-img-element
                    <img
                      src={activeUrl}
                      alt={activeAttachment.filename}
                      className="max-h-[76vh] w-auto max-w-full object-contain"
                    />
                  ) : (
                    <p className="p-6 text-sm text-muted">
                      {failedIds[activeAttachment.id]
                        ? t('loadFailed')
                        : t('loading')}
                    </p>
                  )}
                </div>

                {count > 1 ? (
                  <button
                    type="button"
                    aria-label={t('next')}
                    onClick={() =>
                      setActiveIndex((prev) =>
                        prev === null ? 0 : (prev + 1) % count,
                      )
                    }
                    className="ml-2 grid h-11 w-11 shrink-0 place-items-center rounded-sm bg-paper text-ink shadow transition-colors hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                  >
                    <ChevronRight className="h-5 w-5" aria-hidden="true" />
                  </button>
                ) : null}
              </div>
            </div>,
            document.body,
          )
        : null}
    </>
  );
}
