// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import type { ReactNode } from 'react';
import { MessageSquare } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { ChatTurnToolChip } from '@/components/chat/ChatTurnToolChip';
import { MemorySavedCard } from '@/components/chat/MemorySavedCard';
import { SecretRequestCard } from '@/components/chat/SecretRequestCard';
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

/** Renders common transcript cards and keeps tool-only turns beside their anchor. */
export function ChatTranscriptRow({
  message,
  workspaceId,
  role,
  cardClassName,
  secretControl,
  approval,
  memoryBotId,
  canManageMemory,
  refreshHistory,
  toolTurnsAfter,
  renderMessage,
  onOpenThread,
  threadOpen = false,
}: {
  message: ToolChatMessage;
  workspaceId: string;
  role: WorkspaceRole;
  cardClassName?: string;
  secretControl: SecretRequestActions;
  approval?: TranscriptApprovalControl;
  memoryBotId?: string;
  canManageMemory: (botId: string) => boolean;
  refreshHistory: () => Promise<void>;
  toolTurnsAfter: ReactNode;
  renderMessage: () => ReactNode;
  onOpenThread?: ThreadOpener;
  threadOpen?: boolean;
}) {
  const t = useTranslations('chat.thread');
  const canOpenThread =
    onOpenThread && message.kind === 'text' && message.senderType !== 'system';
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
  } else {
    content = renderMessage();
  }

  return (
    <div
      className={
        'group/message relative flex flex-col gap-3 ' +
        (canOpenThread ? '[@media(hover:none)]:pr-12 ' : '') +
        (threadOpen ? 'rounded-md bg-mint-soft' : '')
      }
    >
      {content}
      {canOpenThread && (
        <div className="absolute right-2 top-0 rounded-sm border border-line bg-paper shadow-card-hover [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-hover/message:opacity-100 [@media(hover:hover)]:group-focus-within/message:opacity-100">
          <button
            type="button"
            className="grid h-11 w-11 place-items-center rounded-sm text-ink-2 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-green"
            title={t('reply')}
            aria-label={t('reply')}
            aria-expanded={threadOpen}
            onClick={(event) => onOpenThread(message, event.currentTarget)}
          >
            <MessageSquare className="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
      )}
      {canOpenThread && (message.replyCount ?? 0) > 0 && (
        <button
          type="button"
          className="mx-3 min-h-11 self-start rounded-sm px-2 text-[13px] font-bold text-green-600 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-green"
          aria-expanded={threadOpen}
          onClick={(event) => onOpenThread(message, event.currentTarget)}
        >
          {t('replies', { count: message.replyCount ?? 0 })}
        </button>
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
