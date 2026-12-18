// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import type { ReactNode } from 'react';
import { BookOpen, MessagesSquare } from 'lucide-react';
import Link from 'next/link';
import { useTranslations } from 'next-intl';

import { BuildCard } from '@/components/builds/BuildCard';
import { ChatTurnToolChip } from '@/components/chat/ChatTurnToolChip';
import { GitChangeCard } from '@/components/git/GitChangeCard';
import { MemorySavedCard } from '@/components/chat/MemorySavedCard';
import { SecretRequestCard } from '@/components/chat/SecretRequestCard';
import {
  ThreadSummaryButton,
  type ThreadPeople,
} from '@/components/chat/ThreadSummary';
import { KnowledgeSuggestionCard } from '@/components/knowledge/KnowledgeSuggestionCard';
import { ApprovalCard } from '@/components/team/ApprovalCard';
import type { ApprovalDecision } from '@/components/team/approvals';
import type {
  ToolChatMessage,
  ToolTraceTurn,
} from '@/components/chat/toolTrace';
import type { useSecretRequestControl } from '@/components/chat/useSecretRequestControl';
import { BotAvatar } from '@/components/ui';
import type { ErrorTranslationKey } from '@/lib/errors';
import type { WorkspaceRole } from '@/types/api';
import type { components } from '@/types/openapi.gen';

type Approval = components['schemas']['Approval'];

type SecretRequestActions = Pick<
  ReturnType<typeof useSecretRequestControl>,
  'busyRequestId' | 'requestError' | 'openModal' | 'openTakeover' | 'deny'
>;

export type ThreadOpener = (
  message: ToolChatMessage,
  trigger: HTMLButtonElement,
) => void;

/** Thread controls for a transcript row that can start or reopen a thread. */
export interface TranscriptThreadControl {
  open: boolean;
  onOpen: ThreadOpener;
  people: ThreadPeople;
  /** Right-aligned user bubbles keep their summary on the same side. */
  align?: 'start' | 'end';
}

export interface TranscriptApprovalControl {
  matched?: Approval;
  botName?: string;
  where?: string;
  avatarSeed?: string;
  canDecide: boolean;
  busy: boolean;
  errorKey: ErrorTranslationKey | null;
  onDecide?: (decision: ApprovalDecision) => void;
}

export interface TranscriptGitChangeControl {
  botName?: string;
  selectedSnapshotId?: string | null;
  selectedFilePath?: string | null;
  onInspect?: (
    changes: components['schemas']['ChatMessageGitChanges'],
    filePath?: string,
  ) => void;
}

/** Renders common transcript cards and keeps tool-only turns beside their anchor. */
export function ChatTranscriptRow({
  message,
  workspaceId,
  role,
  cardClassName,
  readsClassName = 'pl-11',
  secretControl,
  approval,
  gitChangeControl,
  memoryBotId,
  canManageMemory,
  refreshHistory,
  toolTurnsAfter,
  renderMessage,
  thread,
}: {
  message: ToolChatMessage;
  workspaceId: string;
  role: WorkspaceRole;
  cardClassName?: string;
  /** Indent that lines the knowledge links up with the message text. */
  readsClassName?: string;
  secretControl: SecretRequestActions;
  approval?: TranscriptApprovalControl;
  gitChangeControl?: TranscriptGitChangeControl;
  memoryBotId?: string;
  canManageMemory: (botId: string) => boolean;
  refreshHistory: () => Promise<void>;
  toolTurnsAfter: ReactNode;
  renderMessage: () => ReactNode;
  thread?: TranscriptThreadControl;
}) {
  const t = useTranslations('chat.thread');
  const tKnowledge = useTranslations('knowledge');
  // Only top-level text can start a thread; the API rejects other roots.
  const canOpenThread =
    thread &&
    !message.threadRootId &&
    message.kind === 'text' &&
    message.senderType !== 'system';
  const threadOpen = thread?.open ?? false;
  const hasThreadSummary =
    (message.replyCount ?? 0) > 0 || !!message.threadActivity;
  let content: ReactNode;
  if (message.kind === 'secret_request' && message.secretRequest) {
    const summary = message.secretRequest;
    const requestId = summary.secretRequestId;
    content = (
      <SecretRequestCard
        className={cardClassName}
        summary={summary}
        role={role}
        busy={secretControl.busyRequestId === requestId}
        errorKey={
          secretControl.requestError?.id === requestId
            ? secretControl.requestError.key
            : null
        }
        onProvide={secretControl.openModal}
        onTakeover={secretControl.openTakeover}
        onDeny={(request) => void secretControl.deny(request)}
      />
    );
  } else if (message.kind === 'approval' && approval) {
    content = (
      <ApprovalCard
        className={cardClassName}
        approval={approval.matched}
        content={message.content}
        botName={approval.botName}
        where={approval.where}
        avatarSeed={approval.avatarSeed}
        canDecide={approval.canDecide}
        canManageSandbox={role === 'owner' || role === 'admin'}
        busy={approval.busy}
        errorKey={approval.errorKey}
        onDecide={approval.onDecide}
      />
    );
  } else if (message.kind === 'git_changes' && message.gitChanges) {
    content = (
      <GitChangeCard
        className={cardClassName}
        changes={message.gitChanges}
        botName={gitChangeControl?.botName}
        selectedSnapshotId={gitChangeControl?.selectedSnapshotId}
        selectedFilePath={gitChangeControl?.selectedFilePath}
        onInspect={gitChangeControl?.onInspect}
      />
    );
  } else if (message.kind === 'memory' && message.memory && memoryBotId) {
    content = (
      <MemorySavedCard
        className={cardClassName}
        workspaceId={workspaceId}
        botId={memoryBotId}
        memory={message.memory}
        canManage={canManageMemory(memoryBotId)}
        onUpdated={refreshHistory}
      />
    );
  } else if (message.kind === 'build_card' && message.buildCard) {
    content = (
      <BuildCard
        className={cardClassName}
        workspaceId={workspaceId}
        card={message.buildCard}
        content={message.content}
      />
    );
  } else if (message.kind === 'knowledge_suggestion') {
    content = message.knowledgeSuggestion ? (
      <KnowledgeSuggestionCard
        key={message.knowledgeSuggestion.id}
        inChat
        className={cardClassName}
        workspaceId={workspaceId}
        suggestion={message.knowledgeSuggestion}
        onChanged={refreshHistory}
      />
    ) : (
      <p
        className={`text-[13px] italic text-muted ${cardClassName ?? ''}`.trim()}
      >
        {tKnowledge('suggestionGone')}
      </p>
    );
  } else {
    content = renderMessage();
  }

  return (
    <div
      className={
        'group/message relative flex flex-col gap-3 rounded-md transition-colors duration-150 ' +
        (canOpenThread ? '[@media(hover:none)]:pr-12 ' : '') +
        (threadOpen
          ? 'bg-mint-soft'
          : canOpenThread
            ? '[@media(hover:hover)]:hover:bg-paper-2'
            : '')
      }
    >
      {content}
      {message.knowledgeReads && message.knowledgeReads.length > 0 ? (
        <ul
          aria-label={tKnowledge('readsAria')}
          className={`-mt-1 flex flex-wrap gap-2 ${readsClassName}`}
        >
          {message.knowledgeReads.map((read) => (
            <li key={read.entryId}>
              <Link
                href={`/knowledge?entry=${encodeURIComponent(read.entryId)}`}
                className="inline-flex min-h-[44px] items-center gap-2 rounded-pill border border-mint-line bg-mint-soft px-3.5 py-1 text-[14px] font-bold leading-[1.3] text-green-600 transition duration-150 hover:border-green-light focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              >
                <BookOpen className="h-4 w-4 shrink-0" aria-hidden="true" />
                <span>
                  <span className="font-normal text-ink-2">
                    {tKnowledge('readLabel')}
                  </span>{' '}
                  {read.title}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      ) : null}
      {canOpenThread && (
        // Hover devices show the labelled action on hover or focus. Touch
        // devices keep an icon button visible because they cannot hover.
        <div className="absolute right-2 top-0 z-10 rounded-sm border border-line bg-paper p-0.5 shadow-card [@media(hover:hover)]:-top-3 [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-focus-within/message:opacity-100 [@media(hover:hover)]:group-hover/message:opacity-100">
          <button
            type="button"
            className="inline-flex h-11 min-w-11 items-center justify-center gap-2 rounded-xs text-[14px] font-bold text-green-600 transition-colors duration-150 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green [@media(hover:hover)]:px-3"
            aria-expanded={threadOpen}
            onClick={(event) => thread.onOpen(message, event.currentTarget)}
          >
            <MessagesSquare className="h-4 w-4 shrink-0" aria-hidden="true" />
            <span className="[@media(hover:none)]:sr-only">{t('reply')}</span>
          </button>
        </div>
      )}
      {canOpenThread && hasThreadSummary && (
        <div
          className={`-mt-1 flex px-3 ${thread.align === 'end' ? 'justify-end' : ''}`}
        >
          <ThreadSummaryButton
            message={message}
            people={thread.people}
            open={threadOpen}
            align={thread.align}
            onOpen={(trigger) => thread.onOpen(message, trigger)}
          />
        </div>
      )}
      {toolTurnsAfter}
    </div>
  );
}

/** Displays a tool turn that has no bot reply of its own. */
export function UnattachedToolTurnRow({
  turn,
  name,
  avatarSeed,
  layout,
  selected,
  onInspect,
}: {
  turn: ToolTraceTurn;
  name: string;
  avatarSeed: string;
  layout: 'session' | 'slack' | 'group';
  selected: boolean;
  onInspect?: (turnKey: string) => void;
}) {
  const t = useTranslations('team');
  const isGroup = layout === 'group';
  const Header = isGroup ? 'p' : 'div';

  return (
    <div
      className={isGroup ? 'flex gap-3 px-5 py-1' : 'flex items-start gap-2.5'}
    >
      <BotAvatar
        seed={avatarSeed}
        mood={
          isGroup ? undefined : turn.status === 'running' ? 'thinking' : 'idle'
        }
        size={layout === 'session' ? 28 : 36}
        decorative
      />
      <div className="min-w-0 flex-1">
        <Header className="flex flex-wrap items-baseline gap-2">
          <span
            className={
              isGroup
                ? 'text-[15px] font-black text-ink'
                : 'text-[14px] font-black text-ink'
            }
          >
            {name}
          </span>
          {layout !== 'session' ? (
            <span className="rounded-xs bg-mint-soft px-1.5 py-0.5 text-[11px] font-black uppercase tracking-[0.06em] text-green-600">
              {t('botBadge')}
            </span>
          ) : null}
        </Header>
        <ChatTurnToolChip
          turn={turn}
          selected={selected}
          onInspect={(turnKey) => onInspect?.(turnKey)}
        />
      </div>
    </div>
  );
}
