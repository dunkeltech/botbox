// SPDX-License-Identifier: AGPL-3.0-only

import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ChatPanel } from '@/components/chat/ChatPanel';
import {
  formatDayDividerLabel,
  formatFullDateTime,
  formatTimeLabel,
} from '@/components/chat/chatDate';
import { BudgetPanel } from '@/components/chat/BudgetPanel';
import { QueryProvider } from '@/components/providers/QueryProvider';
import { getAccessToken, requestBlob, requestJson } from '@/lib/api-client';
import messages from '../../messages/en.json';

vi.mock('@/lib/api-client', () => ({
  requestJson: vi.fn(),
  requestBlob: vi.fn(),
  getAccessToken: vi.fn(() => null),
}));
const request = vi.mocked(requestJson);
function show(child: React.ReactNode) {
  return render(
    <NextIntlClientProvider locale="en" messages={messages}>
      <QueryProvider>{child}</QueryProvider>
    </NextIntlClientProvider>,
  );
}
beforeEach(() => {
  vi.mocked(getAccessToken).mockReturnValue(null);
  request.mockImplementation((path: string) => {
    if (path.endsWith('/dm'))
      return Promise.resolve({ id: 'conversation-1', botId: 'bot-1' });
    if (path.includes('/messages'))
      return Promise.resolve({
        messages: [
          {
            id: 'message-1',
            position: 1,
            senderType: 'bot',
            kind: 'text',
            content: '<script>unsafe()</script>',
            createdAt: '2026-11-15T10:00:00Z',
          },
        ],
        turns: [
          { id: 'turn-1', status: 'queued', queueAhead: 2, errorCode: '' },
        ],
      });
    return Promise.resolve({
      spendTodayMicros: 800000,
      budgets: [
        {
          id: 'budget-1',
          period: 'day',
          limitMicros: 1000000,
          spentMicros: 800000,
          warning: true,
          exceeded: false,
        },
      ],
    });
  });
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});
describe('Phase 4 chat and budgets', () => {
  it('shows private history, queue position, budget warning and sends a message', async () => {
    const { container } = show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
      />,
    );
    expect(
      await screen.findByText('Queued · 2 turns ahead'),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Stop response' }),
    ).not.toBeInTheDocument();
    expect(screen.getByText('<script>unsafe()</script>')).toBeInTheDocument();
    expect(container.querySelector('script')).toBeNull();
    expect(screen.getByText(messages.chat.privacy)).toBeInTheDocument();
    expect(
      await screen.findByText(messages.chat.budgetWarning),
    ).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('Message'), {
      target: { value: 'Run tests' },
    });
    fireEvent.submit(
      screen.getByRole('button', { name: 'Send' }).closest('form')!,
    );
    await waitFor(() => {
      const sent = request.mock.calls.find(
        ([path, options]) =>
          path ===
            '/api/workspaces/ws-1/conversations/conversation-1/messages' &&
          options?.method === 'POST',
      );
      expect(sent).toBeDefined();
      const body = sent?.[1]?.body as { id: string; content: string };
      expect(body.content).toBe('Run tests');
      expect(body.id).toMatch(/^[0-9a-f-]{36}$/);
    });
  });
  it('stops only the running turn when a newer message is queued', async () => {
    let stopRequested = false;
    request.mockImplementation((path) => {
      if (path.endsWith('/dm'))
        return Promise.resolve({ id: 'conversation-1' });
      if (path.endsWith('/stop')) {
        stopRequested = true;
        return Promise.resolve(undefined);
      }
      if (path.endsWith('/messages')) {
        return Promise.resolve({
          messages: [],
          turns: [
            { id: 'later', status: 'queued', queueAhead: 1, errorCode: '' },
            {
              id: 'active',
              status: 'running',
              queueAhead: 0,
              errorCode: '',
              stopRequested,
            },
          ],
        });
      }
      return Promise.resolve({ budgets: [] });
    });
    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
        variant="slack"
      />,
    );
    fireEvent.click(
      await screen.findByRole('button', { name: 'Stop response' }),
    );
    expect(request).toHaveBeenCalledWith(
      '/api/workspaces/ws-1/conversations/conversation-1/turns/active/stop',
      { method: 'POST' },
    );
    expect(
      await screen.findByRole('button', { name: 'Stopping…' }),
    ).toBeDisabled();
    expect(
      request.mock.calls.filter(([, options]) => options?.method === 'POST'),
    ).toHaveLength(2);
  });
  it('leaves the stop action available after a failed request', async () => {
    request.mockImplementation((path) => {
      if (path.endsWith('/dm'))
        return Promise.resolve({ id: 'conversation-1' });
      if (path.endsWith('/stop'))
        return Promise.reject(new Error('private dependency detail'));
      if (path.endsWith('/messages')) {
        return Promise.resolve({
          messages: [],
          turns: [
            { id: 'active', status: 'running', queueAhead: 0, errorCode: '' },
          ],
        });
      }
      return Promise.resolve({ budgets: [] });
    });
    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
      />,
    );
    fireEvent.click(
      await screen.findByRole('button', { name: 'Stop response' }),
    );
    expect(
      await screen.findByText(messages.chat.stopTurnFailed),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole('button', { name: 'Stop response' }),
    ).toBeEnabled();
    expect(
      screen.queryByText('private dependency detail'),
    ).not.toBeInTheDocument();
  });
  it('does not reuse another user’s private history after switching accounts', async () => {
    const frame = (userId: string) => (
      <NextIntlClientProvider locale="en" messages={messages}>
        <QueryProvider>
          <ChatPanel
            key={userId}
            userId={userId}
            workspaceId="ws-1"
            botId="bot-1"
            name="Atlas"
            avatarSeed="atlas-seed"
          />
        </QueryProvider>
      </NextIntlClientProvider>
    );
    const view = render(frame('user-1'));
    await screen.findByText('<script>unsafe()</script>');
    request.mockImplementation(() => new Promise(() => {}));
    view.rerender(frame('user-2'));
    expect(screen.queryByText('<script>unsafe()</script>')).toBeNull();
  });
  it('prevents viewers from creating or sending a DM', () => {
    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
        canChat={false}
      />,
    );
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled();
    expect(screen.getByLabelText('Message')).toBeDisabled();
    expect(request.mock.calls.some(([path]) => path.endsWith('/dm'))).toBe(
      false,
    );
  });
  it('reports dependency failures without showing raw errors', async () => {
    request.mockRejectedValue(new Error('private dependency detail'));
    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
      />,
    );
    expect(await screen.findByText(messages.chat.error)).toBeInTheDocument();
    expect(screen.queryByText('private dependency detail')).toBeNull();
  });
  it('restricts budget editing to administrators and saves/clears 5h and weekly bot caps', async () => {
    const view = show(<BudgetPanel workspaceId="ws-1" />);
    expect(
      await screen.findByText(/Provider spend today:/),
    ).toBeInTheDocument();
    expect(screen.getByRole('progressbar')).toHaveAttribute(
      'aria-valuenow',
      '80',
    );
    expect(screen.getByText('80% used')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Save budget' })).toBeNull();
    view.unmount();

    request.mockResolvedValue({
      spendTodayMicros: 170_000,
      budgets: [
        {
          id: 'ws-month',
          period: 'month',
          limitMicros: 50_000_000,
          spentMicros: 10_000_000,
          warning: false,
          exceeded: false,
        },
        {
          id: 'bot-day',
          botId: 'bot-1',
          period: 'day',
          limitMicros: 5_000_000,
          spentMicros: 1_000_000,
          warning: false,
          exceeded: false,
        },
      ],
    });

    show(<BudgetPanel workspaceId="ws-1" botId="bot-1" canManage />);
    expect(
      await screen.findByText(
        'Workspace monthly cap: $10.00 / $50.00 (20% used)',
      ),
    ).toBeInTheDocument();
    expect(screen.getByLabelText(messages.budgets.dailyLimit)).toHaveValue(5);

    fireEvent.change(screen.getByLabelText(messages.budgets.fiveHourLimit), {
      target: { value: '2.5' },
    });
    fireEvent.change(screen.getByLabelText(messages.budgets.dailyLimit), {
      target: { value: '' },
    });
    fireEvent.change(screen.getByLabelText(messages.budgets.weeklyLimit), {
      target: { value: '15' },
    });
    fireEvent.submit(
      screen
        .getByRole('button', { name: messages.budgets.saveBotLimits })
        .closest('form')!,
    );
    await waitFor(() => {
      expect(request).toHaveBeenCalledWith(
        '/api/workspaces/ws-1/budgets',
        expect.objectContaining({
          method: 'PUT',
          body: { botId: 'bot-1', period: '5h', limitMicros: 2_500_000 },
        }),
      );
      expect(request).toHaveBeenCalledWith(
        '/api/workspaces/ws-1/budgets?botId=bot-1&period=day',
        expect.objectContaining({ method: 'DELETE' }),
      );
      expect(request).toHaveBeenCalledWith(
        '/api/workspaces/ws-1/budgets',
        expect.objectContaining({
          method: 'PUT',
          body: { botId: 'bot-1', period: 'week', limitMicros: 15_000_000 },
        }),
      );
    });
  });

  it('renders 5-hour and weekly bot caps and filters subscription usage by 5h/week', async () => {
    request.mockResolvedValue({
      spendTodayMicros: 3_050_000,
      budgets: [
        {
          id: 'b-week',
          botId: 'bot-1',
          period: 'week',
          limitMicros: 20_000_000,
          spentMicros: 16_800_000,
          warning: true,
          exceeded: false,
        },
        {
          id: 'b-5h',
          botId: 'bot-1',
          period: '5h',
          limitMicros: 2_500_000,
          spentMicros: 1_800_000,
          warning: false,
          exceeded: false,
        },
      ],
      subscriptionUsage: [
        {
          model: 'claude-opus-5-5',
          period: '5h',
          inputTokens: 1200,
          outputTokens: 300,
          cacheTokens: 400,
          internalChargeMicros: 110_000,
          unknownRequests: 0,
        },
        {
          model: 'gpt-5.2-codex',
          period: 'week',
          inputTokens: 9000,
          outputTokens: 1500,
          cacheTokens: 2000,
          internalChargeMicros: 450_000,
          unknownRequests: 0,
        },
      ],
    });
    show(<BudgetPanel workspaceId="ws-1" botId="bot-1" />);

    expect(
      await screen.findByText(messages.budgets.fiveHourCapLabel),
    ).toBeInTheDocument();
    expect(
      screen.getByText(messages.budgets.weeklyCapLabel),
    ).toBeInTheDocument();
    expect(screen.getByText('$1.80 / $2.50')).toBeInTheDocument();
    expect(screen.getByText('$16.80 / $20.00')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText(messages.budgets.usagePeriod), {
      target: { value: '5h' },
    });
    expect(screen.getByText('claude-opus-5-5')).toBeInTheDocument();
    expect(screen.queryByText('gpt-5.2-codex')).toBeNull();

    fireEvent.change(screen.getByLabelText(messages.budgets.usagePeriod), {
      target: { value: 'week' },
    });
    expect(screen.getByText('gpt-5.2-codex')).toBeInTheDocument();
    expect(screen.queryByText('claude-opus-5-5')).toBeNull();
  });

  it.each([
    {
      name: 'within budget (< 80%)',
      budgets: [
        {
          id: 'b-ok',
          period: 'day' as const,
          limitMicros: 5_000_000,
          spentMicros: 170_000,
          warning: false,
          exceeded: false,
        },
      ],
      expectedBadge: messages.budgets.withinBudget,
      expectExceededAlert: false,
    },
    {
      name: 'warning threshold (>= 80%)',
      budgets: [
        {
          id: 'b-warn',
          period: 'day' as const,
          limitMicros: 5_000_000,
          spentMicros: 4_200_000,
          warning: true,
          exceeded: false,
        },
      ],
      expectedBadge: messages.budgets.warningBadge,
      expectExceededAlert: false,
    },
    {
      name: 'exhausted (100%)',
      budgets: [
        {
          id: 'b-max',
          period: 'day' as const,
          limitMicros: 5_000_000,
          spentMicros: 5_000_000,
          warning: true,
          exceeded: true,
        },
      ],
      expectedBadge: messages.budgets.hardCapCode,
      expectExceededAlert: true,
    },
    {
      name: 'no caps configured',
      budgets: [],
      expectedBadge: messages.budgets.noLimitSet,
      expectExceededAlert: false,
    },
  ])(
    'shows accurate bot budget status badge when $name',
    async ({ budgets, expectedBadge, expectExceededAlert }) => {
      request.mockResolvedValue({
        spendTodayMicros: 170_000,
        budgets,
      });
      show(<BudgetPanel workspaceId="ws-1" botId="bot-1" canManage />);

      expect(
        (await screen.findAllByText(expectedBadge)).length,
      ).toBeGreaterThanOrEqual(1);
      if (expectExceededAlert) {
        expect(screen.getAllByText(messages.budgets.hardCapCode)).toHaveLength(
          2,
        );
        expect(
          screen.getByText(messages.budgets.hardCapTitle),
        ).toBeInTheDocument();
      } else {
        expect(
          screen.queryByText(messages.budgets.hardCapCode),
        ).not.toBeInTheDocument();
        expect(
          screen.queryByText(messages.budgets.hardCapTitle),
        ).not.toBeInTheDocument();
      }
    },
  );
});

describe('tool lines in chat', () => {
  it('shows an action sentence and the screenshot, not the sandbox path', async () => {
    const path =
      '/home/bot/.claude/projects/-home-bot/fe505481-b639-48b3-95ab-6e1db702084f/tool-results/mcp-botbox-desktop-blob-1.png';
    request.mockImplementation((apiPath: string) => {
      if (apiPath.endsWith('/dm'))
        return Promise.resolve({ id: 'conversation-1', botId: 'bot-1' });
      if (apiPath.includes('/messages'))
        return Promise.resolve({
          messages: [
            {
              id: 'call-1',
              position: 1,
              senderType: 'bot',
              kind: 'tool',
              content:
                'mcp__botbox-desktop__browser_navigate\n{"url":"https://dunkel.tech"}',
              createdAt: '2026-11-16T11:00:00Z',
            },
            {
              id: 'result-1',
              position: 2,
              senderType: 'bot',
              kind: 'tool',
              content: 'navigated',
              createdAt: '2026-11-16T11:00:01Z',
            },
            {
              id: 'shot-1',
              position: 3,
              senderType: 'bot',
              kind: 'tool',
              content: `[Image: source: ${path}]\nbrowser screenshot`,
              createdAt: '2026-11-16T11:00:02Z',
            },
            {
              id: 'empty-1',
              position: 4,
              senderType: 'bot',
              kind: 'tool',
              content: '',
              createdAt: '2026-11-16T11:00:03Z',
            },
          ],
          turns: [],
        });
      return Promise.resolve({ budgets: [], spendTodayMicros: 0 });
    });
    vi.mocked(requestBlob).mockResolvedValue(
      new Blob([Uint8Array.from([137, 80, 78, 71])], { type: 'image/png' }),
    );
    // jsdom has no createObjectURL. Replacing URL entirely would also drop the
    // constructor, and page addresses would fall back to the generic sentence.
    const urls: string[] = [];
    const RealURL = URL;
    function TestURL(input: string | URL, base?: string | URL) {
      return new RealURL(input, base);
    }
    TestURL.prototype = RealURL.prototype;
    TestURL.createObjectURL = (blob: Blob) => {
      urls.push(blob.type);
      return 'blob:shot';
    };
    TestURL.revokeObjectURL = () => undefined;
    vi.stubGlobal('URL', TestURL);
    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
      />,
    );
    const chip = await screen.findByRole('button', { name: /3 tool steps/i });
    expect(screen.queryByText('Opening https://dunkel.tech/')).toBeNull();
    expect(screen.queryByText(/mcp__botbox/)).toBeNull();
    expect(screen.queryByText(/tool-results/)).toBeNull();

    fireEvent.click(chip);
    expect(
      await screen.findByText('Opening https://dunkel.tech/'),
    ).toBeInTheDocument();
    // All steps start collapsed; expand each step to inspect parameters, output, and screenshot.
    for (const button of screen.getAllByRole('button', {
      name: 'Show step details',
    })) {
      fireEvent.click(button);
    }
    expect(screen.getByText('https://dunkel.tech')).toBeInTheDocument();
    expect(screen.getByText('navigated')).toBeInTheDocument();
    expect(screen.getByText('Browser screenshot')).toBeInTheDocument();
    expect(screen.getByText('Finished')).toBeInTheDocument();
    expect(screen.queryByText(/mcp__botbox/)).toBeNull();
    expect(screen.queryByText(/tool-results/)).toBeNull();
    expect(screen.queryByText('Tool call')).toBeNull();
    const image = await screen.findByRole('img', {
      name: 'Screenshot from the bot computer',
    });
    expect(image).toHaveAttribute('src', 'blob:shot');
    expect(urls).toEqual(['image/png']);
    expect(requestBlob).toHaveBeenCalledWith(
      '/api/workspaces/ws-1/conversations/conversation-1/messages/shot-1/tool-image',
    );
  });
});

describe('live runner messages', () => {
  it('shows separate live paragraphs before the turn ends and ignores duplicate snapshots', async () => {
    class FakeSocket {
      static current: FakeSocket;
      onmessage: ((event: MessageEvent<string>) => void) | null = null;
      close = vi.fn();
      constructor() {
        FakeSocket.current = this;
      }
      emit(data: unknown) {
        this.onmessage?.({
          data: JSON.stringify(data),
        } as MessageEvent<string>);
      }
    }
    vi.stubGlobal('WebSocket', FakeSocket);
    vi.mocked(getAccessToken).mockReturnValue('fixture-token');
    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
      />,
    );
    await waitFor(() =>
      expect(FakeSocket.current?.onmessage).toBeTypeOf('function'),
    );
    act(() => {
      FakeSocket.current.emit({ Kind: 'text_delta', Text: 'Checking ' });
    });
    expect(screen.getByText('Checking')).toBeInTheDocument();

    act(() => {
      FakeSocket.current.emit({ Kind: 'text_delta', Text: 'the baseline.' });
      FakeSocket.current.emit({
        Kind: 'tool_call',
        Text: 'internal tool input',
      });
      FakeSocket.current.emit({
        Kind: 'message',
        Text: 'Checking the baseline.',
      });
      FakeSocket.current.emit({
        Kind: 'tool_result',
        Text: 'internal tool output',
      });
      FakeSocket.current.emit({ Kind: 'status', Status: 'thinking' });
      FakeSocket.current.emit({
        Kind: 'text_delta',
        Text: 'Applying changes.',
      });
      FakeSocket.current.emit({ Kind: 'message', Text: 'Applying changes.' });
      FakeSocket.current.emit({ Kind: 'message', Text: 'All checks passed.' });
      FakeSocket.current.emit({
        Kind: 'text_delta',
        Text: 'A separate thread',
        ThreadRootID: 'thread-1',
      });
    });
    for (const paragraph of [
      'Checking the baseline.',
      'Applying changes.',
      'All checks passed.',
    ]) {
      expect(
        screen.getByText(paragraph, { selector: 'p' }),
      ).toBeInTheDocument();
    }
    expect(screen.queryByText(/internal tool/)).toBeNull();
    expect(screen.queryByText('A separate thread')).toBeNull();

    act(() => FakeSocket.current.emit({ Kind: 'status', Status: 'idle' }));
    expect(screen.queryByText('All checks passed.')).toBeNull();
  });
});

describe('turn failure recovery', () => {
  it.each([
    ['secret_request.gitlab_not_registered', 'Workspace settings'],
    ['secret_request.gitlab_not_assigned', 'Bot settings'],
    ['secret_request.gitea_not_registered', 'Workspace settings'],
    ['secret_request.gitea_not_assigned', 'Bot settings'],
    ['secret_request.host_not_allowed', 'network settings'],
    ['secret_request.invalid_input', 'invalid adapter'],
    ['secret_request.rate_limited', 'request limit'],
    ['secret_request.policy_unavailable', 'policy is unavailable'],
    ['secret_request.unsupported_capability', 'authentication broker'],
    ['engine.cli_unavailable', 'isolated Docker computer'],
    ['engine.computer_not_running', 'Start the bot computer'],
    ['engine.computer_restart_required', 'replace its simulated computer'],
    ['engine.sandbox_outdated', 'does not support the effort'],
    ['engine.proxy_unavailable', 'egress proxy'],
    ['engine.credentials_missing', 'provider credential'],
    ['engine.agy_login_required', 'Sign in to Antigravity'],
    ['engine.provider_failed', 'The model provider could not complete'],
    [
      'engine.stream_format_invalid',
      "bot.Box could not read the bot's response",
    ],
    ['engine.output_limit_exceeded', 'more output than one turn allows'],
    ['fixture-private-key', 'could not finish this turn'],
    ['__proto__', 'could not finish this turn'],
  ])('shows a safe recovery hint for %s', async (code, expected) => {
    request.mockImplementation((path: string) => {
      if (path.endsWith('/dm'))
        return Promise.resolve({ id: 'conv', botId: 'bot' });
      if (path.includes('/messages'))
        return Promise.resolve({
          messages: [],
          turns: [
            { id: 'turn', status: 'failed', queueAhead: 0, errorCode: code },
          ],
        });
      return Promise.resolve({ budgets: [], spendTodayMicros: 0 });
    });
    show(
      <ChatPanel
        workspaceId="ws"
        userId="user"
        botId="bot"
        name="Atlas"
        avatarSeed="atlas-seed"
      />,
    );
    expect(await screen.findByRole('alert')).toHaveTextContent(expected);
    expect(screen.queryByText('fixture-private-key')).not.toBeInTheDocument();
  });
});

describe('chat scroll behavior', () => {
  it('scrolls to the newest message, pauses auto-scroll while reading older messages, and preserves position on loadOlder', async () => {
    class FakeSocket {
      static current: FakeSocket;
      onmessage: ((event: MessageEvent<string>) => void) | null = null;
      close = vi.fn();
      constructor() {
        FakeSocket.current = this;
      }
      emit(data: unknown) {
        this.onmessage?.({
          data: JSON.stringify(data),
        } as MessageEvent<string>);
      }
    }
    vi.stubGlobal('WebSocket', FakeSocket);
    vi.mocked(getAccessToken).mockReturnValue('fixture-token');

    const initialMessages = Array.from({ length: 50 }, (_, index) => ({
      id: `msg-${index + 1}`,
      position: index + 51,
      senderType: 'bot',
      kind: 'text',
      content: `Message ${index + 51}`,
      createdAt: '2026-11-15T10:00:00Z',
    }));
    const olderMessages = [
      {
        id: 'msg-older-1',
        position: 50,
        senderType: 'user',
        kind: 'text',
        content: 'Older message 50',
        createdAt: '2026-11-15T09:59:00Z',
      },
    ];

    request.mockImplementation(
      (path: string, options?: { method?: string }) => {
        if (path.endsWith('/dm')) {
          return Promise.resolve({ id: 'conversation-1', botId: 'bot-1' });
        }
        if (path.includes('/messages?before=')) {
          return Promise.resolve({ messages: olderMessages, turns: [] });
        }
        if (path.includes('/messages') && options?.method === 'POST') {
          return Promise.resolve({ id: 'msg-sent' });
        }
        if (path.includes('/messages')) {
          return Promise.resolve({ messages: initialMessages, turns: [] });
        }
        return Promise.resolve({ spendTodayMicros: 0, budgets: [] });
      },
    );

    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
      />,
    );

    const log = screen.getByRole('log', { name: messages.chat.history });
    let currentScrollHeight = 1200;
    Object.defineProperty(log, 'scrollHeight', {
      configurable: true,
      get: () =>
        log.textContent?.includes('Older message 50')
          ? 2300
          : currentScrollHeight,
    });
    Object.defineProperty(log, 'clientHeight', {
      configurable: true,
      get: () => 400,
    });

    await screen.findByText('Message 100');
    await waitFor(() =>
      expect(FakeSocket.current?.onmessage).toBeTypeOf('function'),
    );
    expect(log.scrollTop).toBe(1200);

    // Streaming delta while pinned at the bottom keeps scrolling down.
    currentScrollHeight = 1350;
    act(() => {
      FakeSocket.current.emit({ Kind: 'text_delta', Text: 'Streaming' });
    });
    expect(log.scrollTop).toBe(1350);

    // Negative path: scrolling up to read older messages disables auto-scroll.
    log.scrollTop = 200;
    fireEvent.scroll(log);
    currentScrollHeight = 1500;
    act(() => {
      FakeSocket.current.emit({ Kind: 'text_delta', Text: ' more text' });
    });
    expect(log.scrollTop).toBe(200);

    // Sending a message re-pins the view to the bottom.
    fireEvent.change(screen.getByLabelText(messages.chat.message), {
      target: { value: 'Follow up' },
    });
    fireEvent.submit(
      screen.getByRole('button', { name: messages.chat.send }).closest('form')!,
    );
    await waitFor(() => expect(log.scrollTop).toBe(1500));

    // Loading older messages preserves the reader's position without jumping to bottom.
    log.scrollTop = 100;
    fireEvent.scroll(log);
    fireEvent.click(screen.getByRole('button', { name: messages.chat.older }));
    expect(await screen.findByText('Older message 50')).toBeInTheDocument();
    expect(log.scrollTop).toBe(900);
  });

  it('contains absolutely positioned sr-only labels inside the scrollable chat log and user message articles', async () => {
    request.mockImplementation((path: string) => {
      if (path.endsWith('/dm')) {
        return Promise.resolve({ id: 'conversation-1', botId: 'bot-1' });
      }
      if (path.includes('/messages')) {
        return Promise.resolve({
          messages: [
            {
              id: 'msg-user-1',
              position: 1,
              senderType: 'user',
              kind: 'text',
              content: 'Hello bot',
              createdAt: '2026-11-15T10:00:00Z',
            },
          ],
          turns: [],
        });
      }
      return Promise.resolve({ spendTodayMicros: 0, budgets: [] });
    });

    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
        variant="session"
      />,
    );

    expect(await screen.findByText('Hello bot')).toBeInTheDocument();
    const log = screen.getByRole('log', { name: messages.chat.history });
    expect(log).toHaveClass('relative', 'overflow-y-auto');

    const srLabel = screen.getByText(messages.chat.you);
    expect(srLabel).toHaveClass('sr-only');
    const article = srLabel.closest('article');
    expect(article).not.toBeNull();
    expect(article).toHaveClass('relative');
  });

  it('renders day dividers across multiple days in session and slack modes and shows full date tooltips on timestamp hover', async () => {
    const oldIso = new Date(2026, 9, 10, 14, 20, 0).toISOString();
    const yesterday = new Date();
    yesterday.setDate(yesterday.getDate() - 1);
    yesterday.setHours(16, 5, 0, 0);
    const yesterdayIso = yesterday.toISOString();
    const today = new Date();
    today.setHours(9, 30, 0, 0);
    const todayIso = today.toISOString();

    request.mockImplementation((path: string) => {
      if (path.endsWith('/dm')) {
        return Promise.resolve({ id: 'conversation-1', botId: 'bot-1' });
      }
      if (path.includes('/messages')) {
        return Promise.resolve({
          messages: [
            {
              id: 'm-1',
              position: 1,
              senderType: 'user',
              kind: 'text',
              content: 'First day message',
              createdAt: oldIso,
            },
            {
              id: 'm-2',
              position: 2,
              senderType: 'bot',
              kind: 'text',
              content: 'Yesterday reply',
              createdAt: yesterdayIso,
            },
            {
              id: 'm-3',
              position: 3,
              senderType: 'user',
              kind: 'text',
              content: 'Today question',
              createdAt: todayIso,
            },
          ],
          turns: [],
          hasMore: false,
        });
      }
      return Promise.resolve({ spendTodayMicros: 0, budgets: [] });
    });

    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
        variant="session"
      />,
    );

    expect(await screen.findByText('First day message')).toBeInTheDocument();
    const expectedOldDay = formatDayDividerLabel(oldIso, 'en', {
      today: messages.chat.todayDivider,
      yesterday: messages.chat.yesterdayDivider,
    });
    const separators = screen.getAllByRole('separator');
    expect(separators).toHaveLength(3);
    expect(separators[0]).toHaveTextContent(expectedOldDay);
    expect(separators[1]).toHaveTextContent(messages.chat.yesterdayDivider);
    expect(separators[2]).toHaveTextContent(messages.chat.todayDivider);

    // Hovering over the timestamp on a user bubble shows exact date + time tooltip.
    const timeLabel = formatTimeLabel(oldIso, 'en');
    const fullLabel = formatFullDateTime(oldIso, 'en');
    const timeEl = screen.getByText(timeLabel);
    fireEvent.mouseEnter(timeEl);
    expect(screen.getByRole('tooltip')).toHaveTextContent(fullLabel);
  });

  it('hides Load older messages when hasMore is false, auto-loads at scrollTop=0, skips tool-only pages, keeps sliding history, and surfaces errors', async () => {
    const toolOnlyPage = Array.from({ length: 50 }, (_, index) => ({
      id: `tool-${index + 1}`,
      position: index + 51,
      senderType: 'bot',
      senderBotId: 'bot-1',
      kind: 'tool',
      content: 'click\n{"x":1,"y":2}',
      tool: { phase: 'call', turnId: 'turn-old', toolCallId: `tc-${index}` },
      createdAt: '2026-11-14T10:00:00Z',
    }));
    const earliestVisible = [
      {
        id: 'msg-earliest',
        position: 50,
        senderType: 'user',
        kind: 'text',
        content: 'Earliest user message',
        createdAt: '2026-11-14T09:50:00Z',
      },
    ];
    let latestWindow = Array.from({ length: 50 }, (_, index) => ({
      id: `msg-${index + 101}`,
      position: index + 101,
      senderType: 'bot',
      kind: 'text',
      content: `Latest message ${index + 101}`,
      createdAt: '2026-11-15T10:00:00Z',
    }));

    let failNextOlder = false;
    request.mockImplementation((path: string) => {
      if (path.endsWith('/dm')) {
        return Promise.resolve({ id: 'conversation-1', botId: 'bot-1' });
      }
      if (path.includes('/messages?before=101')) {
        if (failNextOlder) {
          return Promise.reject(new Error('network down'));
        }
        return Promise.resolve({
          messages: toolOnlyPage,
          turns: [],
          hasMore: true,
        });
      }
      if (path.includes('/messages?before=51')) {
        return Promise.resolve({
          messages: earliestVisible,
          turns: [],
          hasMore: false,
        });
      }
      if (path.includes('/messages')) {
        return Promise.resolve({
          messages: latestWindow,
          turns: [],
          hasMore: true,
        });
      }
      return Promise.resolve({ spendTodayMicros: 0, budgets: [] });
    });

    class FakeSocket {
      static current: FakeSocket;
      onmessage: ((event: MessageEvent<string>) => void) | null = null;
      close = vi.fn();
      constructor() {
        FakeSocket.current = this;
      }
      emit(data: unknown) {
        this.onmessage?.({
          data: JSON.stringify(data),
        } as MessageEvent<string>);
      }
    }
    vi.stubGlobal('WebSocket', FakeSocket);
    vi.mocked(getAccessToken).mockReturnValue('fixture-token');

    failNextOlder = true;
    show(
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas-seed"
      />,
    );

    const log = screen.getByRole('log', { name: messages.chat.history });
    let scrollH = 1200;
    Object.defineProperty(log, 'scrollHeight', {
      configurable: true,
      get: () =>
        log.textContent?.includes('Earliest user message') ? 1900 : scrollH,
    });
    Object.defineProperty(log, 'clientHeight', {
      configurable: true,
      get: () => 400,
    });

    expect(await screen.findByText('Latest message 150')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: messages.chat.older }),
    ).toBeInTheDocument();

    // Negative path: error while loading older shows error alert without losing loaded messages.
    fireEvent.click(screen.getByRole('button', { name: messages.chat.older }));
    expect(await screen.findByText(messages.chat.error)).toBeInTheDocument();
    expect(screen.getByText('Latest message 150')).toBeInTheDocument();

    // Scrolling to the very top triggers auto-load and skips the tool-only page to reveal Earliest user message.
    failNextOlder = false;
    log.scrollTop = 0;
    fireEvent.scroll(log);

    expect(
      await screen.findByText('Earliest user message'),
    ).toBeInTheDocument();
    // Scroll position preserved relative to newly prepended content (0 + (1900 - 1200) = 700).
    expect(log.scrollTop).toBe(700);
    // Button disappears once the beginning of the conversation is reached (hasMore: false).
    expect(
      screen.queryByRole('button', { name: messages.chat.older }),
    ).not.toBeInTheDocument();

    // Sliding window update on new message must NOT drop message 101 that slid out of the newest 50 window.
    latestWindow = [
      ...latestWindow.slice(1),
      {
        id: 'msg-151',
        position: 151,
        senderType: 'bot',
        kind: 'text',
        content: 'Latest message 151',
        createdAt: '2026-11-15T10:05:00Z',
      },
    ];
    scrollH = 1950;
    act(() => {
      FakeSocket.current.emit({ conversationId: 'conversation-1' });
    });
    expect(await screen.findByText('Latest message 151')).toBeInTheDocument();
    expect(screen.getByText('Latest message 101')).toBeInTheDocument();
  });
});
