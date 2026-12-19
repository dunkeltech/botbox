// SPDX-License-Identifier: AGPL-3.0-only

import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ContextUsagePanel } from '@/components/chat/ContextUsagePanel';
import { percentOf, windowLevel } from '@/components/chat/contextUsage';
import { QueryProvider } from '@/components/providers/QueryProvider';
import { TeamScreen } from '@/components/team/TeamScreen';
import { ApiClientError, getAccessToken, requestJson } from '@/lib/api-client';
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
  usePathname: () => '/team',
  useParams: () => ({}),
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

vi.mock('@/lib/api-client', async () => {
  const actual =
    await vi.importActual<typeof import('@/lib/api-client')>(
      '@/lib/api-client',
    );
  return {
    ...actual,
    requestJson: vi.fn(),
    getAccessToken: vi.fn(() => null),
  };
});

const request = vi.mocked(requestJson);
const copy = messages.chat.contextUsage;
type ContextUsage = components['schemas']['ContextUsage'];
type ContextUsageRequest = components['schemas']['ContextUsageRequest'];
type Group = components['schemas']['Group'];

function renderWithIntl(ui: React.ReactNode) {
  return render(
    <NextIntlClientProvider locale="en" messages={messages}>
      <QueryProvider>{ui}</QueryProvider>
    </NextIntlClientProvider>,
  );
}

function setViewport(wide: boolean) {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: wide && query === '(min-width: 1280px)',
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  });
}

function selectedRequest(
  overrides: Partial<ContextUsageRequest> = {},
): ContextUsageRequest {
  return {
    requestId: 'req-2',
    turnId: 'turn-2',
    createdAt: '2026-12-09T10:05:00Z',
    model: 'claude-sonnet-4-5',
    protocol: 'anthropic_messages',
    extendedContext: false,
    messageCount: 42,
    toolCount: 9,
    inputTokens: 150000,
    outputTokens: 800,
    cacheReadTokens: 120000,
    cacheWriteTokens: 10000,
    usageKnown: true,
    estimated: false,
    providerState: false,
    categories: [
      { category: 'system', bytes: 40000, tokens: 15000 },
      { category: 'tool_definitions', bytes: 80000, tokens: 30000 },
      { category: 'tool_results', bytes: 200000, tokens: 75000 },
      { category: 'images', bytes: 90000, tokens: 30000 },
    ],
    tools: Array.from({ length: 9 }, (_, index) => ({
      name: index === 8 ? '' : `mcp__botbox-computer__tool_${index}`,
      bytes: 1000 - index,
      tokens: 400 - index,
    })),
    toolsOmitted: 0,
    toolResults: [
      {
        name: 'mcp__botbox-computer__screenshot',
        count: 12,
        bytes: 400,
        tokens: 28000,
        images: 12,
      },
    ],
    toolResultsOmitted: 0,
    images: { count: 12, tokens: 30000, unestimated: 1 },
    resumed: true,
    promptSections: [
      { section: 'identity', bytes: 1600, tokens: 400 },
      { section: 'group_messages', bytes: 20000, tokens: 5000 },
    ],
    ...overrides,
  };
}

function usageFixture(overrides: Partial<ContextUsage> = {}): ContextUsage {
  return {
    botId: 'bot-1',
    provider: 'claude',
    model: 'claude-sonnet-4-5',
    contextWindow: 200000,
    contextWindowSource: 'model_table',
    selected: selectedRequest(),
    timeline: [
      {
        requestId: 'req-1',
        turnId: 'turn-1',
        createdAt: '2026-12-09T10:00:00Z',
        model: 'claude-sonnet-4-5',
        inputTokens: 90000,
        outputTokens: 400,
        cacheReadTokens: 80000,
        cacheWriteTokens: 0,
        usageKnown: true,
        primary: true,
      },
      {
        requestId: 'req-2',
        turnId: 'turn-2',
        createdAt: '2026-12-09T10:05:00Z',
        model: 'claude-sonnet-4-5',
        inputTokens: 150000,
        outputTokens: 800,
        cacheReadTokens: 120000,
        cacheWriteTokens: 10000,
        usageKnown: true,
        primary: true,
      },
      {
        requestId: 'req-3',
        turnId: 'turn-2',
        createdAt: '2026-12-09T10:06:00Z',
        model: 'claude-haiku',
        inputTokens: 300,
        outputTokens: 20,
        cacheReadTokens: 0,
        cacheWriteTokens: 0,
        usageKnown: true,
        primary: false,
      },
    ],
    ...overrides,
  };
}

const usagePath = (conversation: string, bot: string) =>
  `/api/workspaces/ws-1/conversations/${conversation}/bots/${bot}/context-usage`;

beforeEach(() => {
  vi.mocked(getAccessToken).mockReturnValue(null);
  setViewport(true);
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe('context usage helpers', () => {
  it('rounds percentages and never divides by an unknown total', () => {
    expect(percentOf(1, 3)).toBe(33);
    expect(percentOf(5, 0)).toBe(0);
    expect(percentOf(-1, 10)).toBe(0);
    expect(percentOf(Number.NaN, 10)).toBe(0);
  });

  it('uses the budget meter thresholds', () => {
    expect(windowLevel(79)).toBe('ok');
    expect(windowLevel(80)).toBe('warning');
    expect(windowLevel(99)).toBe('warning');
    expect(windowLevel(100)).toBe('full');
    expect(windowLevel(130)).toBe('full');
  });
});

describe('ContextUsagePanel', () => {
  it('shows the reported size, window meter, breakdown and bot.Box sections', async () => {
    request.mockResolvedValue(usageFixture());
    renderWithIntl(
      <ContextUsagePanel
        workspaceId="ws-1"
        conversationId="conv-1"
        bots={[{ id: 'bot-1', name: 'Atlas' }]}
      />,
    );

    expect(await screen.findByText('150,000')).toBeInTheDocument();
    expect(request).toHaveBeenCalledWith(usagePath('conv-1', 'bot-1'));
    const meter = screen.getByRole('progressbar', { name: copy.windowLabel });
    expect(meter).toHaveAttribute('aria-valuenow', '75');
    expect(
      screen.getByText('150,000 of 200,000 tokens (75%)'),
    ).toBeInTheDocument();
    expect(screen.queryByText(/Close to the limit/)).toBeNull();

    // One bot needs no picker.
    expect(screen.queryByLabelText(copy.bot)).toBeNull();

    const results = screen.getByText(copy.category.tool_results).closest('li');
    expect(results).toHaveTextContent('75,000 · 50%');
    expect(screen.getByText(copy.category.system)).toBeInTheDocument();
    expect(
      screen.getByText('12 images or files, 1 without an estimate'),
    ).toBeInTheDocument();

    expect(screen.getByText(copy.sectionsResumed)).toBeInTheDocument();
    expect(screen.getByText(copy.section.group_messages)).toBeInTheDocument();
    expect(screen.getByText('5,400')).toBeInTheDocument();

    expect(screen.getByText('9 tool definitions')).toBeInTheDocument();
    expect(screen.queryByText(copy.unknownTool)).toBeNull();
    const more = screen.getByRole('button', { name: 'Show 3 more' });
    expect(more).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(more);
    expect(screen.getByText(copy.unknownTool)).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: copy.showFewer }),
    ).toHaveAttribute('aria-expanded', 'true');

    expect(screen.getByText('12 results, 12 images')).toBeInTheDocument();
    expect(screen.getByText('28,000')).toBeInTheDocument();
  });

  it.each([
    { input: 158000, warning: false, full: false },
    { input: 160000, warning: true, full: false },
    { input: 200000, warning: true, full: true },
  ])(
    'marks $input tokens of 200,000 with warning=$warning',
    async ({ input, warning, full }) => {
      request.mockResolvedValue(
        usageFixture({ selected: selectedRequest({ inputTokens: input }) }),
      );
      renderWithIntl(
        <ContextUsagePanel
          workspaceId="ws-1"
          conversationId="conv-1"
          bots={[{ id: 'bot-1', name: 'Atlas' }]}
        />,
      );
      const meter = await screen.findByRole('progressbar', {
        name: copy.windowLabel,
      });
      expect(Boolean(screen.queryByText(/Close to the limit/))).toBe(warning);
      expect(meter.className.includes('ring-dashed')).toBe(full);
    },
  );

  it('says when the window or the usage is unknown instead of guessing', async () => {
    request.mockResolvedValueOnce(
      usageFixture({
        contextWindow: undefined,
        contextWindowSource: undefined,
      }),
    );
    renderWithIntl(
      <ContextUsagePanel
        workspaceId="ws-1"
        conversationId="conv-1"
        bots={[{ id: 'bot-1', name: 'Atlas' }]}
      />,
    );
    expect(await screen.findByText(copy.windowUnknown)).toBeInTheDocument();
    expect(screen.queryByRole('progressbar')).toBeNull();
    cleanup();

    request.mockResolvedValueOnce(
      usageFixture({
        selected: selectedRequest({
          usageKnown: false,
          estimated: true,
          inputTokens: 0,
          resumed: undefined,
          promptSections: [],
        }),
      }),
    );
    renderWithIntl(
      <ContextUsagePanel
        workspaceId="ws-1"
        conversationId="conv-1"
        bots={[{ id: 'bot-1', name: 'Atlas' }]}
      />,
    );
    expect(await screen.findByText(copy.usageUnknown)).toBeInTheDocument();
    expect(screen.getByText('—')).toBeInTheDocument();
    expect(screen.getByText(copy.estimated)).toBeInTheDocument();
    expect(screen.queryByRole('progressbar')).toBeNull();
    expect(screen.queryByText(copy.sections)).toBeNull();
  });

  it('shows an empty state before the first request', async () => {
    request.mockResolvedValue(
      usageFixture({ selected: undefined, timeline: [] }),
    );
    renderWithIntl(
      <ContextUsagePanel
        workspaceId="ws-1"
        conversationId="conv-1"
        bots={[{ id: 'bot-1', name: 'Atlas' }]}
      />,
    );
    expect(await screen.findByText(copy.empty)).toBeInTheDocument();
    expect(screen.queryByText(copy.breakdown)).toBeNull();
  });

  it('shows translated copy instead of raw API errors', async () => {
    request.mockRejectedValue(
      new ApiClientError(
        404,
        'chat.not_found',
        'bot not found in conversation',
      ),
    );
    renderWithIntl(
      <ContextUsagePanel
        workspaceId="ws-1"
        conversationId="conv-1"
        bots={[{ id: 'bot-1', name: 'Atlas' }]}
      />,
    );
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(messages.errors.chatNotFound);
    expect(alert).not.toHaveTextContent('bot not found in conversation');
  });

  it('waits for the direct message before asking for usage', () => {
    renderWithIntl(
      <ContextUsagePanel
        workspaceId="ws-1"
        conversationId={undefined}
        bots={[{ id: 'bot-1', name: 'Atlas' }]}
      />,
    );
    expect(screen.getByRole('status')).toHaveTextContent(copy.loading);
    expect(request).not.toHaveBeenCalled();
  });

  it('steps through requests, switches bots and keeps the thread scope', async () => {
    request.mockImplementation((path: string) => {
      if (path.includes('requestId=req-1')) {
        return Promise.resolve(
          usageFixture({
            selected: selectedRequest({
              requestId: 'req-1',
              inputTokens: 90000,
            }),
          }),
        );
      }
      return Promise.resolve(usageFixture());
    });
    renderWithIntl(
      <ContextUsagePanel
        workspaceId="ws-1"
        conversationId="group-1"
        bots={[
          { id: 'bot-1', name: 'Atlas' },
          { id: 'bot-2', name: 'Nova' },
        ]}
        initialBotId="bot-1"
        threadRootId="root-1"
      />,
    );
    expect(await screen.findByText(copy.threadScope)).toBeInTheDocument();
    expect(request).toHaveBeenCalledWith(
      `${usagePath('group-1', 'bot-1')}?threadRootId=root-1`,
    );
    expect(await screen.findByText(/Request 2 of 3/)).toBeInTheDocument();
    expect(
      screen.getByRole('img', {
        name: '3 requests, the latest used 300 tokens',
      }),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: copy.previous }));
    await waitFor(() =>
      expect(request).toHaveBeenCalledWith(
        `${usagePath('group-1', 'bot-1')}?threadRootId=root-1&requestId=req-1`,
      ),
    );
    expect(await screen.findByText(/Request 1 of 3/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: copy.previous })).toBeDisabled();

    fireEvent.change(screen.getByLabelText(copy.bot), {
      target: { value: 'bot-2' },
    });
    await waitFor(() =>
      expect(request).toHaveBeenCalledWith(
        `${usagePath('group-1', 'bot-2')}?threadRootId=root-1`,
      ),
    );
  });
});

const bots: Bot[] = [
  {
    id: 'bot-1',
    workspaceId: 'ws-1',
    name: 'Atlas',
    description: 'Lead',
    avatarSeed: 'atlas',
    llmMode: 'cli',
    llmProvider: 'claude',
    llmModel: 'claude-sonnet-4-5',
    driverType: 'docker',
    replyLanguage: 'en',
    turnTimeoutMinutes: 10,
    status: 'idle',
    mood: 'idle',
    createdAt: '2026-11-15T00:00:00Z',
    updatedAt: '2026-11-15T00:00:00Z',
  },
  {
    id: 'bot-2',
    workspaceId: 'ws-1',
    name: 'Nova',
    description: 'Peer',
    avatarSeed: 'nova',
    llmMode: 'cli',
    llmProvider: 'codex',
    llmModel: 'gpt-5-codex',
    driverType: 'docker',
    replyLanguage: 'en',
    turnTimeoutMinutes: 10,
    status: 'idle',
    mood: 'idle',
    createdAt: '2026-11-15T00:00:00Z',
    updatedAt: '2026-11-15T00:00:00Z',
  },
];

const humans: WorkspaceMember[] = [
  {
    workspaceId: 'ws-1',
    userId: 'user-1',
    email: 'jan@example.com',
    displayName: 'Jan',
    locale: 'en',
    role: 'owner',
    joinedAt: '2026-11-15T00:00:00Z',
  },
];

const group: Group = {
  id: 'group-1',
  name: 'release',
  goal: 'Ship it',
  leadBotId: 'bot-1',
  botTalk: true,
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
    { type: 'bot', id: 'bot-2', roleText: 'peer', name: 'Nova' },
    { type: 'user', id: 'user-1', roleText: '', name: 'Jan' },
  ],
};

function teamRoutes(path: string) {
  if (path.includes('/context-usage')) return Promise.resolve(usageFixture());
  if (path.endsWith('/groups')) return Promise.resolve([group]);
  if (path.endsWith('/bots')) return Promise.resolve({ bots });
  if (path.endsWith('/members')) return Promise.resolve({ members: humans });
  if (path.endsWith('/approvals')) return Promise.resolve({ approvals: [] });
  if (path.endsWith('/notifications'))
    return Promise.resolve({ notifications: [] });
  if (path.endsWith('/dm'))
    return Promise.resolve({ id: 'conv-dm', botId: 'bot-1' });
  if (path.includes('/messages'))
    return Promise.resolve({ messages: [], turns: [] });
  return Promise.resolve({});
}

function renderTeam(role: 'owner' | 'viewer' = 'owner') {
  return renderWithIntl(
    <TeamScreen
      workspaceId="ws-1"
      userId="user-1"
      displayName="Jan"
      role={role}
      workspaceName="dunkel.Tech"
    />,
  );
}

describe('Team context usage', () => {
  it('opens the Tokens tab for the group lead and for a bot from Details', async () => {
    request.mockImplementation(teamRoutes);
    renderTeam();

    fireEvent.click(await screen.findByRole('button', { name: 'Tokens' }));
    const aside = await screen.findByRole('complementary', {
      name: copy.title,
    });
    expect(await within(aside).findByText('150,000')).toBeInTheDocument();
    expect(request).toHaveBeenCalledWith(usagePath('group-1', 'bot-1'));
    expect(within(aside).getByLabelText(copy.bot)).toHaveValue('bot-1');

    fireEvent.click(screen.getByRole('button', { name: 'Details' }));
    fireEvent.click(
      await screen.findByRole('button', {
        name: 'Show context usage of Nova',
      }),
    );
    await waitFor(() =>
      expect(request).toHaveBeenCalledWith(usagePath('group-1', 'bot-2')),
    );
    expect(
      screen.getByRole('button', { name: 'Tokens', pressed: true }),
    ).toBeInTheDocument();
  });

  it('opens a closable sheet from the header on narrow screens', async () => {
    setViewport(false);
    request.mockImplementation(teamRoutes);
    renderTeam();

    fireEvent.click(
      await screen.findByRole('button', { name: copy.open, pressed: false }),
    );
    const dialog = await screen.findByRole('dialog', { name: copy.title });
    expect(await within(dialog).findByText('150,000')).toBeInTheDocument();
    expect(
      within(dialog).getByRole('button', { name: copy.closeDrawer }),
    ).toHaveFocus();

    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: copy.title })).toBeNull(),
    );
  });

  it('offers no context usage for a viewer direct message', async () => {
    request.mockImplementation((path: string) =>
      path.endsWith('/groups') ? Promise.resolve([]) : teamRoutes(path),
    );
    renderTeam('viewer');

    fireEvent.click(await screen.findByRole('button', { name: /Atlas/i }));
    await screen.findByRole('button', { name: 'Details' });
    expect(screen.queryByRole('button', { name: 'Tokens' })).toBeNull();
    expect(screen.queryByRole('button', { name: copy.open })).toBeNull();
    expect(request).not.toHaveBeenCalledWith(
      expect.stringContaining('/context-usage'),
    );
  });
});
