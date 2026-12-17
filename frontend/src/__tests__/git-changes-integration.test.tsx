// SPDX-License-Identifier: AGPL-3.0-only

import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactElement } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { QueryProvider } from '@/components/providers/QueryProvider';
import { TeamScreen } from '@/components/team/TeamScreen';
import { BotWorkspaceView } from '@/components/workspace/BotWorkspaceView';
import {
  getBot,
  getBotEnvironment,
  getBotGitChanges,
  getWorkspaceGuardrails,
  listBotGitRepos,
  listBotSecrets,
  listDesktopActions,
  requestJson,
} from '@/lib/api-client';
import type { Bot, WorkspaceMember } from '@/types/api';
import type { components } from '@/types/openapi.gen';
import messages from '../../messages/en.json';

vi.mock('next/navigation', () => ({
  useRouter: () => ({
    push: vi.fn(),
    replace: vi.fn(),
    prefetch: vi.fn(),
    refresh: vi.fn(),
  }),
  usePathname: () => '/bots/bot-1',
  useParams: () => ({ botId: 'bot-1' }),
}));

vi.mock('@/context/AuthContext', () => {
  const auth = {
    user: { id: 'user-1', email: 'jan@example.com', displayName: 'Jan' },
    activeWorkspace: {
      id: 'ws-1',
      name: 'dunkel.Tech',
      slug: 'dunkel-tech',
      role: 'owner',
    },
  };
  return { useAuth: () => auth };
});

vi.mock('@/components/workspace/VncViewport', () => ({
  VncViewport: () => <div data-testid="vnc-viewport" />,
}));

vi.mock('@/lib/api-client', async () => {
  const actual =
    await vi.importActual<typeof import('@/lib/api-client')>(
      '@/lib/api-client',
    );
  return {
    ...actual,
    requestJson: vi.fn(),
    getAccessToken: vi.fn(() => null),
    getBot: vi.fn(),
    getBotEnvironment: vi.fn(),
    getWorkspaceGuardrails: vi.fn(),
    listBotSecrets: vi.fn(),
    listDesktopActions: vi.fn(),
    listBotGitRepos: vi.fn(),
    getBotGitChanges: vi.fn(),
  };
});

const request = vi.mocked(requestJson);
type Group = components['schemas']['Group'];
type ChatMessage = components['schemas']['ChatMessage'];

const bot: Bot = {
  id: 'bot-1',
  workspaceId: 'ws-1',
  name: 'Atlas',
  description: 'Maintains dt_cron',
  avatarSeed: 'atlas-005a',
  llmMode: 'cli',
  llmProvider: 'claude',
  llmModel: 'claude-opus-5-5',
  driverType: 'docker',
  replyLanguage: 'en',
  turnTimeoutMinutes: 10,
  status: 'idle',
  mood: 'idle',
  createdAt: '2026-12-07T14:00:00Z',
  updatedAt: '2026-12-07T14:00:00Z',
};

const humans: WorkspaceMember[] = [
  {
    workspaceId: 'ws-1',
    userId: 'user-1',
    email: 'jan@example.com',
    displayName: 'Jan',
    locale: 'en',
    role: 'owner',
    joinedAt: '2026-12-07T14:00:00Z',
  },
];

const group: Group = {
  id: 'group-1',
  name: 'odoo-maintenance',
  goal: 'Ship IMAP retry fix',
  leadBotId: 'bot-1',
  botTalk: false,
  turnLimit: 20,
  handoffLimit: 3,
  answerPolicy: 'mentioned_else_lead',
  askBefore: [],
  budgetLimitMicros: 100,
  paused: false,
  pauseReason: '',
  turnsSinceHuman: 0,
  unread: 0,
  members: [
    { type: 'bot', id: 'bot-1', roleText: 'lead', name: 'Atlas' },
    { type: 'user', id: 'user-1', roleText: '', name: 'Jan' },
  ],
};

const SAMPLE_DIFF = [
  'diff --git a/models/fetchmail.py b/models/fetchmail.py',
  '--- a/models/fetchmail.py',
  '+++ b/models/fetchmail.py',
  '@@ -12,2 +12,3 @@ def _fetch_mail(self):',
  '-    return server.fetch()',
  '+    self.retry_count += 1',
  '+    return server.fetch_with_backoff()',
].join('\n');

const gitCardMessages: ChatMessage[] = [
  {
    id: 'msg-1',
    position: 1,
    senderType: 'bot',
    senderBotId: 'bot-1',
    kind: 'text',
    content: 'Wrapped `_fetch_mail()` with exponential backoff.',
    createdAt: '2026-12-07T14:21:00Z',
  },
  {
    id: 'msg-2',
    position: 2,
    senderType: 'bot',
    senderBotId: 'bot-1',
    kind: 'git_changes',
    content: 'dt_cron: 1 files changed (+2 -1)',
    gitChanges: {
      snapshotId: 'snap-1',
      turnId: 'turn-1',
      botId: 'bot-1',
      repoPath: '/home/bot/dt_cron',
      repoName: 'dt_cron',
      branch: 'fix/imap-retry',
      headSha: 'a84f2c1',
      filesChanged: 1,
      additions: 2,
      deletions: 1,
      truncated: false,
      files: [
        {
          path: 'models/fetchmail.py',
          status: 'modified',
          additions: 2,
          deletions: 1,
          binary: false,
          truncated: false,
        },
      ],
    },
    createdAt: '2026-12-07T14:21:01Z',
  },
];

function renderWithProviders(ui: ReactElement) {
  return render(
    <QueryProvider>
      <NextIntlClientProvider locale="en" messages={messages}>
        {ui}
      </NextIntlClientProvider>
    </QueryProvider>,
  );
}

describe('In-chat Git changes integration', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: true,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });

    vi.mocked(getBot).mockResolvedValue(bot);
    vi.mocked(getBotEnvironment).mockResolvedValue({
      botId: 'bot-1',
      workspaceId: 'ws-1',
      driver: 'docker',
      envId: 'env-1',
      status: 'running',
      controlHolder: null,
      controlNote: '',
      image: 'botbox/sandbox:dev',
      cpuMillis: 2000,
      memoryMiB: 4096,
      volumeRef: 'vol-1',
      stats: {
        cpuPercent: 0,
        memoryUsedMiB: 0,
        memoryLimitMiB: 4096,
        volumeUsedMiB: 0,
        volumeLimitMiB: 10240,
      },
      watchers: [],
      startedAt: '2026-12-07T14:00:00Z',
      updatedAt: '2026-12-07T14:00:00Z',
    });
    vi.mocked(getWorkspaceGuardrails).mockResolvedValue(null as never);
    vi.mocked(listBotSecrets).mockResolvedValue({ secrets: [] });
    vi.mocked(listDesktopActions).mockResolvedValue({
      actions: [],
      screenshotRetentionDays: 7,
    });
    vi.mocked(listBotGitRepos).mockResolvedValue({
      repos: [
        {
          path: '/home/bot/dt_cron',
          name: 'dt_cron',
          branch: 'fix/imap-retry',
          headSha: 'a84f2c1',
          dirtyFiles: 1,
          untrackedFiles: 0,
          branches: ['fix/imap-retry', 'main', 'odoo-20'],
        },
      ],
    });
    vi.mocked(getBotGitChanges).mockResolvedValue({
      botId: 'bot-1',
      scope: 'turn',
      snapshotId: 'snap-1',
      turnId: 'turn-1',
      repoPath: '/home/bot/dt_cron',
      repoName: 'dt_cron',
      branch: 'fix/imap-retry',
      headSha: 'a84f2c1',
      filesChanged: 1,
      additions: 2,
      deletions: 1,
      files: gitCardMessages[1]?.gitChanges?.files ?? [],
      untrackedFiles: [],
      diffText: SAMPLE_DIFF,
      truncated: false,
      sandboxRunning: true,
      capturedAt: '2026-12-07T14:21:01Z',
    });
  });

  afterEach(() => {
    cleanup();
  });

  it('opens Changes tab and wide Split Diff modal from BotWorkspaceView inline card', async () => {
    request.mockImplementation((path: string) => {
      if (path.endsWith('/runtime')) return Promise.resolve({ paused: false });
      if (path.endsWith('/chats')) return Promise.resolve([]);
      if (path.endsWith('/dm')) {
        return Promise.resolve({ id: 'conv-1', botId: 'bot-1' });
      }
      if (path.includes('/conversations/conv-1/messages')) {
        return Promise.resolve({ messages: gitCardMessages, turns: [] });
      }
      if (path.includes('/budgets')) {
        return Promise.resolve({ spendTodayMicros: 0, budgets: [] });
      }
      return Promise.resolve({});
    });

    renderWithProviders(<BotWorkspaceView />);

    const viewDiffBtn = await screen.findByRole('button', {
      name: 'View diff',
    });
    fireEvent.click(viewDiffBtn);

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Changes' })).toHaveAttribute(
        'aria-pressed',
        'true',
      );
    });
    await waitFor(() => {
      expect(
        screen.getByText('return server.fetch_with_backoff()'),
      ).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Expand diff' }));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeInTheDocument();
    });

    fireEvent.click(
      screen.getByRole('button', { name: 'Ask Atlas about file' }),
    );
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    });
    const composer = screen.getByRole('textbox', { name: 'Message' });
    expect(composer).toHaveValue(
      'Please check `models/fetchmail.py` in `dt_cron`: ',
    );
  });

  it('opens Changes inspector and Split Diff modal from TeamScreen group card', async () => {
    request.mockImplementation((path: string) => {
      if (path.endsWith('/groups')) return Promise.resolve([group]);
      if (path.endsWith('/bots')) return Promise.resolve({ bots: [bot] });
      if (path.endsWith('/members'))
        return Promise.resolve({ members: humans });
      if (path.endsWith('/approvals'))
        return Promise.resolve({ approvals: [] });
      if (path.endsWith('/notifications')) {
        return Promise.resolve({ notifications: [] });
      }
      if (path.includes('/groups/group-1/messages')) {
        return Promise.resolve({ messages: gitCardMessages, turns: [] });
      }
      if (path.endsWith('/groups/group-1/read')) {
        return Promise.resolve({});
      }
      return Promise.resolve({});
    });

    renderWithProviders(
      <TeamScreen
        workspaceId="ws-1"
        userId="user-1"
        displayName="Jan"
        role="owner"
        workspaceName="dunkel.Tech"
      />,
    );

    const viewDiffBtn = await screen.findByRole('button', {
      name: 'View diff',
    });
    fireEvent.click(viewDiffBtn);

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Changes' })).toHaveAttribute(
        'aria-pressed',
        'true',
      );
    });
    await waitFor(() => {
      expect(
        screen.getByText('return server.fetch_with_backoff()'),
      ).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Open split diff' }));
    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeInTheDocument();
    });
  });
});
