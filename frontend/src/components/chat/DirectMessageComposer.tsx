// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Send } from 'lucide-react';
import {
  useEffect,
  useId,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import { useTranslations } from 'next-intl';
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
  postMessage?: (content: string) => Promise<unknown>;
  onSent: () => Promise<void>;
  onSendError: (hasError: boolean) => void;
}) {
  const t = useTranslations('chat');
  const tTeam = useTranslations('team');
  const inputId = useId();
  const fieldRef = useRef<HTMLTextAreaElement>(null);
  const [localStore] = useState(createDirectMessageDraftStore);
  const store = draftStore ?? localStore;
  const { text: draft, sending } = useSyncExternalStore(
    store.subscribe,
    () => store.read(draftKey),
    () => emptyDraft,
  );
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

  async function submitDraft() {
    const current = store.read(draftKey);
    if (!canChat || !postMessage || !current.text.trim() || current.sending)
      return;
    store.write(draftKey, { ...current, sending: true });
    onSendError(false);
    try {
      await postMessage(current.text);
      store.write(draftKey, { text: '', sending: true });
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
      className="overflow-hidden rounded-md border-[1.5px] border-line-strong bg-paper focus-within:border-green-600"
    >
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
        onKeyDown={(event) => {
          if (event.key === 'Enter' && !event.shiftKey) {
            event.preventDefault();
            void submitDraft();
          }
        }}
        className="block w-full resize-none border-0 bg-transparent px-3.5 pt-3 text-[15px] text-ink outline-none placeholder:text-muted disabled:cursor-not-allowed disabled:bg-paper-2"
      />
      <div className="flex items-center justify-between gap-2 px-3 pb-2 pt-1">
        <span className="text-[12px] text-muted">
          {showPrivacyHint ? tTeam('dmPrivacyHint', { name }) : ''}
        </span>
        <Button
          type="submit"
          aria-label={sending ? t('sending') : t('send')}
          disabled={!canChat || sending || !postMessage || !draft.trim()}
          className="min-h-[40px] px-3.5"
        >
          <Send className="h-4 w-4" aria-hidden="true" />
          <span className="sr-only">{sending ? t('sending') : t('send')}</span>
        </Button>
      </div>
    </form>
  );
}
