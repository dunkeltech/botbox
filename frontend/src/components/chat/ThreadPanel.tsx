// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useQuery } from '@tanstack/react-query';
import {
  ArrowLeft,
  MessagesSquare,
  Paperclip,
  Send,
  Users,
  X,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';

import { ChatTimestamp } from '@/components/chat/ChatTimestamp';
import {
  ChatTranscriptRow,
  type ThreadOpener,
} from '@/components/chat/ChatTranscriptRow';
import { ComposerAttachmentsBar } from '@/components/chat/ComposerAttachmentsBar';
import { MarkdownMessage } from '@/components/chat/MarkdownMessage';
import { MessageAttachments } from '@/components/chat/MessageAttachments';
import { StopTurnButton } from '@/components/chat/StopTurnButton';
import { buildToolTrace } from '@/components/chat/toolTrace';
import { turnFailureKey } from '@/components/chat/turnFailure';
import { useAttachmentComposer } from '@/components/chat/useAttachmentComposer';
import { useChatScroll } from '@/components/chat/useChatScroll';
import { useConversationHistory } from '@/components/chat/useConversationHistory';
import { initials } from '@/components/team/text';
import { Alert, BotAvatar, Button } from '@/components/ui';
import { ApiClientError, requestJson } from '@/lib/api-client';
import type { WorkspaceRole } from '@/types/api';
import type { components } from '@/types/openapi.gen';

type Message = components['schemas']['ChatMessage'];
type History = components['schemas']['ChatHistory'];
type SecretControl = Parameters<typeof ChatTranscriptRow>[0]['secretControl'];

/** Who wrote a thread message, as the conversation names them. */
export interface ThreadSpeaker {
  name: string;
  kind: 'you' | 'bot' | 'human' | 'system';
  avatarSeed?: string;
}

/**
 * Opens one thread per conversation and restores focus to the control that
 * opened it. `onOpenChange` lets a parent swap its side panel for the thread.
 */
export function useMessageThread(
  conversationKey: string,
  onOpenChange?: (open: boolean) => void,
  /** Each new value closes the thread, for example when the page shows another side panel. */
  closeSignal = 0,
) {
  const [selected, setSelected] = useState<{ key: string; root: Message }>();
  const trigger = useRef<HTMLButtonElement>(null);
  const notify = useRef(onOpenChange);
  notify.current = onOpenChange;
  const lastCloseSignal = useRef(closeSignal);
  useEffect(() => {
    if (lastCloseSignal.current === closeSignal) return;
    lastCloseSignal.current = closeSignal;
    setSelected(undefined);
  }, [closeSignal]);
  const root = selected?.key === conversationKey ? selected.root : undefined;
  const open = root !== undefined;
  useEffect(() => {
    notify.current?.(open);
  }, [open]);
  useEffect(() => () => notify.current?.(false), []);
  const openThread: ThreadOpener = (message, button) => {
    trigger.current = button;
    setSelected({ key: conversationKey, root: message });
  };
  return {
    root,
    openThread,
    closeThread: () => {
      setSelected(undefined);
      trigger.current?.focus();
    },
  };
}

const layoutClasses = {
  // Docked as a full-height column beside the team transcript.
  column: 'lg:static lg:z-auto lg:w-[380px] lg:shrink-0 lg:border-l',
  // Docked as a card in the bot workspace chat view.
  card: 'lg:static lg:z-auto lg:w-[380px] lg:shrink-0 lg:overflow-hidden lg:rounded-lg lg:border lg:shadow-card',
  // Slides over the page where no column is free, such as the split view.
  overlay:
    'lg:bottom-0 lg:left-auto lg:top-0 lg:w-[380px] lg:border-l lg:shadow-card-hover',
} as const;

/**
 * Shows a thread beside its conversation and posts replies with the parent
 * conversation's rights. Below `lg` it fills the screen. With `host` it renders
 * into a column that the page reserves for it.
 */
export function ThreadPanel({
  workspaceId,
  userId,
  conversationPath,
  root,
  canPost,
  role,
  context,
  layout,
  host,
  subtitle,
  hint,
  bubbles = false,
  speaker,
  botName,
  botAvatarSeed,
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
  context: 'group' | 'direct';
  layout: keyof typeof layoutClasses;
  host?: HTMLElement | null;
  subtitle: string;
  hint: string;
  /** Render the viewer's replies as right-aligned bubbles, like the bot workspace. */
  bubbles?: boolean;
  speaker: (message: Message) => ThreadSpeaker;
  botName: (id: string) => string;
  botAvatarSeed: (id: string) => string;
  secretControl: SecretControl;
  onChanged: () => Promise<void>;
  onClose: () => void;
}) {
  const t = useTranslations('chat.thread');
  const chat = useTranslations('chat');
  const team = useTranslations('team');
  const headingId = useId();
  const [draft, setDraft] = useState('');
  const [sending, setSending] = useState(false);
  const [sendError, setSendError] = useState(false);
  const [olderError, setOlderError] = useState(false);
  const inputRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const closeRef = useRef<HTMLButtonElement>(null);
  const pending = useRef<{
    id: string;
    content: string;
    attachmentIds: string[];
  } | null>(null);
  const preparePrepend = useRef<() => void>(() => {});
  const path = conversationPath + '/messages';
  const attachmentsBasePath = conversationPath + '/attachments';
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
  // A deleted root or revoked access both answer 404, and the panel must not
  // tell them apart.
  const notFound =
    history.error instanceof ApiClientError && history.error.status === 404;
  const attachments = useAttachmentComposer({
    attachmentsBasePath,
    canAttach: canPost && !notFound,
  });
  const openTurns =
    history.data?.turns.filter(({ status }) => status !== 'completed') ?? [];

  useEffect(() => {
    (canPost ? inputRef.current : closeRef.current)?.focus();
  }, [canPost]);

  async function submit() {
    const ids = attachments.attachmentIds;
    if (
      !canPost ||
      !history.isSuccess ||
      (!draft.trim() && ids.length === 0) ||
      attachments.isUploading ||
      sending
    )
      return;
    if (new TextEncoder().encode(draft).length > 8192) {
      setSendError(true);
      return;
    }
    // Retrying the same text + attachments reuses its ID, so a lost response cannot post twice.
    const samePending =
      pending.current &&
      pending.current.content === draft &&
      pending.current.attachmentIds.length === ids.length &&
      pending.current.attachmentIds.every((id, i) => id === ids[i]);
    const request = samePending
      ? pending.current!
      : { id: crypto.randomUUID(), content: draft, attachmentIds: ids };
    pending.current = request;
    setSending(true);
    setSendError(false);
    try {
      await requestJson(path, {
        method: 'POST',
        body: {
          id: request.id,
          content: request.content,
          ...(request.attachmentIds.length > 0
            ? { attachmentIds: request.attachmentIds }
            : {}),
          threadRootId: root.id,
        },
      });
      pending.current = null;
      setDraft('');
      attachments.clearAfterSend();
      await Promise.all([history.refetch(), onChanged()]);
      scroll.scrollToBottom();
    } catch {
      setSendError(true);
    } finally {
      setSending(false);
      inputRef.current?.focus();
    }
  }

  function badge(who: ThreadSpeaker) {
    if (who.kind !== 'bot' && who.kind !== 'human') return null;
    return (
      <span
        className={`rounded-xs px-1.5 py-0.5 text-[11px] font-black uppercase tracking-[0.06em] ${
          who.kind === 'bot'
            ? 'bg-mint-soft text-green-600'
            : 'bg-blue-tint text-blue'
        }`}
      >
        {team(who.kind === 'bot' ? 'botBadge' : 'humanBadge')}
      </span>
    );
  }

  function renderMessage(message: Message) {
    const who = speaker(message);
    if (bubbles && who.kind === 'you') {
      return (
        <article className="flex flex-col items-end gap-1">
          <p className="flex items-baseline gap-1.5 text-[13px] text-muted">
            <span className="font-bold text-ink">{who.name}</span>
            <ChatTimestamp iso={message.createdAt} align="end" />
          </p>
          <div className="max-w-[85%] rounded-[14px_14px_4px_14px] bg-dark px-3.5 py-2.5 text-[14px] leading-[1.55] text-paper">
            <MarkdownMessage content={message.content} tone="dark" />
          </div>
        </article>
      );
    }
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
            className="grid h-8 w-8 shrink-0 place-items-center rounded-sm bg-dark text-[12px] font-black text-paper"
          >
            {initials(who.name)}
          </span>
        )}
        <div className="min-w-0 flex-1">
          <p className="flex flex-wrap items-baseline gap-x-2">
            <span className="text-[15px] font-black text-ink">{who.name}</span>
            {badge(who)}
            <ChatTimestamp
              iso={message.createdAt}
              className="text-[12px] text-muted"
            />
          </p>
          {message.content ||
          !(message.attachments && message.attachments.length > 0) ? (
            <MarkdownMessage
              content={message.content}
              className="mt-0.5 break-words text-[15px] leading-[1.55] text-ink"
            />
          ) : null}
          <MessageAttachments
            attachments={message.attachments}
            basePath={attachmentsBasePath}
          />
        </div>
      </article>
    );
  }

  const parent = history.data?.threadRoot ?? root;
  const followerId = history.data?.threadBotId;
  const replyCount = parent.replyCount ?? 0;
  const strong = (chunks: ReactNode) => (
    <strong className="font-black">{chunks}</strong>
  );
  let followNote: ReactNode = null;
  if (followerId) {
    followNote = (
      <div className="flex items-center gap-2.5 rounded-sm border border-mint-line bg-mint-soft px-3 py-2 text-[13px] leading-[1.4] text-dark">
        <BotAvatar seed={botAvatarSeed(followerId)} size={26} decorative />
        <p>
          {t.rich(context === 'direct' ? 'followsDirect' : 'followsGroup', {
            name: botName(followerId),
            strong,
          })}
        </p>
      </div>
    );
  } else if (history.isSuccess && context === 'group') {
    const rootBot = parent.senderType === 'bot' ? parent.senderBotId : '';
    followNote = (
      <div className="flex min-h-11 items-center gap-2.5 rounded-sm border border-line bg-paper-2 px-3 py-2 text-[13px] leading-[1.4] text-ink-2">
        {rootBot ? (
          <BotAvatar
            seed={botAvatarSeed(rootBot)}
            mood="offline"
            size={26}
            decorative
          />
        ) : (
          <Users className="h-[18px] w-[18px] shrink-0" aria-hidden="true" />
        )}
        <p>
          {rootBot
            ? t.rich('botLeft', { name: speaker(parent).name, strong })
            : t.rich('noBot', { strong })}
        </p>
      </div>
    );
  }

  const panel = (
    <aside
      aria-labelledby={headingId}
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          event.stopPropagation();
          onClose();
        }
      }}
      className={
        'fixed inset-0 z-40 flex min-h-0 flex-col border-line bg-paper ' +
        layoutClasses[layout]
      }
    >
      <header className="flex shrink-0 items-center gap-1.5 bg-terminal py-2 pl-1.5 pr-3 lg:gap-2.5 lg:border-b lg:border-line lg:bg-paper lg:py-2.5 lg:pl-5">
        <button
          ref={closeRef}
          type="button"
          className="order-1 grid h-11 w-11 shrink-0 place-items-center rounded-sm text-paper transition-colors duration-150 hover:bg-dark focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green lg:order-2 lg:text-ink-2 lg:hover:bg-mint-soft"
          aria-label={t('close')}
          onClick={onClose}
        >
          <ArrowLeft className="h-5 w-5 lg:hidden" aria-hidden="true" />
          <X className="hidden h-5 w-5 lg:block" aria-hidden="true" />
        </button>
        <div className="order-2 min-w-0 flex-1 lg:order-1">
          <h2
            id={headingId}
            className="text-[17px] font-black leading-tight text-paper lg:text-[18px] lg:text-ink"
          >
            {t('title')}
          </h2>
          <p className="truncate text-[13px] text-on-dark-muted lg:text-muted">
            {subtitle}
          </p>
        </div>
      </header>

      {followNote ? (
        <div className="shrink-0 px-4 pt-3">{followNote}</div>
      ) : null}

      <div
        ref={scroll.logRef}
        onScroll={scroll.onScroll}
        onLoadCapture={scroll.onMediaLoad}
        role="log"
        aria-label={t('history')}
        className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-4 py-3"
      >
        {renderMessage(parent)}
        {replyCount > 0 && (
          <div className="flex items-center gap-3 text-[13px] font-bold text-muted">
            <span>{t('replies', { count: replyCount })}</span>
            <span aria-hidden="true" className="h-px flex-1 bg-line" />
          </div>
        )}
        {notFound ? (
          <div className="flex flex-col gap-2.5 rounded-sm bg-paper-2 p-3.5">
            <p className="font-black text-ink">{t('notFoundTitle')}</p>
            <p className="text-[14px] text-ink-2">{t('notFoundBody')}</p>
            <Button
              variant="secondary"
              className="self-start"
              onClick={onClose}
            >
              {t('close')}
            </Button>
          </div>
        ) : history.isError || olderError ? (
          <Alert
            tone="warning"
            action={
              <Button
                variant="secondary"
                onClick={() => {
                  setOlderError(false);
                  void history.refetch();
                }}
              >
                {t('retry')}
              </Button>
            }
          >
            {t('loadError')}
          </Alert>
        ) : null}
        {history.isPending && (
          <div
            role="status"
            aria-label={t('loading')}
            className="flex flex-col gap-3"
          >
            {[0, 1].map((row) => (
              <div key={row} className="flex gap-2.5">
                <span className="h-8 w-8 shrink-0 rounded-sm bg-line" />
                <span className="flex flex-1 flex-col gap-1.5">
                  <span className="h-2.5 w-2/5 rounded-xs bg-line" />
                  <span className="h-2.5 w-4/5 rounded-xs bg-paper-2" />
                </span>
              </div>
            ))}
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
        {history.isSuccess &&
          messages.length === 0 &&
          openTurns.length === 0 && (
            <div className="flex flex-col items-center gap-1.5 rounded-sm bg-paper-2 px-2 py-3.5 text-center">
              <MessagesSquare
                className="h-[22px] w-[22px] text-green-600"
                aria-hidden="true"
              />
              <p className="font-black text-ink">{t('emptyTitle')}</p>
              <p className="text-[14px] text-ink-2">{t('emptyBody')}</p>
            </div>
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
        {openTurns.length > 0 && (
          <div className="flex flex-col gap-2" aria-live="polite">
            {openTurns.map((turn) => {
              const name = botName(turn.botId ?? '');
              if (
                turn.status === 'failed' ||
                turn.status === 'budget_exceeded'
              ) {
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
                  className="flex min-h-11 items-center gap-2.5 text-[14px] font-bold text-blue"
                >
                  <BotAvatar
                    seed={botAvatarSeed(turn.botId ?? '')}
                    mood={turn.status === 'running' ? 'thinking' : 'idle'}
                    size={26}
                    decorative
                  />
                  <span className="min-w-0 flex-1">
                    {chat(
                      turn.status === 'queued'
                        ? 'botQueued'
                        : turn.status === 'waiting_secret'
                          ? 'botWaitingSecret'
                          : 'thinking',
                      { name },
                    )}
                  </span>
                  {turn.status === 'running' && canPost && (
                    <StopTurnButton
                      botName={name}
                      path={conversationPath + '/turns/' + turn.id + '/stop'}
                      forcePath={
                        conversationPath + '/turns/' + turn.id + '/force-stop'
                      }
                      requested={turn.stopRequested}
                      refresh={history.refetch}
                    />
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {canPost && !notFound && (
        <div className="shrink-0 px-4 pb-[max(1rem,env(safe-area-inset-bottom))] pt-1">
          {sendError && (
            <div
              role="alert"
              className="mb-2 flex flex-col gap-1.5 rounded-sm border-[1.5px] border-dashed border-amber-line bg-amber-tint p-3"
            >
              <p className="font-black text-amber">{t('sendError')}</p>
              <p className="text-[14px] text-ink-2">{t('sendErrorBody')}</p>
            </div>
          )}
          <form
            onSubmit={(event) => {
              event.preventDefault();
              void submit();
            }}
            {...attachments.dragHandlers}
            className={`rounded-md border-[1.5px] bg-paper focus-within:border-green-600 ${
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
            <textarea
              ref={inputRef}
              aria-label={t('reply')}
              placeholder={t('placeholder')}
              value={draft}
              onChange={(event) => setDraft(event.target.value)}
              onPaste={attachments.handlePaste}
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
              className="block min-h-11 w-full resize-none bg-transparent px-3.5 pb-1 pt-3 text-[15px] text-ink outline-none placeholder:text-muted"
            />
            <div className="flex items-center justify-between p-1.5">
              <div>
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
                  disabled={sending}
                  aria-label={chat('attachments.attachButton')}
                  onClick={() => fileInputRef.current?.click()}
                  className="grid h-11 w-11 place-items-center rounded-sm text-ink-2 transition-colors hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green disabled:cursor-not-allowed disabled:opacity-50"
                >
                  <Paperclip className="h-4 w-4" aria-hidden="true" />
                </button>
              </div>
              <Button
                type="submit"
                className="h-10 w-11 shrink-0 !px-0"
                disabled={
                  sending ||
                  !history.isSuccess ||
                  attachments.isUploading ||
                  (!draft.trim() && attachments.attachmentIds.length === 0)
                }
                aria-label={chat(sending ? 'sending' : 'send')}
              >
                <Send className="h-4 w-4 shrink-0" aria-hidden="true" />
              </Button>
            </div>
          </form>
          <p className="mt-2 text-[13px] text-muted">{hint}</p>
        </div>
      )}
    </aside>
  );

  return host ? createPortal(panel, host) : panel;
}
