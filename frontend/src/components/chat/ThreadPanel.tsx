// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useQuery } from '@tanstack/react-query';
import { ArrowLeft, Send, X } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useRef, useState } from 'react';

import { ChatTimestamp } from '@/components/chat/ChatTimestamp';
import {
  ChatTranscriptRow,
  type ThreadOpener,
} from '@/components/chat/ChatTranscriptRow';
import { MarkdownMessage } from '@/components/chat/MarkdownMessage';
import { StopTurnButton } from '@/components/chat/StopTurnButton';
import { buildToolTrace } from '@/components/chat/toolTrace';
import { turnFailureKey } from '@/components/chat/turnFailure';
import { useChatScroll } from '@/components/chat/useChatScroll';
import { useConversationHistory } from '@/components/chat/useConversationHistory';
import { Alert, BotAvatar, Button } from '@/components/ui';
import { requestJson } from '@/lib/api-client';
import type { WorkspaceRole } from '@/types/api';
import type { components } from '@/types/openapi.gen';

type Message = components['schemas']['ChatMessage'];
type History = components['schemas']['ChatHistory'];
type SecretControl = Parameters<typeof ChatTranscriptRow>[0]['secretControl'];

interface Speaker {
  name: string;
  avatarSeed?: string;
}

/** Opens one thread per conversation and restores focus to its message action. */
export function useMessageThread(conversationKey: string) {
  const [selected, setSelected] = useState<{ key: string; root: Message }>();
  const trigger = useRef<HTMLButtonElement>(null);
  const openThread: ThreadOpener = (root, button) => {
    trigger.current = button;
    setSelected({ key: conversationKey, root });
  };
  return {
    root: selected?.key === conversationKey ? selected.root : undefined,
    openThread,
    closeThread: () => {
      setSelected(undefined);
      trigger.current?.focus();
    },
  };
}

/** Displays and posts replies using the parent conversation's authorization. */
export function ThreadPanel({
  workspaceId,
  userId,
  conversationPath,
  root,
  canPost,
  role,
  floating,
  speaker,
  botName,
  secretControl,
  onChanged,
  onClose,
}: {
  workspaceId: string;
  userId: string;
  conversationPath: string;
  root: Message;
  canPost: boolean;
  role: WorkspaceRole;
  floating?: boolean;
  speaker: (message: Message) => Speaker;
  botName: (id: string) => string;
  secretControl: SecretControl;
  onChanged: () => Promise<void>;
  onClose: () => void;
}) {
  const t = useTranslations('chat.thread');
  const chat = useTranslations('chat');
  const [draft, setDraft] = useState('');
  const [sending, setSending] = useState(false);
  const [sendError, setSendError] = useState(false);
  const [olderError, setOlderError] = useState(false);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const closeRef = useRef<HTMLButtonElement>(null);
  const pending = useRef<{ id: string; content: string } | null>(null);
  const preparePrepend = useRef<() => void>(() => {});
  const path = conversationPath + '/messages';
  const threadPath = path + '?thread=' + encodeURIComponent(root.id);
  const history = useQuery({
    queryKey: ['chat-thread', workspaceId, userId, conversationPath, root.id],
    queryFn: () => requestJson<History>(threadPath),
    refetchInterval: 3000,
  });
  const { rawMessages, hasMore, loadingOlder, loadOlder } =
    useConversationHistory({
      conversationKey: threadPath,
      latestPage: history.data,
      fetchOlderPage: (before) =>
        requestJson<History>(threadPath + '&before=' + before),
      preparePrepend: () => preparePrepend.current(),
      onError: () => setOlderError(true),
    });
  const trace = buildToolTrace({
    messages: rawMessages,
    turns: history.data?.turns,
    imagePathForMessage: (id) => path + '/' + id + '/tool-image',
  });
  const messages = trace.chatMessages;
  const scroll = useChatScroll({
    conversationKey: threadPath,
    messageCount: messages.length,
    firstMessageId: messages[0]?.id ?? '',
    lastMessageId: messages.at(-1)?.id ?? '',
  });
  preparePrepend.current = scroll.preparePrepend;

  useEffect(() => {
    (canPost ? inputRef.current : closeRef.current)?.focus();
  }, [canPost]);

  async function submit() {
    if (!canPost || !history.isSuccess || !draft.trim() || sending) return;
    if (new TextEncoder().encode(draft).length > 8192) {
      setSendError(true);
      return;
    }
    const request =
      pending.current?.content === draft
        ? pending.current
        : { id: crypto.randomUUID(), content: draft };
    pending.current = request;
    setSending(true);
    setSendError(false);
    try {
      await requestJson(path, {
        method: 'POST',
        body: { ...request, threadRootId: root.id },
      });
      pending.current = null;
      setDraft('');
      await Promise.all([history.refetch(), onChanged()]);
      scroll.scrollToBottom();
    } catch {
      setSendError(true);
    } finally {
      setSending(false);
      inputRef.current?.focus();
    }
  }

  function renderMessage(message: Message) {
    const who = speaker(message);
    return (
      <article className="flex items-start gap-2.5">
        {message.senderType === 'bot' ? (
          <BotAvatar
            seed={who.avatarSeed ?? message.senderBotId ?? message.id}
            size={32}
            decorative
          />
        ) : (
          <span
            aria-hidden="true"
            className="grid h-8 w-8 shrink-0 place-items-center rounded-sm bg-mint-soft text-[12px] font-black text-ink"
          >
            {who.name
              .trim()
              .split(/\s+/)
              .slice(0, 2)
              .map((part) => part[0])
              .join('')
              .toUpperCase()}
          </span>
        )}
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-x-2">
            <span className="text-[14px] font-bold text-ink">{who.name}</span>
            <ChatTimestamp
              iso={message.createdAt}
              className="text-[12px] text-muted"
            />
          </div>
          <MarkdownMessage
            content={message.content}
            className="mt-0.5 break-words text-[15px] leading-[1.55] text-ink"
          />
        </div>
      </article>
    );
  }

  const following = history.data?.threadBotId;
  const replyCount =
    history.data?.threadRoot?.replyCount ?? root.replyCount ?? 0;
  return (
    <aside
      aria-label={t('title')}
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          event.stopPropagation();
          onClose();
        }
      }}
      className={
        'fixed inset-0 z-40 flex min-h-0 flex-col border-line bg-paper ' +
        (floating
          ? 'lg:bottom-0 lg:left-auto lg:top-0 lg:w-[380px] lg:border-l lg:shadow-card-hover'
          : 'lg:static lg:z-auto lg:w-[min(380px,45%)] lg:shrink-0 lg:border-l')
      }
    >
      <header className="flex shrink-0 items-center gap-2 border-b border-line px-3 py-1 lg:justify-between">
        <h2 className="order-2 text-[18px] font-black text-ink lg:order-1">
          {t('title')}
        </h2>
        <button
          ref={closeRef}
          type="button"
          className="order-1 grid h-11 w-11 place-items-center rounded-sm text-ink-2 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-green lg:order-2"
          aria-label={t('close')}
          onClick={onClose}
        >
          <ArrowLeft className="h-5 w-5 lg:hidden" aria-hidden="true" />
          <X className="hidden h-5 w-5 lg:block" aria-hidden="true" />
        </button>
      </header>
      <div className="max-h-[40%] shrink-0 space-y-3 overflow-y-auto border-b border-line bg-paper-2 p-4">
        {renderMessage(history.data?.threadRoot ?? root)}
        {following && (
          <p className="text-[13px] text-muted">
            {t('following', { name: botName(following) })}
          </p>
        )}
      </div>
      <div
        ref={scroll.logRef}
        onScroll={scroll.onScroll}
        onLoadCapture={scroll.onMediaLoad}
        role="log"
        aria-label={t('history')}
        className="min-h-0 flex-1 space-y-4 overflow-y-auto p-4"
      >
        {(history.isError || olderError) && (
          <Alert tone="warning">{t('loadError')}</Alert>
        )}
        {history.isPending && (
          <p role="status" className="text-[13px] text-muted">
            {t('loading')}
          </p>
        )}
        {replyCount > 0 && (
          <div className="flex items-center gap-3 text-[13px] text-muted">
            <span>{t('replies', { count: replyCount })}</span>
            <span aria-hidden="true" className="h-px flex-1 bg-line" />
          </div>
        )}
        {hasMore && (
          <Button
            variant="secondary"
            disabled={loadingOlder}
            onClick={() => {
              setOlderError(false);
              void loadOlder();
            }}
          >
            {chat(loadingOlder ? 'loadingOlder' : 'older')}
          </Button>
        )}
        {history.isSuccess && messages.length === 0 && (
          <p className="text-[13px] text-muted">{t('empty')}</p>
        )}
        {messages.map((message) => (
          <ChatTranscriptRow
            key={message.id}
            message={message}
            workspaceId={workspaceId}
            role={role}
            secretControl={secretControl}
            canManageMemory={() => false}
            refreshHistory={async () => {
              await history.refetch();
            }}
            toolTurnsAfter={null}
            renderMessage={() => renderMessage(message)}
          />
        ))}
      </div>
      <div
        className="max-h-40 shrink-0 space-y-2 overflow-y-auto px-4"
        aria-live="polite"
      >
        {history.data?.turns
          .filter(({ status }) => status !== 'completed')
          .map((turn) => {
            const name = botName(turn.botId ?? '');
            if (turn.status === 'failed' || turn.status === 'budget_exceeded') {
              return (
                <Alert key={turn.id} tone="warning">
                  {chat(turnFailureKey(turn.errorCode))}
                </Alert>
              );
            }
            if (turn.status === 'interrupted') return null;
            return (
              <div
                key={turn.id}
                className="flex items-center justify-between gap-2 text-[13px] font-bold text-blue"
              >
                {chat(
                  turn.status === 'queued'
                    ? 'botQueued'
                    : turn.status === 'waiting_secret'
                      ? 'botWaitingSecret'
                      : 'thinking',
                  { name },
                )}
                {turn.status === 'running' && canPost && (
                  <StopTurnButton
                    botName={name}
                    path={conversationPath + '/turns/' + turn.id + '/stop'}
                    requested={turn.stopRequested}
                    refresh={history.refetch}
                  />
                )}
              </div>
            );
          })}
      </div>
      {canPost && (
        <div className="shrink-0 border-t border-line p-3 pb-[max(0.75rem,env(safe-area-inset-bottom))]">
          {sendError && <Alert tone="warning">{t('sendError')}</Alert>}
          <form
            onSubmit={(event) => {
              event.preventDefault();
              void submit();
            }}
            className="flex items-end gap-2 rounded-md border border-line-strong bg-paper-2 p-2 focus-within:border-green-600"
          >
            <textarea
              ref={inputRef}
              aria-label={t('reply')}
              placeholder={t('placeholder')}
              value={draft}
              onChange={(event) => setDraft(event.target.value)}
              readOnly={sending}
              maxLength={8192}
              rows={2}
              onKeyDown={(event) => {
                if (
                  event.key === 'Enter' &&
                  !event.shiftKey &&
                  !event.nativeEvent.isComposing
                ) {
                  event.preventDefault();
                  void submit();
                }
              }}
              className="min-h-11 min-w-0 flex-1 resize-none bg-transparent px-1 text-[15px] text-ink outline-none placeholder:text-muted"
            />
            <Button
              type="submit"
              className="h-11 w-11 shrink-0 !px-0"
              disabled={sending || !history.isSuccess || !draft.trim()}
              aria-label={chat(sending ? 'sending' : 'send')}
            >
              <Send className="h-4 w-4 shrink-0" aria-hidden="true" />
            </Button>
          </form>
        </div>
      )}
    </aside>
  );
}
