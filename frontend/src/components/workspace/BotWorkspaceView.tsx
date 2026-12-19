// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import {
  ArrowLeft,
  Folder,
  GitBranch,
  Maximize2,
  MessageSquare,
  Minimize2,
  Play,
  RotateCcw,
  ShieldCheck,
  SlidersHorizontal,
  Square,
  Terminal as TerminalIcon,
  Monitor,
  ListChecks,
  Wrench,
  X,
} from 'lucide-react';
import Link from 'next/link';
import { useParams } from 'next/navigation';
import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslations } from 'next-intl';

import {
  Alert,
  BotAvatar,
  Button,
  Card,
  type ChipStatus,
  Eyebrow,
  StatusChip,
} from '@/components/ui';
import { ActionTimeline } from '@/components/workspace/ActionTimeline';
import {
  WorkspaceActivityStrip,
  WorkspaceComputerBar,
} from '@/components/workspace/WorkspaceActivityStrip';
import {
  WorkspaceLayoutRail,
  type WorkspaceView,
} from '@/components/workspace/WorkspaceLayoutRail';
import { MissingModelPriceNotice } from '@/components/bots/MissingModelPriceNotice';
import { UnresolvedUsageNotice } from '@/components/bots/UnresolvedUsageNotice';
import { BotWorkspaceSkeleton } from '@/components/workspace/BotWorkspaceSkeleton';
import { WorkspaceFiles } from '@/components/workspace/WorkspaceFiles';
import { WorkspaceTerminal } from '@/components/workspace/WorkspaceTerminal';
import { VncViewport } from '@/components/workspace/VncViewport';
import { RunnerControl } from '@/components/chat/RunnerControl';
import { ChatPanel } from '@/components/chat/ChatPanel';
import { createDirectMessageDraftStore } from '@/components/chat/DirectMessageComposer';
import { WorkspaceBotChats } from '@/components/workspace/WorkspaceBotChats';
import { useBotChats } from '@/components/workspace/useBotChats';
import { ToolCallsSidebar } from '@/components/chat/ToolCallsSidebar';
import type { ToolTraceSummary } from '@/components/chat/toolTrace';
import {
  GitChangesPanel,
  type GitInspectSelection,
} from '@/components/git/GitChangesPanel';
import { GitDiffOverlayModal } from '@/components/git/GitDiffOverlayModal';
import { useAuth } from '@/context/AuthContext';
import {
  ApiClientError,
  createBotVncTicket,
  getBot,
  getBotEnvironment,
  getWorkspaceGuardrails,
  listBotSecrets,
  listDesktopActions,
  releaseBotControl,
  restartBotEnvironment,
  startBotEnvironment,
  stopBotEnvironment,
  takeBotControl,
} from '@/lib/api-client';
import { type ErrorTranslationKey, resolveErrorKey } from '@/lib/errors';
import { useMediaQuery } from '@/lib/useMediaQuery';
import {
  canManageBot,
  canManageMembers,
  canTakeDesktopControl,
} from '@/lib/rbac';
import type {
  AvatarMood,
  Bot,
  DesktopAction,
  EnvironmentStateResponse,
  EnvironmentStatus,
  StreamTicketResponse,
} from '@/types/api';

type WorkspaceTab =
  'desktop' | 'terminal' | 'files' | 'actions' | 'toolCalls' | 'changes';

function mapEnvStatusToChip(
  envStatus: EnvironmentStatus,
  botStatus: Bot['status'],
): ChipStatus {
  if (envStatus === 'running') {
    return botStatus === 'action' ? 'working' : botStatus;
  }
  if (envStatus === 'creating') {
    return 'thinking';
  }
  if (envStatus === 'error') {
    return 'budgetWarning';
  }
  return 'stopped';
}

function mapEnvMood(
  envStatus: EnvironmentStatus,
  botMood: AvatarMood,
): AvatarMood {
  if (envStatus === 'running') {
    return botMood === 'offline' ? 'idle' : botMood;
  }
  if (envStatus === 'creating') {
    return 'thinking';
  }
  return 'offline';
}

/**
 * Viewport retries reuse the current ticket. A new ticket aborts that
 * socket, so refresh slowly. 15s stays inside the 60s HMAC lifetime
 * (defaultVNCTicketTTL) and still replaces a ticket that would expire
 * while websockify is booting.
 */
export const VNC_TICKET_REFRESH_MS = 15_000;

/** Matches Tailwind's lg breakpoint, where the activity strip is shown. */
const WIDE_LAYOUT_QUERY = '(min-width: 1024px)';

const EMPTY_TOOL_TRACE: ToolTraceSummary = {
  chatMessages: [],
  turns: [],
  totalSteps: 0,
  runningSteps: 0,
  errorSteps: 0,
  turnsByReplyId: new Map(),
  unattachedTurnsByAnchor: new Map(),
  leadingUnattachedTurns: [],
};

function buildVncWsUrl(wsPath: string): string {
  if (typeof window === 'undefined' || !wsPath) {
    return '';
  }
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  return `${proto}//${window.location.host}${wsPath}`;
}

function percentOf(used: number, limit: number): number {
  if (limit <= 0) {
    return 0;
  }
  return Math.min(100, Math.max(0, Math.round((used / limit) * 100)));
}

function DesktopControlButton({
  inControl,
  busy,
  canControl,
  canTakeControl,
  lockedBy,
  onTake,
  onRelease,
  fullscreen = false,
}: {
  inControl: boolean;
  busy: boolean;
  canControl: boolean;
  canTakeControl: boolean;
  lockedBy?: string;
  onTake: () => Promise<void>;
  onRelease: () => Promise<void>;
  fullscreen?: boolean;
}) {
  const t = useTranslations('workspace.computer');
  const className = fullscreen ? 'whitespace-nowrap' : undefined;

  if (inControl) {
    return (
      <Button
        variant="primary"
        aria-pressed={true}
        disabled={busy}
        className={className}
        onClick={() => void onRelease()}
      >
        {t('releaseControl')}
      </Button>
    );
  }

  let label = t('takeControl');
  if (!canControl) {
    label = t('viewerReadonlyControl');
  } else if (lockedBy !== undefined) {
    label = t('lockedByOther', { holder: lockedBy });
  }

  return (
    <Button
      variant={fullscreen ? 'onDark' : 'secondary'}
      aria-pressed={false}
      disabled={!canTakeControl}
      className={className}
      onClick={() => void onTake()}
    >
      {label}
    </Button>
  );
}

/**
 * Shows the bot conversation in a focused chat or alongside the sandbox computer.
 * The computer view also exposes terminal, files, and sandbox controls.
 */
export function BotWorkspaceView() {
  const t = useTranslations('workspace');
  const tGit = useTranslations('gitChanges');
  const tChats = useTranslations('workspace.chats');
  const tErrors = useTranslations('errors');
  const tBuilder = useTranslations('builder');
  const params = useParams<{ botId: string }>();
  const botId = typeof params?.botId === 'string' ? params.botId : '';
  const { user, activeWorkspace } = useAuth();

  const [bot, setBot] = useState<Bot | null>(null);
  const [env, setEnv] = useState<EnvironmentStateResponse | null>(null);
  const [secretCount, setSecretCount] = useState<number | null>(null);
  const [guardrailSummary, setGuardrailSummary] = useState<{
    enabled: boolean;
    activeRuleCount: number;
  } | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadErrorKey, setLoadErrorKey] = useState<ErrorTranslationKey | null>(
    null,
  );
  const [actionErrorKey, setActionErrorKey] =
    useState<ErrorTranslationKey | null>(null);

  const [activeTab, setActiveTab] = useState<WorkspaceTab>('desktop');
  const [view, setView] = useState<WorkspaceView>('computer');
  const showComputer = view === 'computer';
  const desktopActive = showComputer && activeTab === 'desktop';
  const [desktopFullscreen, setDesktopFullscreen] = useState(false);
  const [fullscreenChatOpen, setFullscreenChatOpen] = useState(false);
  const [browserFullscreen, setBrowserFullscreen] = useState(false);
  const computerPanelRef = useRef<HTMLDivElement | null>(null);
  const fullscreenTriggerRef = useRef<HTMLButtonElement | null>(null);
  const wasFullscreenRef = useRef(false);
  const [toolTrace, setToolTrace] = useState<ToolTraceSummary | null>(null);
  const [stripShowsTools, setStripShowsTools] = useState(false);
  const [threadHost, setThreadHost] = useState<HTMLDivElement | null>(null);
  const [threadOpen, setThreadOpen] = useState(false);
  const [threadCloseSignal, setThreadCloseSignal] = useState(0);
  const wideLayout = useMediaQuery(WIDE_LAYOUT_QUERY);
  const [selectedToolTurnKey, setSelectedToolTurnKey] = useState<string | null>(
    null,
  );
  const [gitSelection, setGitSelection] = useState<GitInspectSelection | null>(
    null,
  );
  const [gitModal, setGitModal] = useState<{
    open: boolean;
    scope: 'turn' | 'working_tree' | 'branch';
    mode: 'unified' | 'split';
    repoPath?: string;
    baseRef?: string;
    snapshotId?: string | null;
    filePath?: string | null;
  }>({ open: false, scope: 'working_tree', mode: 'split' });
  const [draftPrefill, setDraftPrefill] = useState<{
    text: string;
    nonce: number;
  } | null>(null);
  const [scrollRequest, setScrollRequest] = useState<{
    messageId: string;
    nonce: number;
  } | null>(null);
  const [draftStore] = useState(createDirectMessageDraftStore);
  const canChat = Boolean(activeWorkspace && activeWorkspace.role !== 'viewer');
  const botChats = useBotChats(
    activeWorkspace?.id ?? '',
    user?.id ?? '',
    !loading && bot?.id === botId ? botId : '',
    canChat,
    () => {
      setThreadOpen(false);
      setSelectedToolTurnKey(null);
      setToolTrace(null);
      setScrollRequest(null);
      setStripShowsTools(false);
      setGitSelection(null);
      setGitModal((prev) => ({ ...prev, open: false }));
    },
  );
  const [envBusy, setEnvBusy] = useState<'start' | 'stop' | 'restart' | null>(
    null,
  );
  const [controlBusy, setControlBusy] = useState(false);
  const [handbackNote, setHandbackNote] = useState('');

  const [ticket, setTicket] = useState<StreamTicketResponse | null>(null);
  const [ticketNonce, setTicketNonce] = useState(0);
  const [vncConnected, setVncConnected] = useState(false);
  const ticketRefreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearTicketRefresh = useCallback(() => {
    if (ticketRefreshTimer.current !== null) {
      clearTimeout(ticketRefreshTimer.current);
      ticketRefreshTimer.current = null;
    }
  }, []);

  const handleConnectFailed = useCallback(
    (wasConnected: boolean) => {
      if (wasConnected) {
        // The relay may have ended an expired or revoked desktop session.
        clearTicketRefresh();
        setTicketNonce((nonce) => nonce + 1);
        return;
      }
      if (ticketRefreshTimer.current !== null) return;
      ticketRefreshTimer.current = setTimeout(() => {
        ticketRefreshTimer.current = null;
        setTicketNonce((nonce) => nonce + 1);
      }, VNC_TICKET_REFRESH_MS);
    },
    [clearTicketRefresh],
  );

  const [desktopActions, setDesktopActions] = useState<DesktopAction[]>([]);
  const [retentionDays, setRetentionDays] = useState(7);

  useEffect(() => {
    if (!activeWorkspace || !botId) {
      setBot(null);
      setEnv(null);
      setLoading(false);
      return;
    }

    let cancelled = false;
    setView('computer');
    setActiveTab('desktop');
    setStripShowsTools(false);
    setLoading(true);
    setLoadErrorKey(null);
    setActionErrorKey(null);
    setTicket(null);

    void (async () => {
      try {
        const [fetchedBot, fetchedEnv, fetchedSecrets, fetchedGuardrails] =
          await Promise.all([
            getBot(activeWorkspace.id, botId),
            getBotEnvironment(activeWorkspace.id, botId),
            listBotSecrets(activeWorkspace.id, botId).catch(() => null),
            Promise.resolve(getWorkspaceGuardrails(activeWorkspace.id)).catch(
              () => null,
            ),
          ]);
        if (!cancelled) {
          setBot(fetchedBot);
          setEnv(fetchedEnv);
          setSecretCount(fetchedSecrets ? fetchedSecrets.secrets.length : null);
          setGuardrailSummary(
            fetchedGuardrails?.policy
              ? {
                  enabled: fetchedGuardrails.policy.enabled,
                  activeRuleCount: fetchedGuardrails.activeRuleCount ?? 0,
                }
              : null,
          );
        }
      } catch (err) {
        if (!cancelled) {
          setBot(null);
          setEnv(null);
          setLoadErrorKey(resolveErrorKey(err));
        }
      } finally {
        if (!cancelled) {
          setLoading(false);
        }
      }
    })();

    return () => {
      cancelled = true;
    };
  }, [activeWorkspace, botId]);

  const envStatus = env?.status ?? 'stopped';
  const envId = env?.envId ?? '';
  const controlHolderId = env?.controlHolder?.userId ?? '';

  // Only a visible desktop that has yet to connect needs a scheduled retry.
  useEffect(() => {
    if (vncConnected || envStatus !== 'running' || !desktopActive) {
      clearTicketRefresh();
    }
  }, [vncConnected, envStatus, desktopActive, clearTicketRefresh]);

  useEffect(() => clearTicketRefresh, [clearTicketRefresh]);

  useEffect(() => {
    if (!activeWorkspace || !bot || envStatus !== 'running' || !desktopActive) {
      if (envStatus !== 'running' || !showComputer) {
        setTicket(null);
        setVncConnected(false);
      }
      return;
    }

    let cancelled = false;
    void (async () => {
      try {
        const issued = await createBotVncTicket(activeWorkspace.id, bot.id);
        if (!cancelled) {
          setTicket(issued);
        }
      } catch (err) {
        if (!cancelled) {
          setActionErrorKey(resolveErrorKey(err));
        }
      }
    })();

    return () => {
      cancelled = true;
    };
  }, [
    activeWorkspace,
    bot,
    envStatus,
    envId,
    controlHolderId,
    desktopActive,
    showComputer,
    ticketNonce,
  ]);

  // The chat view lists recent actions in its activity strip, so it needs the
  // timeline too; inside the computer only the desktop and actions tabs do.
  const needsDesktopActions =
    !showComputer || activeTab === 'desktop' || activeTab === 'actions';

  useEffect(() => {
    if (
      !activeWorkspace ||
      !bot ||
      envStatus !== 'running' ||
      !needsDesktopActions
    ) {
      return;
    }
    let cancelled = false;
    void (async () => {
      try {
        const listed = await listDesktopActions(activeWorkspace.id, bot.id);
        if (!cancelled) {
          setDesktopActions(listed.actions);
          setRetentionDays(listed.screenshotRetentionDays || 7);
        }
      } catch (err) {
        // Phase 2 fixtures answer unknown URLs with 404. A missing timeline
        // must not surface as an action error on the desktop tab.
        if (
          !cancelled &&
          !(err instanceof ApiClientError && err.status === 404)
        ) {
          setActionErrorKey(resolveErrorKey(err));
        } else if (!cancelled) {
          setDesktopActions([]);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [
    activeWorkspace,
    bot,
    envStatus,
    needsDesktopActions,
    showComputer,
    activeTab,
    controlHolderId,
  ]);

  const isFullscreen =
    desktopFullscreen && envStatus === 'running' && desktopActive;

  useEffect(() => {
    if (desktopFullscreen && (envStatus !== 'running' || !desktopActive)) {
      setDesktopFullscreen(false);
      setFullscreenChatOpen(false);
    }
  }, [desktopFullscreen, envStatus, desktopActive]);

  useEffect(() => {
    if (typeof document === 'undefined') {
      return;
    }
    const handleFullscreenChange = () => {
      setBrowserFullscreen(
        Boolean(
          document.fullscreenElement &&
          document.fullscreenElement === computerPanelRef.current,
        ),
      );
    };
    document.addEventListener('fullscreenchange', handleFullscreenChange);
    return () => {
      document.removeEventListener('fullscreenchange', handleFullscreenChange);
    };
  }, []);

  useEffect(() => {
    if (!isFullscreen) {
      if (wasFullscreenRef.current) {
        wasFullscreenRef.current = false;
        fullscreenTriggerRef.current?.focus();
      }
      return;
    }

    wasFullscreenRef.current = true;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') {
        return;
      }
      if (document.querySelector('dialog[open]')) {
        return;
      }
      event.preventDefault();
      if (document.fullscreenElement) {
        void document.exitFullscreen?.().catch(() => {});
      }
      setFullscreenChatOpen(false);
      setDesktopFullscreen(false);
    };

    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.body.style.overflow = previousOverflow;
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [isFullscreen]);

  if (!activeWorkspace) {
    return null;
  }

  if (loading) {
    return <BotWorkspaceSkeleton />;
  }

  if (loadErrorKey || !bot) {
    return (
      <div className="flex flex-col gap-4">
        <Alert tone="warning">{tErrors(loadErrorKey ?? 'botNotFound')}</Alert>
        <Link
          href="/"
          className="inline-flex min-h-[44px] w-fit items-center rounded-sm border-[1.5px] border-line bg-paper px-4 text-[14px] font-bold text-green-600 hover:bg-mint-soft"
        >
          {tBuilder('backToFleet')}
        </Link>
      </div>
    );
  }

  const workspaceId = activeWorkspace.id;
  const canManage = canManageBot(activeWorkspace.role, user?.id, bot);
  const missingModelPrice = env?.missingModelPrice;
  const canControl = canTakeDesktopControl(activeWorkspace.role);
  const controlHolder = env?.controlHolder ?? null;
  const userHoldsControl = Boolean(
    controlHolder && user && controlHolder.userId === user.id,
  );
  const lockedByOther = Boolean(controlHolder && !userHoldsControl);
  const cursorPoint = desktopActions.find(
    (action) =>
      action.hasCoord && action.coordX != null && action.coordY != null,
  );
  const canToggleControl =
    canControl && envStatus === 'running' && !lockedByOther && !controlBusy;

  async function handleLifecycle(action: 'start' | 'stop' | 'restart') {
    if (!bot || !canManage) {
      return;
    }
    setActionErrorKey(null);
    setEnvBusy(action);
    try {
      const updated =
        action === 'start'
          ? await startBotEnvironment(workspaceId, bot.id)
          : action === 'stop'
            ? await stopBotEnvironment(workspaceId, bot.id)
            : await restartBotEnvironment(workspaceId, bot.id);
      setEnv(updated);
      if (updated.status !== 'running') {
        setTicket(null);
        setVncConnected(false);
      }
    } catch (err) {
      setActionErrorKey(resolveErrorKey(err));
      if (
        err instanceof ApiClientError &&
        err.code === 'environment.model_price_required'
      ) {
        const current = await getBotEnvironment(workspaceId, bot.id).catch(
          () => null,
        );
        if (current?.missingModelPrice) {
          setEnv(current);
          setActionErrorKey(null);
        }
      }
    } finally {
      setEnvBusy(null);
    }
  }

  async function handleTakeControl() {
    if (!bot || !canToggleControl) {
      return;
    }
    setActionErrorKey(null);
    setControlBusy(true);
    try {
      const updated = await takeBotControl(workspaceId, bot.id);
      setEnv(updated);
    } catch (err) {
      setActionErrorKey(resolveErrorKey(err));
    } finally {
      setControlBusy(false);
    }
  }

  async function handleReleaseControl() {
    if (!bot || !userHoldsControl || controlBusy) {
      return;
    }
    setActionErrorKey(null);
    setControlBusy(true);
    try {
      const note = handbackNote.trim();
      const updated = await releaseBotControl(
        workspaceId,
        bot.id,
        note ? { note } : undefined,
      );
      setEnv(updated);
      setHandbackNote('');
    } catch (err) {
      setActionErrorKey(resolveErrorKey(err));
    } finally {
      setControlBusy(false);
    }
  }

  const stats = env?.stats ?? {
    cpuPercent: 0,
    memoryUsedMiB: 0,
    memoryLimitMiB: env?.memoryMiB ?? 4096,
    volumeUsedMiB: 0,
    volumeLimitMiB: 10240,
  };
  const cpuVcpus = Math.max(1, Math.round((env?.cpuMillis ?? 2000) / 1000));
  const cpuPercentRounded = Math.min(
    100,
    Math.max(0, Math.round(stats.cpuPercent)),
  );
  const memPercent = percentOf(stats.memoryUsedMiB, stats.memoryLimitMiB);
  const volPercent = percentOf(stats.volumeUsedMiB, stats.volumeLimitMiB);

  const wsUrl = ticket ? buildVncWsUrl(ticket.wsPath) : '';

  function exitDesktopFullscreen() {
    if (typeof document !== 'undefined' && document.fullscreenElement) {
      void document.exitFullscreen?.().catch(() => {});
    }
    setFullscreenChatOpen(false);
    setDesktopFullscreen(false);
  }

  function toggleBrowserFullscreen() {
    if (typeof document === 'undefined') {
      return;
    }
    if (document.fullscreenElement) {
      void document.exitFullscreen?.().catch(() => {});
      return;
    }
    void computerPanelRef.current?.requestFullscreen?.().catch(() => {});
  }

  function jumpToMessage(messageId: string) {
    setView('chat');
    setScrollRequest((prev) => ({
      messageId,
      nonce: (prev?.nonce ?? 0) + 1,
    }));
  }

  function openSplit(tab: 'desktop' | 'toolCalls') {
    setActiveTab(tab);
    setStripShowsTools(false);
    setView('computer');
  }

  const vncStatusChip = !ticket
    ? { status: 'stopped' as const, label: t('vnc.disconnected') }
    : !vncConnected
      ? { status: 'thinking' as const, label: t('vnc.connecting') }
      : userHoldsControl
        ? {
            status: 'budgetWarning' as const,
            label: t('vnc.connectedInControl'),
          }
        : { status: 'working' as const, label: t('vnc.connectedViewOnly') };

  const sessionStateLabel =
    envStatus === 'running'
      ? t('session.stateRunning')
      : envStatus === 'creating'
        ? t('session.stateCreating')
        : envStatus === 'error'
          ? t('session.stateError')
          : t('session.stateStopped');

  const sessionPanelContent = (
    <>
      <div className="flex items-center justify-between gap-2 border-b border-line pb-3">
        <div className="min-w-0">
          <h2 className="text-[18px] font-black leading-[1.25] text-ink">
            {t('session.title')}
          </h2>
          <p className="text-[12px] text-muted">{sessionStateLabel}</p>
        </div>
        {isFullscreen ? (
          <button
            type="button"
            aria-label={t('computer.fullscreenChatClose')}
            onClick={() => setFullscreenChatOpen(false)}
            className="grid h-11 w-11 shrink-0 place-items-center rounded-sm border border-line bg-paper text-ink transition duration-150 hover:border-green-light hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            <X className="h-4 w-4" aria-hidden="true" />
          </button>
        ) : null}
      </div>

      <div
        className={`rounded-sm border px-3 py-2 text-[13px] leading-[1.45] ${
          lockedByOther
            ? 'border-dashed border-amber-line bg-amber-tint text-amber'
            : userHoldsControl
              ? 'border-mint-line bg-mint-soft text-green-600'
              : 'border-line bg-paper-2 text-ink-2'
        }`}
      >
        {lockedByOther && controlHolder
          ? t('session.controlOther', {
              holder: controlHolder.displayName,
              email: controlHolder.email,
            })
          : userHoldsControl
            ? t('session.controlYours')
            : t('session.controlIdle', { name: bot.name })}
      </div>

      {env?.controlNote ? (
        <div className="rounded-sm border border-mint-line bg-mint-soft px-3 py-2.5">
          <Eyebrow>{t('session.handbackNoteEyebrow')}</Eyebrow>
          <p className="mt-1 text-[13px] font-bold text-ink">
            {env.controlNote}
          </p>
        </div>
      ) : null}

      <WorkspaceBotChats
        key={`${workspaceId}/${user?.id}/${bot.id}`}
        workspaceId={workspaceId}
        botId={bot.id}
        collection={botChats}
        botName={bot.name}
        canChat={canChat}
        sidebar={wideLayout && !showComputer && !isFullscreen}
      >
        <ChatPanel
          key={botChats.active?.id ?? ''}
          selectedConversationId={botChats.active?.id ?? null}
          chatName={
            botChats.active
              ? botChats.active.name ||
                tChats(
                  botChats.active.isDefault ? 'defaultChat' : 'untitledChat',
                )
              : undefined
          }
          draftStore={draftStore}
          workspaceId={workspaceId}
          userId={user?.id ?? ''}
          botId={bot.id}
          botMode={bot.llmMode}
          name={bot.name}
          avatarSeed={bot.avatarSeed}
          canChat={canChat}
          canManage={canManage}
          role={activeWorkspace.role}
          variant="session"
          hideHeader
          expandHistory
          threadHost={showComputer ? null : threadHost}
          onThreadOpenChange={setThreadOpen}
          closeThreadSignal={threadCloseSignal}
          selectedToolTurnKey={selectedToolTurnKey}
          selectedGitSnapshotId={gitSelection?.snapshotId ?? null}
          selectedGitFilePath={gitSelection?.filePath ?? null}
          draftPrefill={draftPrefill}
          onToolTraceChange={setToolTrace}
          scrollRequest={scrollRequest}
          onInspectGitChange={(changes, filePath) => {
            const nextSel: GitInspectSelection = {
              botId: bot.id,
              snapshotId: changes.snapshotId,
              repoPath: changes.repoPath,
              filePath: filePath ?? changes.files[0]?.path ?? null,
              scope: 'turn',
            };
            setGitSelection(nextSel);
            if (isFullscreen) {
              exitDesktopFullscreen();
            }
            if (showComputer) {
              setActiveTab('changes');
            } else {
              setGitModal({
                open: true,
                scope: 'turn',
                mode: 'split',
                repoPath: changes.repoPath,
                snapshotId: changes.snapshotId,
                filePath: nextSel.filePath,
              });
            }
          }}
          onInspectToolTurn={
            showComputer
              ? (turnKey) => {
                  setSelectedToolTurnKey(turnKey);
                  setActiveTab('toolCalls');
                  if (isFullscreen) {
                    exitDesktopFullscreen();
                  }
                }
              : wideLayout
                ? (turnKey) => {
                    setSelectedToolTurnKey(turnKey);
                    setStripShowsTools(true);
                    // The strip shows the tool calls, so the thread gives way.
                    setThreadCloseSignal((value) => value + 1);
                  }
                : // Small screens have no strip; ChatPanel opens its own drawer.
                  undefined
          }
        />
      </WorkspaceBotChats>

      <p className="border-t border-line pt-2.5 text-[12px] text-muted">
        {t('session.footerHint')}
      </p>
    </>
  );

  return (
    <div className="flex flex-col gap-4 lg:min-h-0 lg:flex-1">
      <div className="flex shrink-0 flex-col gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <Link
            href="/"
            className="inline-flex min-h-[44px] w-fit items-center gap-2 rounded-sm px-1 text-[14px] font-bold text-green-600 transition duration-150 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            <ArrowLeft className="h-4 w-4" aria-hidden="true" />
            <span>{t('backToFleet')}</span>
          </Link>
          <span aria-hidden="true" className="text-line-strong">
            /
          </span>
          <Eyebrow>{t('eyebrow')}</Eyebrow>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-4">
          <div className="flex min-w-0 flex-1 items-center gap-4">
            <BotAvatar
              seed={bot.avatarSeed}
              mood={mapEnvMood(envStatus, bot.mood)}
              size={56}
              tile
              warningBadgeLabel={
                (bot.unresolvedUsageCount ?? 0) > 0
                  ? t('unresolvedUsage.badge', {
                      count: bot.unresolvedUsageCount ?? 0,
                    })
                  : undefined
              }
              decorative
            />
            <div className="flex min-w-0 flex-1 flex-col gap-2">
              <div className="flex flex-wrap items-center gap-3">
                <h1 className="text-[30px] font-black leading-[1.15] tracking-[-0.01em] text-ink">
                  {bot.name}
                </h1>
                <StatusChip
                  status={mapEnvStatusToChip(envStatus, bot.status)}
                  label={t(`status.${envStatus}`)}
                />
              </div>

              <div className="flex flex-wrap items-center gap-2 text-[13px]">
                <span className="rounded-xs border border-line bg-paper px-2.5 py-0.5 font-mono text-ink-2">
                  {t('llmChip', { mode: bot.llmMode, model: bot.llmModel })}
                </span>
                {env ? (
                  <span className="rounded-xs border border-line bg-paper px-2.5 py-0.5 font-mono text-ink-2">
                    {t('driverChip', {
                      driver: env.driver,
                      volumeRef: env.volumeRef,
                    })}
                  </span>
                ) : null}
                {secretCount !== null ? (
                  <Link
                    href={`/bots/${bot.id}/secrets`}
                    className="inline-flex items-center gap-1.5 rounded-xs border border-mint-line bg-mint-soft px-2.5 py-0.5 font-bold text-green-600 transition duration-150 hover:border-green hover:bg-mint focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                  >
                    <ShieldCheck className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>{t('egressChip', { count: secretCount })}</span>
                  </Link>
                ) : null}
                {guardrailSummary !== null ? (
                  <Link
                    href="/settings/guardrails"
                    className={
                      guardrailSummary.enabled
                        ? 'inline-flex items-center gap-1.5 rounded-xs border border-mint-line bg-mint-soft px-2.5 py-0.5 font-bold text-green-600 transition duration-150 hover:border-green hover:bg-mint focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green'
                        : 'inline-flex items-center gap-1.5 rounded-xs border border-line bg-paper-2 px-2.5 py-0.5 font-bold text-muted transition duration-150 hover:border-line-strong focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green'
                    }
                  >
                    <ShieldCheck className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>
                      {guardrailSummary.enabled
                        ? t('guardrailsChip', {
                            count: guardrailSummary.activeRuleCount,
                          })
                        : t('guardrailsPausedChip')}
                    </span>
                  </Link>
                ) : null}
                <span className="inline-flex items-center gap-1.5 rounded-xs border border-blue-line bg-blue-tint px-2.5 py-0.5 font-bold text-blue">
                  <span
                    aria-hidden="true"
                    className="h-2 w-2 rounded-full bg-blue"
                  />
                  <span>
                    {t('watchersCount', {
                      count: env?.watchers.length ?? 0,
                    })}
                  </span>
                </span>
              </div>
            </div>
          </div>

          <div
            id="computer-controls"
            className="flex flex-wrap items-center gap-2.5"
          >
            <RunnerControl
              key={`${workspaceId}:${bot.id}:${user?.id}`}
              workspaceId={workspaceId}
              botId={bot.id}
              userId={user?.id ?? ''}
              canManage={canManage}
            />
            {envStatus === 'running' ? (
              <>
                <Button
                  variant="secondary"
                  disabled={
                    !canManage || envBusy !== null || !!missingModelPrice
                  }
                  onClick={() => void handleLifecycle('restart')}
                >
                  <RotateCcw className="h-4 w-4" aria-hidden="true" />
                  <span>
                    {envBusy === 'restart'
                      ? t('restartingSandbox')
                      : t('restartSandbox')}
                  </span>
                </Button>
                <Button
                  variant="secondary"
                  disabled={!canManage || envBusy !== null}
                  onClick={() => void handleLifecycle('stop')}
                >
                  <Square className="h-4 w-4" aria-hidden="true" />
                  <span>
                    {envBusy === 'stop'
                      ? t('stoppingSandbox')
                      : t('stopSandbox')}
                  </span>
                </Button>
              </>
            ) : (
              <Button
                variant="primary"
                disabled={
                  !canManage ||
                  envBusy !== null ||
                  envStatus === 'creating' ||
                  !!missingModelPrice
                }
                onClick={() => void handleLifecycle('start')}
              >
                <Play className="h-4 w-4" aria-hidden="true" />
                <span>
                  {envBusy === 'start'
                    ? t('startingSandbox')
                    : t('startSandbox')}
                </span>
              </Button>
            )}

            <Link
              href={`/bots/${bot.id}/settings`}
              className="inline-flex min-h-[44px] items-center gap-2 rounded-sm border-[1.5px] border-line bg-paper px-4 text-[15px] font-bold text-ink transition duration-150 hover:border-green-light hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              <SlidersHorizontal className="h-4 w-4" aria-hidden="true" />
              <span>{t('settingsLink')}</span>
            </Link>
          </div>
        </div>
      </div>

      {actionErrorKey ? (
        <Alert tone="warning">{tErrors(actionErrorKey)}</Alert>
      ) : null}
      {missingModelPrice ? (
        <MissingModelPriceNotice
          price={missingModelPrice}
          canManagePrices={canManageMembers(activeWorkspace.role)}
        />
      ) : null}
      {(bot.unresolvedUsageCount ?? 0) > 0 ? (
        <UnresolvedUsageNotice
          count={bot.unresolvedUsageCount ?? 0}
          canManageBudgets={canManageMembers(activeWorkspace.role)}
        />
      ) : null}

      <div className="flex flex-col gap-4 lg:min-h-0 lg:flex-1 lg:flex-row lg:items-stretch lg:gap-5">
        {!isFullscreen ? (
          <WorkspaceLayoutRail value={view} onChange={setView} />
        ) : null}

        <div
          className={
            showComputer
              ? 'grid min-w-0 flex-1 gap-5 lg:min-h-0 lg:grid-cols-[400px_minmax(0,1fr)] lg:grid-rows-[minmax(0,1fr)] lg:items-stretch'
              : 'flex min-w-0 flex-1 flex-col gap-4 lg:min-h-0 lg:flex-row lg:items-stretch'
          }
        >
          {!isFullscreen && !showComputer ? (
            <WorkspaceComputerBar
              stateLabel={t(`status.${envStatus}`)}
              running={envStatus === 'running'}
              onShowComputer={() => openSplit('desktop')}
            />
          ) : null}

          {!isFullscreen ? (
            <Card
              className={
                showComputer
                  ? 'order-2 flex max-h-[40rem] min-h-0 flex-col gap-3 p-4 lg:order-none lg:max-h-none'
                  : 'flex h-[clamp(38rem,calc(100dvh-16rem),56rem)] min-w-0 flex-1 flex-col p-4 sm:p-5 lg:h-auto lg:min-h-0'
              }
            >
              {/* Keep one chat mounted so changing the layout keeps the draft and stream. */}
              <div
                className={
                  showComputer
                    ? 'contents'
                    : 'flex min-h-0 w-full flex-1 flex-col gap-3'
                }
              >
                {sessionPanelContent}
              </div>
            </Card>
          ) : null}

          {/* In the chat view an open thread takes the activity strip's place. */}
          {!showComputer ? (
            <div ref={setThreadHost} className="contents" />
          ) : null}

          {!showComputer && !threadOpen ? (
            <WorkspaceActivityStrip
              workspaceId={workspaceId}
              botId={bot.id}
              botName={bot.name}
              envStatus={envStatus}
              actions={desktopActions}
              cpuPercent={cpuPercentRounded}
              cpuVcpus={cpuVcpus}
              memoryUsedMiB={stats.memoryUsedMiB}
              memoryLimitMiB={stats.memoryLimitMiB}
              memoryPercent={memPercent}
              toolPanel={
                stripShowsTools ? (
                  <ToolCallsSidebar
                    trace={toolTrace ?? EMPTY_TOOL_TRACE}
                    selectedTurnKey={selectedToolTurnKey}
                    onJumpToMessage={jumpToMessage}
                  />
                ) : null
              }
              onCloseTools={() => setStripShowsTools(false)}
              onOpenSplit={openSplit}
            />
          ) : null}

          <section
            aria-label={t('computer.regionLabel', { name: bot.name })}
            hidden={!showComputer}
            className={
              showComputer
                ? 'order-1 flex min-w-0 flex-col gap-4 lg:order-none lg:min-h-0'
                : 'hidden'
            }
          >
            <div
              ref={computerPanelRef}
              role={isFullscreen ? 'dialog' : undefined}
              aria-modal={isFullscreen ? true : undefined}
              aria-label={
                isFullscreen
                  ? t('computer.fullscreenRegionLabel', { name: bot.name })
                  : undefined
              }
              className={
                isFullscreen
                  ? 'fixed inset-0 z-50 flex flex-col overflow-hidden bg-terminal text-on-dark'
                  : 'flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border border-line bg-paper shadow-card'
              }
            >
              {isFullscreen ? (
                <div className="flex min-h-[56px] flex-wrap items-center justify-between gap-3 border-b border-dark bg-dark-2 px-4 py-2">
                  <div className="flex min-w-0 flex-wrap items-center gap-3">
                    <BotAvatar
                      seed={bot.avatarSeed}
                      mood={mapEnvMood(envStatus, bot.mood)}
                      size={30}
                      tile
                      decorative
                    />
                    <span className="whitespace-nowrap text-[16px] font-black text-paper">
                      {bot.name}
                    </span>
                    <StatusChip
                      status={vncStatusChip.status}
                      label={vncStatusChip.label}
                    />
                    <span className="hidden whitespace-nowrap font-mono text-[12px] text-on-dark-muted sm:inline">
                      {t('vnc.resolution')}
                    </span>
                    <span className="hidden whitespace-nowrap rounded-xs border border-dark bg-terminal px-2.5 py-1 font-mono text-[12px] text-on-dark md:inline-flex">
                      {t('computer.fullscreenTelemetry', {
                        cpu: cpuPercentRounded,
                        memUsed: stats.memoryUsedMiB,
                        memLimit: stats.memoryLimitMiB,
                      })}
                    </span>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <DesktopControlButton
                      inControl={userHoldsControl}
                      busy={controlBusy}
                      canControl={canControl}
                      canTakeControl={canToggleControl}
                      lockedBy={
                        lockedByOther ? controlHolder?.displayName : undefined
                      }
                      onTake={handleTakeControl}
                      onRelease={handleReleaseControl}
                      fullscreen
                    />

                    <button
                      type="button"
                      aria-expanded={fullscreenChatOpen}
                      onClick={() => setFullscreenChatOpen((open) => !open)}
                      className={`inline-flex min-h-[44px] items-center gap-2 whitespace-nowrap rounded-sm border px-3.5 text-[14px] font-bold transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green-light ${
                        fullscreenChatOpen
                          ? 'border-green-light bg-green-600 text-paper'
                          : 'border-dark bg-terminal text-paper hover:border-green-light'
                      }`}
                    >
                      <MessageSquare className="h-4 w-4" aria-hidden="true" />
                      <span>
                        {fullscreenChatOpen
                          ? t('computer.fullscreenChatClose')
                          : t('computer.fullscreenChatToggle')}
                      </span>
                    </button>

                    <button
                      type="button"
                      aria-label={
                        browserFullscreen
                          ? t('computer.exitBrowserFullscreen')
                          : t('computer.browserFullscreen')
                      }
                      aria-pressed={browserFullscreen}
                      onClick={toggleBrowserFullscreen}
                      className="grid h-11 w-11 shrink-0 place-items-center rounded-sm border border-dark bg-terminal text-on-dark transition duration-150 hover:border-green-light hover:text-paper focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green-light"
                    >
                      {browserFullscreen ? (
                        <Minimize2 className="h-4 w-4" aria-hidden="true" />
                      ) : (
                        <Maximize2 className="h-4 w-4" aria-hidden="true" />
                      )}
                    </button>

                    <button
                      type="button"
                      onClick={exitDesktopFullscreen}
                      className="inline-flex min-h-[44px] items-center gap-2 whitespace-nowrap rounded-sm border border-line-strong/40 bg-transparent px-3.5 text-[14px] font-bold text-paper transition duration-150 hover:border-green-light hover:bg-dark focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green-light"
                    >
                      <Minimize2 className="h-4 w-4" aria-hidden="true" />
                      <span>{t('computer.exitFullscreen')}</span>
                      <kbd className="rounded-xs border border-line-strong/40 bg-terminal px-1.5 py-0.5 font-mono text-[11px] text-on-dark-muted">
                        {t('computer.exitFullscreenHint')}
                      </kbd>
                    </button>
                  </div>
                </div>
              ) : (
                <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line px-4 py-3">
                  <div
                    role="group"
                    aria-label={t('computer.tabsLabel')}
                    className="flex flex-wrap gap-1 rounded-md bg-paper-2 p-1"
                  >
                    <button
                      type="button"
                      aria-pressed={activeTab === 'desktop'}
                      onClick={() => setActiveTab('desktop')}
                      className={`inline-flex min-h-[40px] items-center gap-2 rounded-sm px-3.5 text-[14px] font-bold transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                        activeTab === 'desktop'
                          ? 'bg-dark text-paper'
                          : 'text-ink-2 hover:bg-paper hover:text-ink'
                      }`}
                    >
                      <Monitor className="h-4 w-4" aria-hidden="true" />
                      <span>{t('computer.tabs.desktop')}</span>
                    </button>
                    <button
                      type="button"
                      aria-label={t('computer.tabs.actions')}
                      aria-pressed={activeTab === 'actions'}
                      onClick={() => setActiveTab('actions')}
                      className={`inline-flex min-h-[40px] items-center gap-2 rounded-sm px-3.5 text-[14px] font-bold transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                        activeTab === 'actions'
                          ? 'bg-dark text-paper'
                          : 'text-ink-2 hover:bg-paper hover:text-ink'
                      }`}
                    >
                      <ListChecks className="h-4 w-4" aria-hidden="true" />
                      <span>{t('computer.tabs.actions')}</span>
                      {desktopActions.length > 0 ? (
                        <span
                          aria-hidden="true"
                          className={`text-[12px] ${
                            activeTab === 'actions'
                              ? 'text-on-dark'
                              : 'text-muted'
                          }`}
                        >
                          {desktopActions.length}
                        </span>
                      ) : null}
                    </button>
                    <button
                      type="button"
                      aria-pressed={activeTab === 'terminal'}
                      onClick={() => setActiveTab('terminal')}
                      className={`inline-flex min-h-[40px] items-center gap-2 rounded-sm px-3.5 text-[14px] font-bold transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                        activeTab === 'terminal'
                          ? 'bg-dark text-paper'
                          : 'text-ink-2 hover:bg-paper hover:text-ink'
                      }`}
                    >
                      <TerminalIcon className="h-4 w-4" aria-hidden="true" />
                      <span>{t('computer.tabs.terminal')}</span>
                    </button>
                    <button
                      type="button"
                      aria-pressed={activeTab === 'files'}
                      onClick={() => setActiveTab('files')}
                      className={`inline-flex min-h-[40px] items-center gap-2 rounded-sm px-3.5 text-[14px] font-bold transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                        activeTab === 'files'
                          ? 'bg-dark text-paper'
                          : 'text-ink-2 hover:bg-paper hover:text-ink'
                      }`}
                    >
                      <Folder className="h-4 w-4" aria-hidden="true" />
                      <span>{t('computer.tabs.files')}</span>
                    </button>
                    <button
                      type="button"
                      aria-pressed={activeTab === 'toolCalls'}
                      onClick={() => setActiveTab('toolCalls')}
                      className={`inline-flex min-h-[40px] items-center gap-2 rounded-sm px-3.5 text-[14px] font-bold transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                        activeTab === 'toolCalls'
                          ? 'bg-dark text-paper'
                          : 'text-ink-2 hover:bg-paper hover:text-ink'
                      }`}
                    >
                      <Wrench className="h-4 w-4" aria-hidden="true" />
                      <span>{t('computer.tabs.toolCalls')}</span>
                      {toolTrace && toolTrace.totalSteps > 0 ? (
                        <span
                          aria-hidden="true"
                          className={`text-[12px] ${
                            activeTab === 'toolCalls'
                              ? 'text-on-dark'
                              : 'text-muted'
                          }`}
                        >
                          {toolTrace.totalSteps}
                        </span>
                      ) : null}
                    </button>
                    <button
                      type="button"
                      aria-pressed={activeTab === 'changes'}
                      onClick={() => setActiveTab('changes')}
                      className={`inline-flex min-h-[40px] items-center gap-2 rounded-sm px-3.5 text-[14px] font-bold transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                        activeTab === 'changes'
                          ? 'bg-dark text-paper'
                          : 'text-ink-2 hover:bg-paper hover:text-ink'
                      }`}
                    >
                      <GitBranch className="h-4 w-4" aria-hidden="true" />
                      <span>{t('computer.tabs.changes')}</span>
                    </button>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    {activeTab === 'desktop' && envStatus === 'running' ? (
                      <StatusChip
                        status={vncStatusChip.status}
                        label={vncStatusChip.label}
                      />
                    ) : null}

                    <DesktopControlButton
                      inControl={userHoldsControl}
                      busy={controlBusy}
                      canControl={canControl}
                      canTakeControl={canToggleControl}
                      lockedBy={
                        lockedByOther ? controlHolder?.displayName : undefined
                      }
                      onTake={handleTakeControl}
                      onRelease={handleReleaseControl}
                    />

                    {activeTab === 'desktop' ? (
                      <Button
                        ref={fullscreenTriggerRef}
                        variant="secondary"
                        aria-label={t('computer.fullscreenAria', {
                          name: bot.name,
                        })}
                        disabled={envStatus !== 'running'}
                        onClick={() => setDesktopFullscreen(true)}
                        className="whitespace-nowrap"
                      >
                        <Maximize2 className="h-4 w-4" aria-hidden="true" />
                        <span>{t('computer.fullscreen')}</span>
                      </Button>
                    ) : null}
                  </div>
                </div>
              )}

              {userHoldsControl ? (
                <div
                  role="region"
                  aria-label={t('computer.takeoverBannerTitle', {
                    name: bot.name,
                  })}
                  className="flex flex-wrap items-center gap-3 border-b border-mint-line bg-mint-soft px-4 py-3 text-ink"
                >
                  <p className="flex-1 text-[13px] font-bold text-ink">
                    {t('computer.takeoverBannerTitle', { name: bot.name })}
                  </p>
                  <div className="flex min-w-[240px] flex-1 items-center gap-2">
                    <label htmlFor="handback-note-input" className="sr-only">
                      {t('computer.handbackNoteLabel')}
                    </label>
                    <input
                      id="handback-note-input"
                      type="text"
                      value={handbackNote}
                      onChange={(e) => setHandbackNote(e.target.value)}
                      placeholder={t('computer.handbackNotePlaceholder')}
                      maxLength={500}
                      className="min-h-[44px] w-full rounded-sm border-[1.5px] border-mint-line bg-paper px-3 text-[13px] text-ink placeholder:text-muted focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                    />
                    <Button
                      variant="primary"
                      arrow
                      disabled={controlBusy}
                      onClick={() => void handleReleaseControl()}
                    >
                      {t('computer.releaseWithArrow', { name: bot.name })}
                    </Button>
                  </div>
                </div>
              ) : null}

              <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
                {activeTab === 'toolCalls' ? (
                  <div className="max-h-[560px] flex-1 overflow-y-auto p-4 lg:max-h-none">
                    <ToolCallsSidebar
                      trace={toolTrace ?? EMPTY_TOOL_TRACE}
                      selectedTurnKey={selectedToolTurnKey}
                      onJumpToMessage={jumpToMessage}
                    />
                  </div>
                ) : activeTab === 'changes' ? (
                  <div className="flex min-h-0 flex-1 flex-col p-4">
                    <GitChangesPanel
                      workspaceId={workspaceId}
                      botId={bot.id}
                      botName={bot.name}
                      botAvatarSeed={bot.avatarSeed}
                      sandboxRunning={envStatus === 'running'}
                      variant="workspace"
                      selection={gitSelection}
                      onSelectFile={(filePath) =>
                        setGitSelection((prev) =>
                          prev
                            ? { ...prev, filePath }
                            : { botId: bot.id, filePath },
                        )
                      }
                      onExpandDiff={(opts) =>
                        setGitModal({
                          open: true,
                          scope: opts.scope,
                          mode: opts.mode,
                          repoPath: opts.repoPath,
                          baseRef: opts.baseRef,
                          snapshotId: opts.snapshotId,
                          filePath: opts.filePath,
                        })
                      }
                    />
                  </div>
                ) : envStatus !== 'running' ? (
                  <div className="flex min-h-[320px] flex-1 flex-col items-start justify-center gap-3 bg-paper-2 p-8">
                    <h2 className="text-[22px] font-black text-ink">
                      {t('computer.stoppedTitle')}
                    </h2>
                    <p className="max-w-lg text-[15px] leading-[1.6] text-ink-2">
                      {t('computer.stoppedBody')}
                    </p>
                    {!canManage ? (
                      <Alert tone="info">
                        {t('computer.viewerStoppedNotice')}
                      </Alert>
                    ) : null}
                  </div>
                ) : desktopActive ? (
                  <div
                    className={
                      isFullscreen
                        ? 'flex min-h-0 flex-1 items-center justify-center overflow-auto bg-terminal p-3 sm:p-5'
                        : 'lg:flex lg:min-h-[240px] lg:flex-1 lg:flex-col lg:justify-center lg:overflow-hidden lg:bg-terminal lg:[container-type:size]'
                    }
                  >
                    <VncViewport
                      hideHeader
                      wsUrl={wsUrl}
                      ticket={ticket?.ticket ?? ''}
                      inControl={userHoldsControl}
                      canTakeControl={canToggleControl}
                      controlBusy={controlBusy}
                      stageContainerClassName={
                        isFullscreen
                          ? userHoldsControl
                            ? 'max-w-[calc((100vh-184px)*1.6)]'
                            : 'max-w-[calc((100vh-116px)*1.6)]'
                          : 'mx-auto lg:max-w-[calc(100cqh*1.6)]'
                      }
                      stageClassName={
                        isFullscreen
                          ? 'rounded-md border border-dark shadow-card-hover'
                          : ''
                      }
                      onConnectionChange={setVncConnected}
                      onConnectFailed={handleConnectFailed}
                      showCursor={
                        !userHoldsControl &&
                        cursorPoint?.coordX != null &&
                        cursorPoint.coordY != null
                      }
                      cursor={
                        cursorPoint?.coordX != null &&
                        cursorPoint.coordY != null
                          ? {
                              x: cursorPoint.coordX,
                              y: cursorPoint.coordY,
                              label: bot.name,
                            }
                          : null
                      }
                    />
                  </div>
                ) : activeTab === 'actions' ? (
                  <ActionTimeline
                    workspaceId={workspaceId}
                    botId={bot.id}
                    actions={desktopActions}
                    retentionDays={retentionDays}
                  />
                ) : null}

                {/* Keep the terminal and editor state when users switch tabs. */}
                <WorkspaceTerminal
                  key={`terminal-${workspaceId}-${bot.id}`}
                  active={
                    showComputer &&
                    envStatus === 'running' &&
                    activeTab === 'terminal'
                  }
                  workspaceId={workspaceId}
                  botId={bot.id}
                  canManage={canManage}
                  onActionError={setActionErrorKey}
                />
                <WorkspaceFiles
                  key={`files-${workspaceId}-${bot.id}`}
                  active={
                    showComputer &&
                    envStatus === 'running' &&
                    activeTab === 'files'
                  }
                  workspaceId={workspaceId}
                  botId={bot.id}
                  canManage={canManage}
                  onActionError={setActionErrorKey}
                />
              </div>

              {isFullscreen ? (
                fullscreenChatOpen ? (
                  <aside
                    aria-label={t('session.title')}
                    className="fixed inset-y-0 right-0 top-[56px] z-20 flex w-full max-w-[400px] flex-col gap-3 border-l border-line bg-paper p-4 text-ink shadow-card-hover"
                  >
                    {sessionPanelContent}
                  </aside>
                ) : null
              ) : (
                <div className="grid shrink-0 gap-4 border-t border-line bg-paper px-4 py-3 sm:grid-cols-2 xl:grid-cols-4">
                  <div className="flex min-w-0 flex-col justify-between gap-1">
                    <Eyebrow>{t('meters.imageLabel')}</Eyebrow>
                    <p className="break-all font-mono text-[13px] font-bold text-ink">
                      {env?.image ?? bot.driverType}
                    </p>
                  </div>

                  {[
                    {
                      key: 'cpu',
                      label: t('meters.cpuLabel'),
                      value: t('meters.cpuValue', {
                        percent: cpuPercentRounded,
                      }),
                      detail: t('meters.cpuDetail', { vcpus: cpuVcpus }),
                      percent: cpuPercentRounded,
                      barClass: 'bg-green',
                    },
                    {
                      key: 'memory',
                      label: t('meters.memoryLabel'),
                      value: t('meters.memoryValue', {
                        used: stats.memoryUsedMiB,
                      }),
                      detail: t('meters.memoryDetail', {
                        limit: stats.memoryLimitMiB,
                      }),
                      percent: memPercent,
                      barClass: 'bg-blue',
                    },
                    {
                      key: 'volume',
                      label: t('meters.volumeLabel'),
                      value: t('meters.volumeValue', {
                        used: stats.volumeUsedMiB,
                      }),
                      detail: t('meters.volumeDetail', {
                        limit: stats.volumeLimitMiB,
                      }),
                      percent: volPercent,
                      barClass: 'bg-dark',
                    },
                  ].map((meter) => (
                    <div
                      key={meter.key}
                      className="flex min-w-0 flex-col justify-between gap-1.5"
                    >
                      <div className="flex items-baseline justify-between gap-2">
                        <Eyebrow>{meter.label}</Eyebrow>
                        <p className="text-[13px] font-black text-ink">
                          {meter.value}{' '}
                          <span className="font-normal text-muted">
                            {meter.detail}
                          </span>
                        </p>
                      </div>
                      <div
                        role="progressbar"
                        aria-label={meter.label}
                        aria-valuemin={0}
                        aria-valuemax={100}
                        aria-valuenow={meter.percent}
                        className="h-1.5 overflow-hidden rounded-pill bg-line"
                      >
                        <div
                          className={`h-full ${meter.barClass}`}
                          style={{ width: `${meter.percent}%` }}
                        />
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </section>
        </div>
      </div>

      <GitDiffOverlayModal
        open={gitModal.open}
        workspaceId={workspaceId}
        botId={bot.id}
        botName={bot.name}
        botAvatarSeed={bot.avatarSeed}
        sandboxRunning={envStatus === 'running'}
        canPost={canChat}
        initialScope={gitModal.scope}
        initialMode={gitModal.mode}
        initialSnapshotId={gitModal.snapshotId ?? null}
        initialRepoPath={gitModal.repoPath ?? ''}
        initialBaseRef={gitModal.baseRef ?? ''}
        initialFilePath={gitModal.filePath ?? null}
        onClose={() => setGitModal((prev) => ({ ...prev, open: false }))}
        onOpenInFiles={
          envStatus === 'running'
            ? () => {
                setGitModal((prev) => ({ ...prev, open: false }));
                setView('computer');
                setActiveTab('files');
              }
            : undefined
        }
        onAskBotAboutFile={(repoName, filePath) => {
          setGitModal((prev) => ({ ...prev, open: false }));
          setDraftPrefill((prev) => ({
            text: tGit('askBotPrompt', { repo: repoName, file: filePath }),
            nonce: (prev?.nonce ?? 0) + 1,
          }));
        }}
      />
    </div>
  );
}
