// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Paperclip, Send } from 'lucide-react';
import {
  useEffect,
  useId,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import { useTranslations } from 'next-intl';
import { ComposerAttachmentsBar } from '@/components/chat/ComposerAttachmentsBar';
import { useAttachmentComposer } from '@/components/chat/useAttachmentComposer';
import { Button } from '@/components/ui';

type Draft = { text: string; sending: boolean };
const emptyDraft: Draft = { text: '', sending: false };

/** Keeps chat drafts and in-flight sends available while the active composer changes. */
export function createDirectMessageDraftStore() {
  const drafts = new Map<string, Draft>();
  const listeners = new Set<() => void>();
  return {
    read: (key: string) => drafts.get(key) ?? emptyDraft,
    write(key: string, value: Draft) {
      if (value.text || value.sending) {
        drafts.set(key, value);
      } else {
        drafts.delete(key);
      }
      listeners.forEach((listener) => listener());
    },
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}

export type DirectMessageDraftStore = ReturnType<
  typeof createDirectMessageDraftStore
>;

/** Keeps draft updates local to the composer shared by both direct chat layouts. */
export function DirectMessageComposer({
  name,
  chatName,
  draftStore,
  draftKey = '',
  prefill,
  canChat,
  showPrivacyHint,
  attachmentsBasePath,
  postMessage,
  onSent,
  onSendError,
}: {
  name: string;
  chatName?: string;
  draftStore?: DirectMessageDraftStore;
  draftKey?: string;
  prefill?: { text: string; nonce: number } | null;
  canChat: boolean;
  showPrivacyHint: boolean;
  attachmentsBasePath?: string;
  postMessage?: (content: string, attachmentIds?: string[]) => Promise<unknown>;
  onSent: () => Promise<void>;
  onSendError: (hasError: boolean) => void;
}) {
  const t = useTranslations('chat');
  const tTeam = useTranslations('team');
  const inputId = useId();
  const fieldRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [localStore] = useState(createDirectMessageDraftStore);
  const store = draftStore ?? localStore;
  const { text: draft, sending } = useSyncExternalStore(
    store.subscribe,
    () => store.read(draftKey),
    () => emptyDraft,
  );
  const attachments = useAttachmentComposer({
    attachmentsBasePath,
    canAttach: canChat && Boolean(postMessage),
  });
  useEffect(() => {
    if (!prefill?.text) return;
    store.write(draftKey, { text: prefill.text, sending: false });
    requestAnimationFrame(() => {
      fieldRef.current?.focus();
    });
  }, [prefill?.nonce, prefill?.text, draftKey, store]);
  const placeholder = chatName
    ? t('messageInChat', { name, chatName })
    : t('messagePlaceholder', { name });
  const canSubmitContent =
    Boolean(draft.trim()) || attachments.attachmentIds.length > 0;

  async function submitDraft() {
    const current = store.read(draftKey);
    const hasAttachments = attachments.attachmentIds.length > 0;
    if (
      !canChat ||
      !postMessage ||
      (!current.text.trim() && !hasAttachments) ||
      attachments.isUploading ||
      current.sending
    )
      return;
    store.write(draftKey, { ...current, sending: true });
    onSendError(false);
    try {
      await postMessage(
        current.text,
        hasAttachments ? attachments.attachmentIds : undefined,
      );
      store.write(draftKey, { text: '', sending: true });
      attachments.clearAfterSend();
      await onSent();
    } catch {
      onSendError(true);
    } finally {
      store.write(draftKey, { ...store.read(draftKey), sending: false });
    }
  }

  return (
    <form
      onSubmit={(event) => {
        event.preventDefault();
        void submitDraft();
      }}
      {...attachments.dragHandlers}
      className={`overflow-hidden rounded-md border-[1.5px] bg-paper focus-within:border-green-600 ${
        attachments.isDragging
          ? 'border-green-600 bg-mint-soft/40'
          : 'border-line-strong'
      }`}
    >
      <ComposerAttachmentsBar
        items={attachments.items}
        errorKey={attachments.errorKey}
        onRemove={attachments.removeItem}
        onDismissError={attachments.dismissError}
      />
      <label htmlFor={inputId} className="sr-only">
        {t('message')}
      </label>
      <textarea
        ref={fieldRef}
        id={inputId}
        rows={2}
        maxLength={8192}
        value={draft}
        disabled={!canChat || sending}
        placeholder={placeholder}
        onChange={(event) =>
          store.write(draftKey, { text: event.target.value, sending: false })
        }
        onPaste={attachments.handlePaste}
        onKeyDown={(event) => {
          if (event.key === 'Enter' && !event.shiftKey) {
            event.preventDefault();
            void submitDraft();
          }
        }}
        className="block w-full resize-none border-0 bg-transparent px-3.5 pt-3 text-[15px] text-ink outline-none placeholder:text-muted disabled:cursor-not-allowed disabled:bg-paper-2"
      />
      <div className="flex items-center justify-between gap-2 px-2 pb-2 pt-1">
        <div className="flex min-w-0 items-center gap-1.5">
          {attachmentsBasePath ? (
            <>
              <input
                ref={fileInputRef}
                type="file"
                accept="image/png,image/jpeg,image/webp,image/gif"
                multiple
                aria-hidden="true"
                tabIndex={-1}
                className="sr-only"
                onChange={(event) => {
                  if (event.target.files) {
                    void attachments.addFiles(event.target.files);
                  }
                  event.target.value = '';
                }}
              />
              <button
                type="button"
                disabled={!canChat || sending || !postMessage}
                aria-label={t('attachments.attachButton')}
                onClick={() => fileInputRef.current?.click()}
                className="grid h-11 w-11 shrink-0 place-items-center rounded-sm text-ink-2 transition-colors hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green disabled:cursor-not-allowed disabled:opacity-50"
              >
                <Paperclip className="h-4 w-4" aria-hidden="true" />
              </button>
            </>
          ) : null}
          <span className="truncate text-[12px] text-muted">
            {showPrivacyHint ? tTeam('dmPrivacyHint', { name }) : ''}
          </span>
        </div>
        <Button
          type="submit"
          aria-label={sending ? t('sending') : t('send')}
          disabled={
            !canChat ||
            sending ||
            !postMessage ||
            attachments.isUploading ||
            !canSubmitContent
          }
          className="min-h-[40px] px-3.5"
        >
          <Send className="h-4 w-4" aria-hidden="true" />
          <span className="sr-only">{sending ? t('sending') : t('send')}</span>
        </Button>
      </div>
    </form>
  );
}
