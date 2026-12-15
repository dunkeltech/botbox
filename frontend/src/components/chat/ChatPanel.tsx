// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { turnFailureKey } from '@/components/chat/turnFailure';
import { ResetBotSessionButton } from '@/components/chat/ResetBotSessionButton';
import { connectConversation } from '@/lib/conversation-events';

import { ArrowLeftRight, X } from 'lucide-react';
import Link from 'next/link';
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { Alert, BotAvatar, Button } from '@/components/ui';
import { getAccessToken, requestJson } from '@/lib/api-client';
import { ChatDayDivider } from '@/components/chat/ChatDayDivider';
import { ChatTimestamp } from '@/components/chat/ChatTimestamp';
import { isDayBoundary, localDayKey } from '@/components/chat/chatDate';
import {
  describeToolMessage,
  type ToolCopy,
} from '@/components/chat/toolMessage';
import {
  buildToolTrace,
  type ToolTraceSummary,
  type ToolTraceTurn,
} from '@/components/chat/toolTrace';
import {
  ChatTranscriptRow,
  UnattachedToolTurnRow,
} from '@/components/chat/ChatTranscriptRow';
import { ChatTurnToolChip } from '@/components/chat/ChatTurnToolChip';
import {
  DirectMessageComposer,
  type DirectMessageDraftStore,
} from '@/components/chat/DirectMessageComposer';
import { LiveToolStatusBar } from '@/components/chat/LiveToolStatusBar';
import { MessageAttachments } from '@/components/chat/MessageAttachments';
import { StopTurnButton } from '@/components/chat/StopTurnButton';
import { ToolCallsSidebar } from '@/components/chat/ToolCallsSidebar';
import { ToolImage } from '@/components/chat/ToolImage';
import { BrokerTakeoverModal } from '@/components/chat/BrokerTakeoverModal';
import { MarkdownMessage } from '@/components/chat/MarkdownMessage';
import { SecretRequestModal } from '@/components/chat/SecretRequestModal';
import { useSecretRequestControl } from '@/components/chat/useSecretRequestControl';
import { useChatScroll } from '@/components/chat/useChatScroll';
import { ThreadPanel, useMessageThread } from '@/components/chat/ThreadPanel';
import {
  ThreadActivityNotice,
  type ThreadPeople,
} from '@/components/chat/ThreadSummary';
import { useConversationHistory } from '@/components/chat/useConversationHistory';
import {
  approvalForMessage,
  canDecideApproval,
} from '@/components/team/approvals';
import {
  approvalsQueryKey,
  useApprovalDecision,
  useApprovalList,
} from '@/components/team/useApprovals';
import { contextUsageQueryKey } from '@/components/chat/contextUsage';
import { canManageBot } from '@/lib/rbac';
import type { Bot, WorkspaceRole } from '@/types/api';
import type { components } from '@/types/openapi.gen';

type Conversation = components['schemas']['ChatConversation'];
type History = components['schemas']['ChatHistory'];
type BudgetSummary = components['schemas']['BudgetSummary'];

export function ToolMessageView({
  workspaceId,
  conversationId,
  messageId,
  kind,
  content,
  className = '',
}: {
  workspaceId: string;
  conversationId: string;
  messageId: string;
  kind: string;
  content: string;
  className?: string;
}) {
  const t = useTranslations('chat');
  const copy = describeToolMessage(kind, content);
  if (!copy) return null;
  return (
    <div
      className={`mt-1.5 rounded-sm border border-line bg-paper-2 px-3 py-2 text-[13px] text-ink-2 ${className}`.trim()}
    >
      <ToolLine
        copy={copy}
        imagePath={`/api/workspaces/${workspaceId}/conversations/${conversationId}/messages/${messageId}/tool-image`}
        alt={t('toolImageAlt')}
      />
    </div>
  );
}

function ToolLine({
  copy,
  imagePath,
  alt,
}: {
  copy: ToolCopy;
  imagePath: string;
  alt: string;
}) {
  const t = useTranslations('chat');
  const text = copy.values ? t(copy.key, copy.values) : t(copy.key);
  return (
    <div>
      <p className="font-mono text-[12px] text-ink-2">{text}</p>
      {copy.image ? <ToolImage path={imagePath} alt={alt} /> : null}
    </div>
  );
}

/**
 * Private direct-message chat panel shared by Bot Workspace (`session` bubbles)
 * and Team Chat DMs (`slack` message rows).
 */
export function ChatPanel({
  workspaceId,
  userId,
  botId,
  botMode,
  selectedConversationId,
  chatName,
  draftStore,
  name,
  avatarSeed,
  canChat = true,
  canManage,
  role,
  transcriptQuery = '',
  variant = 'session',
  hideHeader = false,
  expandHistory = false,
  selectedToolTurnKey = null,
  onInspectToolTurn,
  onToolTraceChange,
  selectedGitSnapshotId = null,
  selectedGitFilePath = null,
  onInspectGitChange,
  draftPrefill = null,
  scrollRequest = null,
  threadHost,
  onThreadOpenChange,
  closeThreadSignal,
}: {
  workspaceId: string;
  userId: string;
  botId: string;
  botMode?: Bot['llmMode'];
  /** With an explicit selection the parent opens the default chat and owns switching. */
  selectedConversationId?: string | null;
  chatName?: string;
  draftStore?: DirectMessageDraftStore;
  name: string;
  avatarSeed: string;
  canChat?: boolean;
  canManage?: boolean;
  role?: WorkspaceRole;
  /** Client-side filter for the team search field. Empty shows the whole history. */
  transcriptQuery?: string;
  /** Visual layout: 'session' uses right-aligned dark user bubbles; 'slack' uses Slack-style rows. */
  variant?: 'session' | 'slack';
  /** Hide the panel heading when wrapped inside a parent header (e.g. Session card or DM header). */
  hideHeader?: boolean;
  /** Let the transcript fill a height-constrained workspace chat view. */
  expandHistory?: boolean;
  /** Highlighted turn key currently focused in the Tool Calls sidebar. */
  selectedToolTurnKey?: string | null;
  /** Open and focus the given tool turn in the parent sidebar or workspace tab. */
  onInspectToolTurn?: (turnKey: string) => void;
  /** Notify parent container whenever parsed tool-call trace state updates. */
  onToolTraceChange?: (trace: ToolTraceSummary) => void;
  /** Highlighted Git snapshot ID currently focused in the Changes panel. */
  selectedGitSnapshotId?: string | null;
  /** Highlighted file path inside the focused Git snapshot. */
  selectedGitFilePath?: string | null;
  /** Opens the Changes panel or wide Diff Viewer for a Git change card. */
  onInspectGitChange?: (
    changes: components['schemas']['ChatMessageGitChanges'],
    filePath?: string,
  ) => void;
  /** Pre-fills the composer when asking the bot about a file from the diff viewer. */
  draftPrefill?: { text: string; nonce: number } | null;
  /** Imperative request to scroll a reply message back into view from the sidebar. */
  scrollRequest?: { messageId: string; nonce: number } | null;
  /** Column the page reserves for an open thread. Without it the thread docks or floats here. */
  threadHost?: HTMLElement | null;
  /** Lets the page swap its side panel for the thread while one is open. */
  onThreadOpenChange?: (open: boolean) => void;
  /** Each new value closes an open thread. */
  closeThreadSignal?: number;
}) {
  const t = useTranslations('chat');
  const tChats = useTranslations('workspace.chats');
  const tTeam = useTranslations('team');
  const client = useQueryClient();
  const [error, setError] = useState(false);
  const [livePreview, setLivePreview] = useState<{
    conversationPath: string;
    text: string;
  } | null>(null);
  const base = `/api/workspaces/${workspaceId}`;
  const effectiveRole: WorkspaceRole = role ?? (canChat ? 'member' : 'viewer');

  const conversation = useQuery({
    queryKey: ['dm', workspaceId, userId, botId],
    enabled: canChat && selectedConversationId === undefined,
    queryFn: () =>
      requestJson<Conversation>(`${base}/bots/${botId}/dm`, { method: 'POST' }),
  });
  const conversationId =
    selectedConversationId === undefined
      ? conversation.data?.id
      : selectedConversationId;
  const conversationPath = base + '/conversations/' + conversationId;
  const live =
    livePreview?.conversationPath === conversationPath ? livePreview.text : '';
  const thread = useMessageThread(
    workspaceId + '/' + userId + '/' + conversationId,
    onThreadOpenChange,
    closeThreadSignal,
  );
  // The bot of a direct message answers in every thread of that chat.
  const threadPeople: ThreadPeople = {
    sender: (sender) =>
      sender.senderType === 'bot' ? { name, avatarSeed } : { name: t('you') },
    botName: () => name,
    botAvatarSeed: () => avatarSeed,
    follower: () => botId,
  };
  const history = useQuery({
    queryKey: ['chat', workspaceId, userId, conversationId],
    enabled: !!conversationId,
    queryFn: () =>
      requestJson<History>(`${base}/conversations/${conversationId}/messages`),
    refetchInterval: 3000,
  });
  const budget = useQuery({
    queryKey: ['budget', workspaceId, botId],
    queryFn: () => requestJson<BudgetSummary>(`${base}/budgets?botId=${botId}`),
    refetchInterval: 10000,
  });
  const botMeta = useQuery({
    queryKey: ['bot', workspaceId, botId],
    enabled: canManage === undefined && effectiveRole === 'member',
    queryFn: () => requestJson<Bot>(`${base}/bots/${botId}`),
  });
  const approvalList = useApprovalList(workspaceId);
  const {
    decide,
    busyId,
    error: decisionError,
  } = useApprovalDecision(workspaceId);
  const canManageMemory =
    canManage ??
    (effectiveRole === 'owner' ||
      effectiveRole === 'admin' ||
      (effectiveRole === 'member' &&
        canManageBot(effectiveRole, userId, botMeta.data)));

  useEffect(() => {
    if (!conversationId) return;
    const token = getAccessToken();
    if (!token) return;
    let deltasSinceMessage = false;
    const onMessage = (message: MessageEvent<string>) => {
      try {
        const data: unknown = JSON.parse(message.data);
        if (typeof data !== 'object' || data === null) return;
        if ('ThreadRootID' in data) {
          if ('Kind' in data && data.Kind !== 'text_delta') {
            void client.invalidateQueries({
              queryKey: [
                'chat-thread',
                workspaceId,
                userId,
                conversationPath,
                data.ThreadRootID,
              ],
            });
            void client.invalidateQueries({
              queryKey: ['chat', workspaceId, userId, conversationId],
            });
          }
          return;
        }
        if (
          'Kind' in data &&
          (data.Kind === 'text_delta' || data.Kind === 'message') &&
          'Text' in data &&
          typeof data.Text === 'string' &&
          data.Text !== ''
        ) {
          const text = data.Text;
          if (data.Kind === 'text_delta' || !deltasSinceMessage) {
            const separator = deltasSinceMessage ? '' : '\n\n';
            setLivePreview((previous) => {
              const earlier =
                previous?.conversationPath === conversationPath
                  ? previous.text
                  : '';
              return {
                conversationPath,
                text: (earlier ? earlier + separator + text : text).slice(
                  -1048576,
                ),
              };
            });
          }
          // Keep the preview in the same paragraphs as the stored reply.
          deltasSinceMessage = data.Kind === 'text_delta';
        }
        if (
          'Kind' in data &&
          (data.Kind === 'tool_call' ||
            data.Kind === 'tool_result' ||
            data.Kind === 'card')
        ) {
          void client.invalidateQueries({ queryKey: ['bots', workspaceId] });
          void client.invalidateQueries({
            queryKey: ['chat', workspaceId, userId, conversationId],
          });
        }
        if ('conversationId' in data) {
          void client.invalidateQueries({
            queryKey: ['chat', workspaceId, userId, conversationId],
          });
          void client.invalidateQueries({
            queryKey: approvalsQueryKey(workspaceId),
          });
        }
        if ('Kind' in data && data.Kind === 'status') {
          void client.invalidateQueries({ queryKey: ['bots', workspaceId] });
          // A turn that starts or ends changes the bot's context usage.
          void client.invalidateQueries({
            queryKey: contextUsageQueryKey(workspaceId, conversationId),
          });
          if (
            'Status' in data &&
            (data.Status === 'idle' || data.Status === 'offline')
          ) {
            setLivePreview(null);
            deltasSinceMessage = false;
          }
          void client.invalidateQueries({
            queryKey: ['chat', workspaceId, userId, conversationId],
          });
          void client.invalidateQueries({
            queryKey: approvalsQueryKey(workspaceId),
          });
        }
      } catch {
        setError(true);
      }
    };
    return connectConversation(
      workspaceId,
      conversationId,
      getAccessToken,
      onMessage,
      () => {
        void client.invalidateQueries({
          queryKey: ['chat', workspaceId, userId, conversationId],
        });
        void client.invalidateQueries({ queryKey: ['bots', workspaceId] });
        void client.invalidateQueries({
          queryKey: approvalsQueryKey(workspaceId),
        });
      },
    );
  }, [conversationId, conversationPath, workspaceId, userId, client]);

  const [localToolTurnKey, setLocalToolTurnKey] = useState<string | null>(null);
  const [localDrawerOpen, setLocalDrawerOpen] = useState(false);

  const runningTurn = history.data?.turns.find(
    (item) => item.status === 'running',
  );
  const turn = runningTurn ?? history.data?.turns[0];
  const active = turn?.status === 'queued' || turn?.status === 'running';
  const waitingSecret = turn?.status === 'waiting_secret';

  async function refreshHistory() {
    await client.invalidateQueries({
      queryKey: ['chat', workspaceId, userId, conversationId],
    });
  }
  const secretControl = useSecretRequestControl(workspaceId, refreshHistory);

  const preparePrependRef = useRef<() => void>(() => {});
  const fetchOlderPage = useCallback(
    (beforePosition: number) =>
      requestJson<History>(
        `${base}/conversations/${conversationId}/messages?before=${beforePosition}`,
      ),
    [base, conversationId],
  );
  const { rawMessages, hasMore, loadingOlder, loadOlder } =
    useConversationHistory({
      conversationKey: conversationId ?? '',
      latestPage: history.data,
      fetchOlderPage,
      preparePrepend: () => preparePrependRef.current(),
      onError: () => setError(true),
    });

  const trace = useMemo(
    () =>
      buildToolTrace({
        messages: rawMessages,
        turns: history.data?.turns,
        imagePathForMessage: (messageId) =>
          conversationId
            ? `${base}/conversations/${conversationId}/messages/${messageId}/tool-image`
            : '',
      }),
    [rawMessages, history.data?.turns, base, conversationId],
  );

  useEffect(() => {
    onToolTraceChange?.(trace);
  }, [trace, onToolTraceChange]);

  const messages = useMemo(() => {
    const needle = transcriptQuery.trim().toLowerCase();
    return trace.chatMessages.filter(
      (message) =>
        needle === '' || message.content.toLowerCase().includes(needle),
    );
  }, [trace.chatMessages, transcriptQuery]);

  const isSlack = variant === 'slack';
  const { logRef, onScroll, onMediaLoad, scrollToBottom, preparePrepend } =
    useChatScroll({
      conversationKey: conversationId ?? '',
      messageCount: messages.length,
      firstMessageId: messages[0]?.id ?? '',
      lastMessageId: messages[messages.length - 1]?.id ?? '',
      liveText: live,
      onReachTop: () => {
        void loadOlder();
      },
    });
  preparePrependRef.current = preparePrepend;

  useEffect(() => {
    if (!scrollRequest?.messageId || !logRef.current) return;
    const target = logRef.current.querySelector<HTMLElement>(
      `[data-message-id="${CSS.escape(scrollRequest.messageId)}"]`,
    );
    if (target && typeof target.scrollIntoView === 'function') {
      target.scrollIntoView({ block: 'center', behavior: 'smooth' });
    }
  }, [scrollRequest, logRef]);

  function handleInspectTurn(turnKey: string) {
    if (onInspectToolTurn) {
      onInspectToolTurn(turnKey);
      return;
    }
    setLocalToolTurnKey(turnKey);
    setLocalDrawerOpen(true);
  }

  const effectiveSelectedTurnKey = onInspectToolTurn
    ? selectedToolTurnKey
    : localToolTurnKey;
  const liveToolTurn = trace.turns.find(
    (item) =>
      item.turnKey === runningTurn?.id &&
      item.steps.some((step) => step.status === 'running'),
  );

  function renderUnattachedToolTurns(turns: ToolTraceTurn[]) {
    return turns.map((turn) => (
      <UnattachedToolTurnRow
        key={turn.turnKey}
        turn={turn}
        name={name}
        avatarSeed={avatarSeed}
        layout={isSlack ? 'slack' : 'session'}
        selected={effectiveSelectedTurnKey === turn.turnKey}
        onInspect={handleInspectTurn}
      />
    ));
  }

  function renderConversationMessage(message: History['messages'][number]) {
    if (
      message.kind === 'system' ||
      message.kind === 'card' ||
      message.senderType === 'system'
    ) {
      return (
        <div
          data-message-id={message.id}
          className="flex items-center gap-2 rounded-sm border border-mint-line bg-mint-soft px-3.5 py-2 text-[13px] text-dark"
        >
          <ArrowLeftRight
            className="h-4 w-4 shrink-0 text-green-600"
            aria-hidden="true"
          />
          <span>{message.content}</span>
        </div>
      );
    }

    const isUser = message.senderType === 'user';
    const attachedTurn = trace.turnsByReplyId.get(message.id);

    if (!isSlack && isUser) {
      return (
        // Keep sr-only's position: absolute contained within the scrollable log
        // so off-viewport messages cannot inflate documentElement.scrollHeight.
        <article
          data-message-id={message.id}
          className="relative flex flex-col items-end"
        >
          <span className="sr-only">{t('you')}</span>
          <div className="max-w-[88%] rounded-[14px_14px_4px_14px] bg-dark px-3.5 py-2.5 text-[14px] leading-[1.5] text-paper">
            {message.content ? (
              <MarkdownMessage content={message.content} tone="dark" />
            ) : null}
            <MessageAttachments
              attachments={message.attachments}
              basePath={
                conversationId
                  ? `${base}/conversations/${conversationId}/attachments`
                  : undefined
              }
              tone="dark"
            />
          </div>
          <ChatTimestamp
            iso={message.createdAt}
            align="end"
            className="mt-1 text-[11px] text-muted"
          />
        </article>
      );
    }

    return (
      <article
        data-message-id={message.id}
        className="flex items-start gap-2.5"
      >
        {isUser ? (
          <span className="grid h-9 w-9 shrink-0 place-items-center rounded-sm bg-dark text-[12px] font-black text-paper">
            {t('you').slice(0, 2).toUpperCase()}
          </span>
        ) : (
          <BotAvatar
            seed={avatarSeed}
            mood={active ? 'thinking' : 'idle'}
            size={isSlack ? 36 : 28}
            decorative
          />
        )}
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-2">
            <span className="text-[14px] font-black text-ink">
              {isUser ? t('you') : name}
            </span>
            {isSlack && !isUser ? (
              <span className="rounded-xs bg-mint-soft px-1.5 py-0.5 text-[11px] font-black uppercase tracking-[0.06em] text-green-600">
                {tTeam('botBadge')}
              </span>
            ) : null}
            <ChatTimestamp
              iso={message.createdAt}
              className="text-[12px] text-muted"
            />
          </div>
          {message.content ||
          !(message.attachments && message.attachments.length > 0) ? (
            <MarkdownMessage
              content={message.content || t('toolCall')}
              className="mt-0.5 text-[15px] leading-[1.55] text-ink"
            />
          ) : null}
          <MessageAttachments
            attachments={message.attachments}
            basePath={
              conversationId
                ? `${base}/conversations/${conversationId}/attachments`
                : undefined
            }
          />
          {attachedTurn ? (
            <ChatTurnToolChip
              turn={attachedTurn}
              selected={effectiveSelectedTurnKey === attachedTurn.turnKey}
              onInspect={handleInspectTurn}
            />
          ) : null}
        </div>
      </article>
    );
  }

  const transcript = (
    <section
      className="flex min-h-0 min-w-0 flex-1 flex-col gap-3"
      aria-label={t('title', { name })}
    >
      {!hideHeader ? (
        <div className="flex items-center gap-3">
          <BotAvatar
            seed={avatarSeed}
            mood={active ? 'thinking' : 'idle'}
            size={32}
          />
          <h2 className="text-[20px] font-black text-ink">
            {t('title', { name })}
          </h2>
        </div>
      ) : null}

      <div className="flex flex-wrap items-center justify-between gap-x-2">
        <p className="text-[13px] text-muted">{t('privacy')}</p>
        {canChat && canManageMemory && conversationId && botMode === 'cli' ? (
          <ResetBotSessionButton
            workspaceId={workspaceId}
            conversationId={conversationId}
            botId={botId}
            botName={name}
          />
        ) : null}
      </div>

      {!canChat ? <Alert tone="warning">{t('viewer')}</Alert> : null}
      {error || conversation.isError || history.isError ? (
        <Alert tone="warning">{t('error')}</Alert>
      ) : null}
      {budget.data?.budgets.some((b) => b.warning) ? (
        <Alert tone="warning">
          {budget.data.budgets.some((b) => b.exceeded)
            ? t('budgetExceeded')
            : t('budgetWarning')}
        </Alert>
      ) : null}

      {(() => {
        const leadingStartIso = trace.leadingUnattachedTurns[0]?.startedAt;
        const leadingDayKey = leadingStartIso
          ? localDayKey(leadingStartIso)
          : '';
        return (
          <div
            ref={logRef}
            onScroll={onScroll}
            onLoadCapture={onMediaLoad}
            className={`relative flex min-h-[220px] flex-1 flex-col gap-3 overflow-y-auto pr-1 ${
              isSlack || expandHistory ? '' : 'max-h-[480px]'
            }`}
            role="log"
            aria-label={t('history')}
          >
            {hasMore ? (
              <div className="flex justify-center">
                <Button
                  variant="secondary"
                  disabled={loadingOlder}
                  onClick={() => void loadOlder()}
                >
                  {loadingOlder ? t('loadingOlder') : t('older')}
                </Button>
              </div>
            ) : null}

            {selectedConversationId &&
            history.isSuccess &&
            rawMessages.length === 0 &&
            !live ? (
              <p className="my-auto p-4 text-center text-sm text-muted">
                {tChats('emptyChat')}
              </p>
            ) : null}

            {leadingStartIso ? (
              <ChatDayDivider dateIso={leadingStartIso} />
            ) : null}

            {renderUnattachedToolTurns(trace.leadingUnattachedTurns)}

            {messages.map((message, index) => {
              const matchedApproval =
                message.kind === 'approval' && conversationId
                  ? approvalForMessage(
                      approvalList.data?.approvals ?? [],
                      message.id,
                      conversationId,
                    )
                  : undefined;
              return (
                <Fragment key={message.id}>
                  {isDayBoundary(messages, index, leadingDayKey) ? (
                    <ChatDayDivider dateIso={message.createdAt} />
                  ) : null}
                  <ChatTranscriptRow
                    message={message}
                    thread={{
                      open: thread.root?.id === message.id,
                      onOpen: thread.openThread,
                      people: threadPeople,
                      align:
                        !isSlack && message.senderType === 'user'
                          ? 'end'
                          : 'start',
                    }}
                    workspaceId={workspaceId}
                    role={effectiveRole}
                    secretControl={secretControl}
                    approval={
                      message.kind === 'approval'
                        ? {
                            matched: matchedApproval,
                            botName: name,
                            avatarSeed,
                            canDecide: matchedApproval
                              ? canDecideApproval(
                                  effectiveRole,
                                  matchedApproval,
                                )
                              : false,
                            busy: busyId === matchedApproval?.id,
                            errorKey:
                              matchedApproval &&
                              decisionError?.id === matchedApproval.id
                                ? decisionError.key
                                : null,
                            onDecide: matchedApproval
                              ? (decision) =>
                                  void decide(matchedApproval.id, decision)
                              : undefined,
                          }
                        : undefined
                    }
                    memoryBotId={botId}
                    canManageMemory={() => canManageMemory}
                    gitChangeControl={{
                      selectedSnapshotId: selectedGitSnapshotId,
                      selectedFilePath: selectedGitFilePath,
                      onInspect: onInspectGitChange,
                    }}
                    refreshHistory={refreshHistory}
                    toolTurnsAfter={renderUnattachedToolTurns(
                      trace.unattachedTurnsByAnchor.get(message.id) ?? [],
                    )}
                    renderMessage={() => renderConversationMessage(message)}
                  />
                </Fragment>
              );
            })}

            {live ? (
              <div
                className="flex items-start gap-2.5 rounded-sm border border-blue-line bg-blue-tint/40 p-2.5"
                aria-live="polite"
              >
                <BotAvatar
                  seed={avatarSeed}
                  mood="thinking"
                  size={26}
                  decorative
                />
                <MarkdownMessage
                  content={live}
                  className="flex-1 text-[14px] leading-[1.55] text-ink"
                />
              </div>
            ) : null}
          </div>
        );
      })()}

      <ThreadActivityNotice
        messages={messages}
        people={threadPeople}
        openRootId={thread.root?.id}
        onOpen={thread.openThread}
      />

      {active && turn ? (
        <div className="flex flex-wrap items-center gap-2">
          <div className="min-w-0 flex-1">
            <LiveToolStatusBar
              name={name}
              avatarSeed={avatarSeed}
              statusText={
                turn.status === 'queued'
                  ? t('queued', { count: turn.queueAhead })
                  : t('working', { name })
              }
              liveTurn={liveToolTurn}
              onInspect={liveToolTurn ? handleInspectTurn : undefined}
            />
          </div>
          {canChat && conversationId && runningTurn ? (
            <StopTurnButton
              key={runningTurn.id}
              path={`${base}/conversations/${conversationId}/turns/${runningTurn.id}/stop`}
              forcePath={`${base}/conversations/${conversationId}/turns/${runningTurn.id}/force-stop`}
              requested={runningTurn.stopRequested}
              refresh={history.refetch}
            />
          ) : null}
        </div>
      ) : waitingSecret ? (
        <div
          role="status"
          className="flex items-center gap-2 rounded-sm border border-amber-line bg-amber-tint px-3 py-2 text-[13px] font-bold text-amber"
        >
          <BotAvatar seed={avatarSeed} mood="idle" size={22} decorative />
          <span>{t('waitingSecret')}</span>
        </div>
      ) : null}

      {turn?.errorCode ? (
        <Alert tone="warning">
          {t(turnFailureKey(turn.errorCode))}
          {turn.errorCode === 'engine.credentials_missing' ||
          turn.errorCode === 'engine.credentials_unavailable' ? (
            <Link
              className="mt-2 inline-flex min-h-[44px] items-center font-bold underline"
              href={`/bots/${botId}/secrets`}
            >
              {t('openCredentials')}
            </Link>
          ) : turn.errorCode === 'engine.agy_login_required' ? (
            <Link
              className="mt-2 inline-flex min-h-[44px] items-center font-bold underline"
              href={`/bots/${botId}/settings`}
            >
              {t('openAgySetup')}
            </Link>
          ) : [
              'engine.computer_not_running',
              'engine.computer_restart_required',
              'engine.proxy_unavailable',
            ].includes(turn.errorCode) ? (
            <Link
              className="mt-2 inline-flex min-h-[44px] items-center font-bold underline"
              href={`/bots/${botId}#computer-controls`}
            >
              {t('openComputer')}
            </Link>
          ) : turn.errorCode === 'engine.guardrail_blocked' &&
            (effectiveRole === 'owner' || effectiveRole === 'admin') ? (
            <Link
              className="mt-2 inline-flex min-h-[44px] items-center font-bold underline"
              href="/settings/guardrails"
            >
              {t('openGuardrails')}
            </Link>
          ) : turn.errorCode === 'engine.usage_reconciliation_required' &&
            (effectiveRole === 'owner' || effectiveRole === 'admin') ? (
            <Link
              className="mt-2 inline-flex min-h-[44px] items-center font-bold underline"
              href="/settings/budgets#subscription-reconciliation"
            >
              {t('openUsageReconciliation')}
            </Link>
          ) : null}
        </Alert>
      ) : null}

      <DirectMessageComposer
        name={name}
        chatName={chatName}
        draftStore={draftStore}
        prefill={draftPrefill}
        draftKey={
          conversationId
            ? workspaceId + '/' + userId + '/' + conversationId
            : undefined
        }
        canChat={
          canChat &&
          (selectedConversationId === undefined || Boolean(conversationId))
        }
        showPrivacyHint={isSlack}
        attachmentsBasePath={
          conversationId
            ? `${base}/conversations/${conversationId}/attachments`
            : undefined
        }
        postMessage={
          conversationId
            ? (content, attachmentIds) =>
                requestJson(
                  `${base}/conversations/${conversationId}/messages`,
                  {
                    method: 'POST',
                    body: {
                      id: crypto.randomUUID(),
                      content,
                      ...(attachmentIds?.length ? { attachmentIds } : {}),
                    },
                  },
                )
            : undefined
        }
        onSent={() => {
          scrollToBottom();
          return client.invalidateQueries({
            queryKey: ['chat', workspaceId, userId, conversationId],
          });
        }}
        onSendError={setError}
      />

      <SecretRequestModal
        workspaceId={workspaceId}
        botName={name}
        role={effectiveRole}
        summary={secretControl.activeRequest}
        onClose={secretControl.closeModal}
        onOpenTakeover={secretControl.openTakeover}
        onCompleted={async () => {
          await client.invalidateQueries({
            queryKey: ['chat', workspaceId, userId, conversationId],
          });
        }}
      />

      <BrokerTakeoverModal
        workspaceId={workspaceId}
        botName={name}
        role={effectiveRole}
        summary={secretControl.takeoverRequest}
        onClose={secretControl.closeTakeover}
        onCompleted={async () => {
          await client.invalidateQueries({
            queryKey: ['chat', workspaceId, userId, conversationId],
          });
        }}
      />

      {!onInspectToolTurn && localDrawerOpen ? (
        <div
          role="dialog"
          aria-modal="true"
          aria-label={t('toolSidebarLabel')}
          className="fixed inset-0 z-50 flex justify-end bg-overlay"
          onClick={() => setLocalDrawerOpen(false)}
        >
          <div
            className="flex h-full w-full max-w-[360px] flex-col border-l border-line bg-paper-2 p-4 shadow-card-hover"
            onClick={(event) => event.stopPropagation()}
          >
            <div className="mb-3 flex items-center justify-between gap-2 border-b border-line pb-2">
              <h2 className="text-[16px] font-black text-ink">
                {t('toolCallsTab')}
              </h2>
              <button
                type="button"
                aria-label={t('toolCloseDrawer')}
                onClick={() => setLocalDrawerOpen(false)}
                className="grid h-10 w-10 place-items-center rounded-sm border border-line bg-paper text-ink-2 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto">
              <ToolCallsSidebar
                trace={trace}
                selectedTurnKey={localToolTurnKey}
                onJumpToMessage={(messageId) => {
                  setLocalDrawerOpen(false);
                  const target = logRef.current?.querySelector<HTMLElement>(
                    `[data-message-id="${CSS.escape(messageId)}"]`,
                  );
                  if (target && typeof target.scrollIntoView === 'function') {
                    target.scrollIntoView({
                      block: 'center',
                      behavior: 'smooth',
                    });
                  }
                }}
              />
            </div>
          </div>
        </div>
      ) : null}
    </section>
  );

  return (
    <div className="flex min-h-0 min-w-0 flex-1 gap-3">
      {transcript}
      {thread.root && conversationId && (
        <ThreadPanel
          key={thread.root.id}
          workspaceId={workspaceId}
          userId={userId}
          conversationPath={conversationPath}
          root={thread.root}
          role={effectiveRole}
          canPost={canChat}
          context="direct"
          layout={
            threadHost
              ? isSlack
                ? 'column'
                : 'card'
              : isSlack
                ? 'column'
                : 'overlay'
          }
          host={threadHost}
          subtitle={t('thread.subtitleDirect', { name })}
          hint={t('thread.hintDirect', { name })}
          bubbles={!isSlack}
          secretControl={secretControl}
          speaker={(message) =>
            message.senderType === 'bot'
              ? { name, avatarSeed, kind: 'bot' }
              : { name: t('you'), kind: 'you' }
          }
          botName={() => name}
          botAvatarSeed={() => avatarSeed}
          onChanged={refreshHistory}
          onClose={thread.closeThread}
        />
      )}
    </div>
  );
}
