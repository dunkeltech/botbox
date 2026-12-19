// SPDX-License-Identifier: AGPL-3.0-only

import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const rfbInstances = vi.hoisted(
  () =>
    [] as Array<{
      viewOnly: boolean;
      scaleViewport: boolean;
      disconnect: ReturnType<typeof vi.fn>;
      addEventListener: ReturnType<typeof vi.fn>;
      emit: (event: string) => void;
    }>,
);

vi.mock('@novnc/novnc', () => ({
  default: class FakeRFB {
    viewOnly = false;
    scaleViewport = false;
    private listeners: Record<string, Array<() => void>> = {};
    disconnect = vi.fn();
    addEventListener = vi.fn((type: string, cb: () => void) => {
      this.listeners[type] ??= [];
      this.listeners[type].push(cb);
    });
    emit = (type: string) => {
      for (const cb of this.listeners[type] ?? []) {
        cb();
      }
    };
    constructor() {
      rfbInstances.push(this);
      queueMicrotask(() => {
        this.emit('connect');
      });
    }
  },
}));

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

import { QueryProvider } from '@/components/providers/QueryProvider';
import { BotWorkspaceView } from '@/components/workspace/BotWorkspaceView';
import { AuthProvider } from '@/context/AuthContext';
import { setAccessToken } from '@/lib/api-client';
import type {
  AuthSessionResponse,
  Bot,
  DesktopAction,
  EnvironmentStateResponse,
  StreamTicketResponse,
  WorkspaceRole,
  WorkspaceSummary,
} from '@/types/api';
import type { components } from '@/types/openapi.gen';
import enMessages from '../../../../messages/en.json';

type BotChat = components['schemas']['BotChat'];

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeWorkspace(role: WorkspaceRole = 'owner'): WorkspaceSummary {
  return {
    id: 'ws-1',
    name: 'dunkel.Tech',
    slug: 'dunkel-tech',
    defaultDriver: 'docker',
    defaultLocale: 'en',
    role,
    createdAt: '2026-11-14T12:00:00Z',
  };
}

function makeSession(role: WorkspaceRole = 'owner'): AuthSessionResponse {
  const ws = makeWorkspace(role);
  return {
    user: {
      id: 'user-1',
      email: 'jan@dunkel.tech',
      displayName: 'Jan Gehring',
      locale: 'en',
      createdAt: '2026-11-14T12:00:00Z',
    },
    workspaces: [ws],
    activeWorkspace: ws,
    accessToken: 'jwt-workspace-test',
  };
}

function makeBot(): Bot {
  return {
    id: 'bot-1',
    workspaceId: 'ws-1',
    ownerUserId: 'user-1',
    name: 'Atlas',
    description: 'Verifies release pipelines on a Linux desktop.',
    avatarSeed: 'atlas-005a',
    llmMode: 'cli',
    llmProvider: 'anthropic',
    llmModel: 'claude-sonnet-4-20250514',
    driverType: 'docker',
    replyLanguage: 'en',
    turnTimeoutMinutes: 10,
    status: 'action',
    mood: 'action',
    createdAt: '2026-11-14T12:00:00Z',
    updatedAt: '2026-11-14T12:00:00Z',
  };
}

function makeEnv(
  overrides: Partial<EnvironmentStateResponse> = {},
): EnvironmentStateResponse {
  return {
    botId: 'bot-1',
    workspaceId: 'ws-1',
    driver: 'docker',
    envId: 'env-1',
    status: 'running',
    image: 'botbox/sandbox:dev',
    cpuMillis: 2000,
    memoryMiB: 4096,
    volumeRef: 'vol-atlas',
    controlHolder: null,
    controlNote: '',
    watchers: [
      {
        userId: 'user-1',
        displayName: 'Jan Gehring',
      },
    ],
    stats: {
      cpuPercent: 24,
      memoryUsedMiB: 1024,
      memoryLimitMiB: 4096,
      volumeUsedMiB: 512,
      volumeLimitMiB: 10240,
    },
    startedAt: '2026-11-18T12:00:00Z',
    updatedAt: '2026-11-18T12:01:00Z',
    ...overrides,
  };
}

function makeAction(
  id: string,
  overrides: Partial<DesktopAction> = {},
): DesktopAction {
  return {
    id,
    botId: 'bot-1',
    kind: 'left_click',
    result: 'ok',
    errorCode: '',
    hasScreenshot: false,
    hasCoord: false,
    createdAt: '2026-11-18T12:05:00Z',
    ...overrides,
  };
}

const objectUrlDescriptors = {
  createObjectURL: Object.getOwnPropertyDescriptor(URL, 'createObjectURL'),
  revokeObjectURL: Object.getOwnPropertyDescriptor(URL, 'revokeObjectURL'),
};

function restoreObjectUrls() {
  for (const [key, descriptor] of Object.entries(objectUrlDescriptors)) {
    if (descriptor) {
      Object.defineProperty(URL, key, descriptor);
    } else {
      Reflect.deleteProperty(URL, key);
    }
  }
}

function stubObjectUrls() {
  const create = vi.fn(() => 'blob:atlas-preview');
  const revoke = vi.fn();
  URL.createObjectURL = create;
  URL.revokeObjectURL = revoke;
  return { create, revoke };
}

function callsTo(fetchMock: ReturnType<typeof vi.fn>, match: string) {
  return fetchMock.mock.calls.filter(([url]) => String(url).includes(match));
}

async function openChatView() {
  const views = await screen.findByRole('group', { name: 'Workspace view' });
  fireEvent.click(within(views).getByRole('button', { name: 'Chat' }));
  return views;
}

function renderWorkspace() {
  return render(
    <NextIntlClientProvider locale="en" messages={enMessages}>
      <QueryProvider>
        <AuthProvider>
          <BotWorkspaceView />
        </AuthProvider>
      </QueryProvider>
    </NextIntlClientProvider>,
  );
}

function stubWorkspaceFetch(options?: {
  role?: WorkspaceRole;
  bot?: Partial<Bot>;
  env?: EnvironmentStateResponse;
  holdBotFetch?: Promise<Response>;
  botStatus?: number;
  desktopActions?: DesktopAction[];
  desktopActionsStatus?: number;
  screenshotStatus?: number;
  chatCreateStatus?: number;
  defaultChatMessages?: unknown[];
}) {
  const role = options?.role ?? 'owner';
  const session = makeSession(role);
  const bot = { ...makeBot(), ...options?.bot };
  let env = options?.env ?? makeEnv();
  const chats: BotChat[] =
    role === 'viewer'
      ? []
      : [
          {
            id: 'conv-1',
            botId: bot.id,
            name: '',
            instructions: '',
            isDefault: true,
            createdAt: '2026-11-18T12:00:00Z',
          },
        ];

  const fetchMock = vi.fn(
    (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      const method = (init?.method ?? 'GET').toUpperCase();

      if (url === '/api/setup/status') {
        return Promise.resolve(
          jsonResponse(
            { error: { code: 'setup.already_completed', message: 'done' } },
            404,
          ),
        );
      }
      if (url === '/api/auth/refresh') {
        return Promise.resolve(jsonResponse(session, 200));
      }
      if (url === '/api/workspaces/ws-1/bots/bot-1' && method === 'GET') {
        if (options?.holdBotFetch) {
          return options.holdBotFetch;
        }
        if (options?.botStatus === 404) {
          return Promise.resolve(
            jsonResponse(
              { error: { code: 'bot.not_found', message: 'not found' } },
              404,
            ),
          );
        }
        return Promise.resolve(jsonResponse(bot, 200));
      }
      if (
        url === '/api/workspaces/ws-1/bots/bot-1/environment' &&
        method === 'GET'
      ) {
        return Promise.resolve(jsonResponse(env, 200));
      }
      if (
        url === '/api/workspaces/ws-1/bots/bot-1/secrets' &&
        method === 'GET'
      ) {
        return Promise.resolve(jsonResponse({ secrets: [] }, 200));
      }
      if (
        url === '/api/workspaces/ws-1/bots/bot-1/runtime' &&
        method === 'GET'
      ) {
        return Promise.resolve(jsonResponse({ paused: false }, 200));
      }
      if (
        url === '/api/workspaces/ws-1/bots/bot-1/vnc-ticket' &&
        method === 'POST'
      ) {
        const ticket: StreamTicketResponse = {
          ticket: env.controlHolder ? 'ticket.ctrl' : 'ticket.view',
          wsPath: '/ws/bots/ws-1/bot-1/vnc',
          canControl: Boolean(env.controlHolder),
          expiresAt: '2026-11-18T17:00:00Z',
        };
        return Promise.resolve(jsonResponse(ticket, 200));
      }
      if (
        url === '/api/workspaces/ws-1/bots/bot-1/control/take' &&
        method === 'POST'
      ) {
        env = makeEnv({
          controlHolder: {
            userId: session.user.id,
            displayName: session.user.displayName,
            email: session.user.email,
          },
        });
        return Promise.resolve(jsonResponse(env, 200));
      }
      if (
        url === '/api/workspaces/ws-1/bots/bot-1/control/release' &&
        method === 'POST'
      ) {
        const body =
          typeof init?.body === 'string'
            ? (JSON.parse(init.body) as { note?: string })
            : {};
        env = makeEnv({
          controlHolder: null,
          controlNote: body.note ?? '',
        });
        return Promise.resolve(jsonResponse(env, 200));
      }
      if (
        url === '/api/workspaces/ws-1/bots/bot-1/environment/stop' &&
        method === 'POST'
      ) {
        env = makeEnv({ status: 'stopped', envId: '' });
        return Promise.resolve(jsonResponse(env, 200));
      }
      const chatsPath = '/api/workspaces/ws-1/bots/bot-1/chats';
      if (url === chatsPath && method === 'GET') {
        return Promise.resolve(jsonResponse(chats));
      }
      if (url === chatsPath && method === 'POST') {
        if (options?.chatCreateStatus) {
          return Promise.resolve(
            jsonResponse(
              { error: { code: 'chat.unavailable' } },
              options.chatCreateStatus,
            ),
          );
        }
        const body = JSON.parse(
          typeof init?.body === 'string' ? init.body : '{}',
        ) as {
          name: string;
          instructions: string;
        };
        const chat = {
          ...body,
          id: 'conv-2',
          botId: bot.id,
          isDefault: false,
          createdAt: '2026-11-18T13:00:00Z',
        };
        chats.push(chat);
        return Promise.resolve(jsonResponse(chat, 201));
      }
      if (url === chatsPath + '/conv-2' && method === 'PATCH') {
        const body = JSON.parse(
          typeof init?.body === 'string' ? init.body : '{}',
        ) as {
          name?: string;
          instructions?: string;
        };
        chats[1] = { ...chats[1]!, ...body };
        return Promise.resolve(jsonResponse(chats[1]));
      }
      if (
        url === '/api/workspaces/ws-1/conversations/conv-2/messages' &&
        method === 'GET'
      ) {
        return Promise.resolve(jsonResponse({ messages: [], turns: [] }));
      }
      if (url === '/api/workspaces/ws-1/bots/bot-1/dm' && method === 'POST') {
        return Promise.resolve(
          jsonResponse(
            {
              id: 'conv-1',
              workspaceId: 'ws-1',
              kind: 'dm',
              title: 'Atlas',
              botIds: ['bot-1'],
              createdAt: '2026-11-18T12:00:00Z',
            },
            200,
          ),
        );
      }
      if (
        url === '/api/workspaces/ws-1/conversations/conv-1/messages' &&
        method === 'GET'
      ) {
        return Promise.resolve(
          jsonResponse(
            { messages: options?.defaultChatMessages ?? [], turns: [] },
            200,
          ),
        );
      }
      if (
        url === '/api/workspaces/ws-1/bots/bot-1/desktop-actions' &&
        method === 'GET'
      ) {
        if (options?.desktopActionsStatus) {
          return Promise.resolve(
            jsonResponse(
              { error: { code: 'internal', message: 'boom' } },
              options.desktopActionsStatus,
            ),
          );
        }
        return Promise.resolve(
          jsonResponse(
            {
              actions: options?.desktopActions ?? [],
              screenshotRetentionDays: 7,
            },
            200,
          ),
        );
      }
      if (
        url.startsWith('/api/workspaces/ws-1/bots/bot-1/desktop-actions/') &&
        url.endsWith('/screenshot')
      ) {
        const status = options?.screenshotStatus ?? 200;
        if (status !== 200) {
          return Promise.resolve(
            jsonResponse(
              { error: { code: 'screenshot.expired', message: 'gone' } },
              status,
            ),
          );
        }
        return Promise.resolve(
          new Response(new Blob(['png-bytes'], { type: 'image/png' }), {
            status: 200,
            headers: { 'Content-Type': 'image/png' },
          }),
        );
      }
      if (url === '/api/workspaces/ws-1/budgets' && method === 'GET') {
        return Promise.resolve(jsonResponse({ budgets: [] }, 200));
      }
      return Promise.resolve(jsonResponse({}, 404));
    },
  );

  vi.stubGlobal('fetch', fetchMock);
  return fetchMock;
}

describe('BotWorkspaceView redesign, loading skeleton, and desktop fullscreen', () => {
  beforeEach(() => {
    rfbInstances.length = 0;
    setAccessToken('jwt-workspace-test');
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    document.body.style.overflow = '';
    restoreObjectUrls();
  });

  it('renders the structural skeleton and branded hexagon loader while bot data is loading, then transitions cleanly on 404', async () => {
    let resolveBot!: (response: Response) => void;
    const pendingBot = new Promise<Response>((resolve) => {
      resolveBot = resolve;
    });
    stubWorkspaceFetch({ holdBotFetch: pendingBot });

    renderWorkspace();

    const loadingRegion = await screen.findByLabelText(
      enMessages.workspace.loading.regionLabel,
    );
    expect(loadingRegion).toHaveAttribute('aria-busy', 'true');
    expect(screen.getByRole('status')).toHaveTextContent(
      enMessages.workspace.loadingBot,
    );
    expect(
      screen.getByText(enMessages.workspace.loading.subtitle),
    ).toBeInTheDocument();

    act(() => {
      resolveBot(
        jsonResponse(
          { error: { code: 'bot.not_found', message: 'not found' } },
          404,
        ),
      );
    });

    expect(
      await screen.findByText(enMessages.errors.botNotFound),
    ).toBeInTheDocument();
    expect(
      screen.queryByLabelText(enMessages.workspace.loading.regionLabel),
    ).not.toBeInTheDocument();
  });

  it('defaults to Split and keeps the same chat and draft when the desktop is hidden', async () => {
    const fetchMock = stubWorkspaceFetch();

    renderWorkspace();

    const views = await screen.findByRole('group', { name: 'Workspace view' });
    const computer = within(views).getByRole('button', { name: 'Split' });
    const chat = within(views).getByRole('button', { name: 'Chat' });
    expect(computer).toHaveAttribute('aria-pressed', 'true');
    expect(chat).toHaveAttribute('aria-pressed', 'false');

    await waitFor(() => expect(rfbInstances).toHaveLength(1));
    expect(screen.getByTestId('vnc-stage')).toBeInTheDocument();

    const composer = screen.getByRole('textbox', {
      name: enMessages.chat.message,
    });
    const history = screen.getByRole('log', { name: enMessages.chat.history });
    fireEvent.change(composer, { target: { value: 'Draft for Atlas' } });
    fireEvent.click(chat);

    expect(chat).toHaveAttribute('aria-pressed', 'true');
    expect(computer).toHaveAttribute('aria-pressed', 'false');
    expect(screen.queryByTestId('vnc-stage')).not.toBeInTheDocument();
    expect(
      screen.queryByRole('region', { name: 'Atlas computer' }),
    ).not.toBeInTheDocument();
    // Only the activity strip meters remain; the docked computer bar is gone.
    const strip = screen.getByRole('complementary', {
      name: 'Atlas computer activity',
    });
    expect(screen.getAllByRole('progressbar')).toEqual(
      within(strip).getAllByRole('progressbar'),
    );
    expect(rfbInstances[0]?.disconnect).toHaveBeenCalledTimes(1);
    expect(screen.getByRole('log', { name: enMessages.chat.history })).toBe(
      history,
    );
    expect(screen.getByRole('textbox', { name: enMessages.chat.message })).toBe(
      composer,
    );
    expect(composer).toHaveValue('Draft for Atlas');

    fireEvent.click(computer);

    await waitFor(() => expect(rfbInstances).toHaveLength(2));
    expect(computer).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('vnc-stage')).toBeInTheDocument();
    expect(composer).toHaveValue('Draft for Atlas');
    expect(
      fetchMock.mock.calls.filter(
        ([url]) => url === '/api/workspaces/ws-1/bots/bot-1/dm',
      ),
    ).toHaveLength(1);
  });

  it('creates a second chat and restores the correct transcript, context, and draft when switching', async () => {
    const fetchMock = stubWorkspaceFetch({
      defaultChatMessages: [
        {
          id: 'message-release',
          position: 1,
          senderType: 'user',
          kind: 'text',
          content: 'Draft customer-facing release notes',
          createdAt: '2026-11-18T12:00:00Z',
        },
      ],
    });
    renderWorkspace();

    expect(
      await screen.findByText('Draft customer-facing release notes'),
    ).toBeInTheDocument();
    const composer = () =>
      screen.getByRole('textbox', { name: enMessages.chat.message });
    fireEvent.change(composer(), {
      target: { value: 'Release notes follow-up' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'New chat' }));
    const dialog = within(
      screen.getByRole('dialog', { name: 'New chat with Atlas' }),
    );
    fireEvent.change(dialog.getByLabelText('Chat name (optional)'), {
      target: { value: 'Export QA' },
    });
    fireEvent.change(dialog.getByLabelText('Chat instructions (optional)'), {
      target: { value: 'Focus on edge cases' },
    });
    fireEvent.click(dialog.getByRole('button', { name: 'Create chat' }));

    expect(
      await screen.findByRole('heading', { name: 'Export QA' }),
    ).toBeInTheDocument();
    expect(
      await screen.findByText('Send the first message to start this chat.'),
    ).toBeInTheDocument();
    expect(
      screen.queryByText('Draft customer-facing release notes'),
    ).not.toBeInTheDocument();
    expect(composer()).toHaveValue('');
    fireEvent.change(composer(), { target: { value: 'QA draft' } });
    fireEvent.click(screen.getByRole('button', { name: 'Context' }));
    expect(screen.getByText('Focus on edge cases')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
    const edit = within(
      screen.getByRole('dialog', { name: 'Edit chat instructions' }),
    );
    fireEvent.change(edit.getByLabelText('Chat instructions (optional)'), {
      target: { value: 'Include expected results' },
    });
    fireEvent.click(edit.getByRole('button', { name: 'Save changes' }));
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument(),
    );
    expect(screen.getByText('Include expected results')).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/workspaces/ws-1/bots/bot-1/chats/conv-2',
      expect.objectContaining({
        method: 'PATCH',
        body: JSON.stringify({ instructions: 'Include expected results' }),
      }),
    );

    const chats = screen.getByRole('combobox', { name: 'Chats' });
    fireEvent.change(chats, { target: { value: 'conv-1' } });
    expect(
      await screen.findByText('Draft customer-facing release notes'),
    ).toBeInTheDocument();
    expect(composer()).toHaveValue('Release notes follow-up');
    expect(
      screen.queryByText('Include expected results'),
    ).not.toBeInTheDocument();

    fireEvent.change(chats, { target: { value: 'conv-2' } });
    expect(
      await screen.findByText('Include expected results'),
    ).toBeInTheDocument();
    expect(composer()).toHaveValue('QA draft');
    expect(
      screen.queryByText('Draft customer-facing release notes'),
    ).not.toBeInTheDocument();
  });

  it('preserves the form and existing chat if creation fails', async () => {
    stubWorkspaceFetch({ chatCreateStatus: 503 });
    renderWorkspace();

    expect(
      await screen.findByRole('heading', { name: 'Default chat' }),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'New chat' }));
    const dialog = within(
      screen.getByRole('dialog', { name: 'New chat with Atlas' }),
    );
    const input = dialog.getByLabelText('Chat instructions (optional)');
    fireEvent.change(input, { target: { value: 'Preserve this context' } });
    fireEvent.click(dialog.getByRole('button', { name: 'Create chat' }));

    expect(await dialog.findByRole('alert')).toBeInTheDocument();
    expect(input).toHaveValue('Preserve this context');
    expect(
      screen.getByRole('heading', { name: 'Default chat' }),
    ).toBeInTheDocument();
  });

  it('fits both views to the window instead of fixed heights and widths', async () => {
    stubWorkspaceFetch();
    renderWorkspace();
    await waitFor(() => expect(rfbInstances).toHaveLength(1));

    // Split: the desktop keeps 16:10 inside the free height of its column.
    const stageBox = screen.getByTestId('vnc-stage').parentElement;
    expect(stageBox).toHaveClass('mx-auto', 'lg:max-w-[calc(100cqh*1.6)]');
    expect(
      stageBox?.closest('.lg\\:\\[container-type\\:size\\]'),
    ).not.toBeNull();
    const history = screen.getByRole('log', { name: enMessages.chat.history });
    expect(history).not.toHaveClass('max-h-[480px]');

    // Chat: the transcript uses the card's full width and the panels stretch.
    await openChatView();
    expect(history.closest('.max-w-\\[760px\\]')).toBeNull();
    expect(history).not.toHaveClass('max-h-[480px]');
    const strip = screen.getByRole('complementary', {
      name: 'Atlas computer activity',
    });
    expect(strip).toHaveClass('min-h-0');
    expect(strip.className).not.toMatch(/h-\[clamp/);
  });

  it('keeps a viewer read-only in the Chat view even when the sandbox is stopped', async () => {
    const fetchMock = stubWorkspaceFetch({
      role: 'viewer',
      env: makeEnv({ status: 'stopped', envId: '' }),
    });

    renderWorkspace();

    const views = await screen.findByRole('group', { name: 'Workspace view' });
    fireEvent.click(within(views).getByRole('button', { name: 'Chat' }));

    expect(
      screen.getByRole('textbox', { name: enMessages.chat.message }),
    ).toBeDisabled();
    expect(
      screen.queryByRole('region', { name: 'Atlas computer' }),
    ).not.toBeInTheDocument();
    const strip = screen.getByRole('complementary', {
      name: 'Atlas computer activity',
    });
    expect(
      within(strip).queryByRole('button', { name: /control/i }),
    ).not.toBeInTheDocument();
    expect(
      fetchMock.mock.calls.some(
        ([url]) => url === '/api/workspaces/ws-1/bots/bot-1/vnc-ticket',
      ),
    ).toBe(false);
  });

  it('keeps Fullscreen disabled when the sandbox is stopped', async () => {
    stubWorkspaceFetch({ env: makeEnv({ status: 'stopped', envId: '' }) });

    renderWorkspace();

    expect(
      await screen.findByText(enMessages.workspace.computer.stoppedTitle),
    ).toBeInTheDocument();

    const fullscreenButton = screen.getByRole('button', {
      name: enMessages.workspace.computer.fullscreenAria.replace(
        '{name}',
        'Atlas',
      ),
    });
    expect(fullscreenButton).toBeDisabled();
    fireEvent.click(fullscreenButton);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('expands to fullscreen without reconnecting noVNC, supports chat drawer, browser fullscreen, Escape exit, and focus restoration', async () => {
    stubWorkspaceFetch();

    renderWorkspace();

    expect(await screen.findByTestId('vnc-stage')).toBeInTheDocument();
    await waitFor(() => {
      expect(rfbInstances.length).toBe(1);
    });

    // Telemetry progressbars are accessible in the docked bar.
    expect(
      screen.getByRole('progressbar', {
        name: enMessages.workspace.meters.cpuLabel,
      }),
    ).toHaveAttribute('aria-valuenow', '24');

    const fullscreenTrigger = screen.getByRole('button', {
      name: enMessages.workspace.computer.fullscreenAria.replace(
        '{name}',
        'Atlas',
      ),
    });
    expect(fullscreenTrigger).toBeEnabled();

    fireEvent.click(fullscreenTrigger);

    const dialog = screen.getByRole('dialog', {
      name: enMessages.workspace.computer.fullscreenRegionLabel.replace(
        '{name}',
        'Atlas',
      ),
    });
    expect(dialog).toBeInTheDocument();
    expect(document.body.style.overflow).toBe('hidden');
    // Must not reconnect RFB when moving between normal and fullscreen view.
    expect(rfbInstances.length).toBe(1);
    expect(rfbInstances[0]?.disconnect).not.toHaveBeenCalled();

    // Browser fullscreen button invokes requestFullscreen on the panel container.
    const requestFullscreen = vi.fn(() => Promise.resolve());
    Object.defineProperty(dialog, 'requestFullscreen', {
      configurable: true,
      value: requestFullscreen,
    });
    fireEvent.click(
      screen.getByRole('button', {
        name: enMessages.workspace.computer.browserFullscreen,
      }),
    );
    expect(requestFullscreen).toHaveBeenCalledTimes(1);

    // Toggle slide-over quick chat drawer inside fullscreen (single composer in DOM).
    const chatToggle = within(dialog).getByRole('button', {
      name: enMessages.workspace.computer.fullscreenChatToggle,
    });
    expect(chatToggle).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(chatToggle);
    expect(chatToggle).toHaveAttribute('aria-expanded', 'true');
    expect(
      within(dialog).getByRole('complementary', {
        name: enMessages.workspace.session.title,
      }),
    ).toBeInTheDocument();
    expect(screen.getAllByRole('log')).toHaveLength(1);

    // If a native <dialog open> is open, Escape must not exit desktop fullscreen.
    const modalDialog = document.createElement('dialog');
    modalDialog.setAttribute('open', '');
    document.body.appendChild(modalDialog);
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(
      screen.getByRole('dialog', {
        name: enMessages.workspace.computer.fullscreenRegionLabel.replace(
          '{name}',
          'Atlas',
        ),
      }),
    ).toBeInTheDocument();
    modalDialog.remove();

    // Pressing Escape without a modal exits fullscreen and restores body scroll + focus.
    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    });
    expect(document.body.style.overflow).toBe('');
    expect(rfbInstances.length).toBe(1);
    expect(
      screen.getByRole('button', {
        name: enMessages.workspace.computer.fullscreenAria.replace(
          '{name}',
          'Atlas',
        ),
      }),
    ).toHaveFocus();
  });

  it('enforces RBAC and control locks inside fullscreen mode and supports takeover hand-back', async () => {
    stubWorkspaceFetch({
      role: 'viewer',
      env: makeEnv(),
    });

    const { unmount } = renderWorkspace();
    expect(await screen.findByTestId('vnc-stage')).toBeInTheDocument();

    fireEvent.click(
      screen.getByRole('button', {
        name: enMessages.workspace.computer.fullscreenAria.replace(
          '{name}',
          'Atlas',
        ),
      }),
    );

    const viewerControlBtn = screen.getByRole('button', {
      name: enMessages.workspace.computer.viewerReadonlyControl,
    });
    expect(viewerControlBtn).toBeDisabled();
    unmount();

    // Locked by another human: Take control stays disabled inside fullscreen.
    stubWorkspaceFetch({
      role: 'owner',
      env: makeEnv({
        controlHolder: {
          userId: 'user-2',
          displayName: 'Mara Lindqvist',
          email: 'mara@dunkel.tech',
        },
      }),
    });

    renderWorkspace();
    expect(await screen.findByTestId('vnc-stage')).toBeInTheDocument();

    fireEvent.click(
      screen.getByRole('button', {
        name: enMessages.workspace.computer.fullscreenAria.replace(
          '{name}',
          'Atlas',
        ),
      }),
    );

    expect(
      screen.getByRole('button', {
        name: enMessages.workspace.computer.lockedByOther.replace(
          '{holder}',
          'Mara Lindqvist',
        ),
      }),
    ).toBeDisabled();
  });

  it('supports taking and releasing control inside fullscreen mode', async () => {
    stubWorkspaceFetch({ role: 'owner' });

    renderWorkspace();
    expect(await screen.findByTestId('vnc-stage')).toBeInTheDocument();
    await waitFor(() => {
      expect(rfbInstances.length).toBe(1);
    });

    fireEvent.click(
      screen.getByRole('button', {
        name: enMessages.workspace.computer.fullscreenAria.replace(
          '{name}',
          'Atlas',
        ),
      }),
    );

    fireEvent.click(
      screen.getByRole('button', {
        name: enMessages.workspace.computer.takeControl,
      }),
    );

    expect(
      await screen.findByText(
        enMessages.workspace.computer.takeoverBannerTitle.replace(
          '{name}',
          'Atlas',
        ),
      ),
    ).toBeInTheDocument();

    fireEvent.change(
      screen.getByLabelText(enMessages.workspace.computer.handbackNoteLabel),
      { target: { value: 'Finished manual check' } },
    );
    fireEvent.click(screen.getByRole('button', { name: /Hand back to Atlas/ }));

    await waitFor(() => {
      expect(
        screen.queryByText(
          enMessages.workspace.computer.takeoverBannerTitle.replace(
            '{name}',
            'Atlas',
          ),
        ),
      ).not.toBeInTheDocument();
    });

    fireEvent.click(
      screen.getByRole('button', {
        name: new RegExp(enMessages.workspace.computer.exitFullscreen),
      }),
    );
    expect(
      await screen.findByText('Finished manual check'),
    ).toBeInTheDocument();
  });
  it('shows recent actions, meters, and the newest screenshot in the Chat strip without opening a desktop stream', async () => {
    const { revoke } = stubObjectUrls();
    const fetchMock = stubWorkspaceFetch({
      desktopActions: [
        makeAction('act-4', { kind: 'type', hasScreenshot: true }),
        makeAction('act-3', { kind: 'key', errorCode: 'control.locked' }),
        makeAction('act-2', { kind: 'left_click', hasScreenshot: true }),
        makeAction('act-1', { kind: 'scroll' }),
      ],
    });

    renderWorkspace();
    await waitFor(() => expect(rfbInstances).toHaveLength(1));
    const ticketsBefore = callsTo(fetchMock, '/vnc-ticket').length;

    const views = await openChatView();
    const strip = screen.getByRole('complementary', {
      name: 'Atlas computer activity',
    });

    const recent = within(strip).getByRole('region', {
      name: enMessages.workspace.activity.recentActions,
    });
    await waitFor(() =>
      expect(within(recent).getAllByRole('listitem')).toHaveLength(3),
    );
    // Only the three newest actions are listed.
    expect(within(recent).queryByText('scroll')).not.toBeInTheDocument();
    // A failed action is named in text, not only by its amber colour.
    const failed = within(recent).getByText('key').closest('li');
    expect(failed).not.toBeNull();
    expect(
      within(failed as HTMLElement).getByText(
        enMessages.workspace.activity.actionFailed,
      ),
    ).toBeInTheDocument();

    expect(
      within(strip).getByRole('progressbar', {
        name: enMessages.workspace.meters.cpuLabel,
      }),
    ).toHaveAttribute('aria-valuenow', '24');
    expect(
      within(strip).getByRole('progressbar', {
        name: enMessages.workspace.meters.memoryLabel,
      }),
    ).toHaveAttribute('aria-valuenow', '25');

    const preview = await within(strip).findByRole('img', {
      name: 'Latest screenshot from the computer of Atlas',
    });
    expect(preview).toHaveAttribute('src', 'blob:atlas-preview');
    expect(
      callsTo(fetchMock, '/screenshot').map(([url]) => String(url)),
    ).toEqual([
      '/api/workspaces/ws-1/bots/bot-1/desktop-actions/act-4/screenshot',
    ]);
    // The chat view must not ask for a new VNC ticket.
    expect(callsTo(fetchMock, '/vnc-ticket')).toHaveLength(ticketsBefore);

    fireEvent.click(
      within(strip).getByRole('button', {
        name: new RegExp(enMessages.workspace.activity.openSplit),
      }),
    );

    expect(
      within(views).getByRole('button', { name: 'Split' }),
    ).toHaveAttribute('aria-pressed', 'true');
    expect(
      screen.queryByRole('complementary', { name: 'Atlas computer activity' }),
    ).not.toBeInTheDocument();
    // Leaving the strip drops the screenshot bytes from memory.
    expect(revoke).toHaveBeenCalledWith('blob:atlas-preview');
    await waitFor(() => expect(rfbInstances).toHaveLength(2));
    expect(
      screen.getByRole('button', {
        name: enMessages.workspace.computer.tabs.desktop,
      }),
    ).toHaveAttribute('aria-pressed', 'true');
  });

  it('keeps the Chat strip offline when the sandbox is stopped', async () => {
    const { create } = stubObjectUrls();
    const fetchMock = stubWorkspaceFetch({
      env: makeEnv({ status: 'stopped', envId: '' }),
      desktopActions: [makeAction('act-1', { hasScreenshot: true })],
    });

    renderWorkspace();
    const views = await openChatView();
    const strip = screen.getByRole('complementary', {
      name: 'Atlas computer activity',
    });

    expect(
      within(strip).getByText(enMessages.workspace.activity.previewStopped),
    ).toBeInTheDocument();
    expect(
      within(strip).getByText(enMessages.workspace.activity.noActions),
    ).toBeInTheDocument();
    expect(callsTo(fetchMock, '/desktop-actions')).toHaveLength(0);
    expect(callsTo(fetchMock, '/vnc-ticket')).toHaveLength(0);
    expect(create).not.toHaveBeenCalled();

    // The small-screen bar names the state in text and leads back to Split.
    expect(screen.getByText('Computer · Stopped')).toBeInTheDocument();
    fireEvent.click(
      screen.getByRole('button', {
        name: enMessages.workspace.activity.showComputer,
      }),
    );
    expect(
      within(views).getByRole('button', { name: 'Split' }),
    ).toHaveAttribute('aria-pressed', 'true');
    expect(
      screen.getByText(enMessages.workspace.computer.stoppedTitle),
    ).toBeInTheDocument();
  });

  it('falls back to the placeholder without an error banner when the screenshot cannot be loaded', async () => {
    const { create } = stubObjectUrls();
    const fetchMock = stubWorkspaceFetch({
      desktopActions: [makeAction('act-1', { hasScreenshot: true })],
      screenshotStatus: 410,
    });

    renderWorkspace();
    await openChatView();
    const strip = screen.getByRole('complementary', {
      name: 'Atlas computer activity',
    });

    await waitFor(() =>
      expect(callsTo(fetchMock, '/screenshot')).toHaveLength(1),
    );
    expect(
      within(strip).getByText(enMessages.workspace.activity.previewEmpty),
    ).toBeInTheDocument();
    expect(within(strip).queryByRole('img')).not.toBeInTheDocument();
    expect(create).not.toHaveBeenCalled();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('treats a missing action timeline as empty but reports other timeline failures with translated copy', async () => {
    stubWorkspaceFetch({ desktopActionsStatus: 404 });
    const { unmount } = renderWorkspace();
    await openChatView();

    await waitFor(() =>
      expect(
        screen.getByText(enMessages.workspace.activity.noActions),
      ).toBeInTheDocument(),
    );
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    unmount();

    stubWorkspaceFetch({ desktopActionsStatus: 500 });
    renderWorkspace();
    await openChatView();

    const alert = await screen.findByRole('alert');
    // Raw dependency errors never reach the UI.
    expect(alert).not.toHaveTextContent('boom');
    expect(
      screen.getByText(enMessages.workspace.activity.noActions),
    ).toBeInTheDocument();
  });

  it('shows non-blocking unresolved usage notice and icon badge on the bot page', async () => {
    stubWorkspaceFetch({ role: 'owner', bot: { unresolvedUsageCount: 2 } });
    const { container, unmount } = renderWorkspace();

    await screen.findByRole('heading', { name: 'Atlas' });
    const ownerNotice = screen.getByText(
      'This bot has 2 unresolved usage records whose cost could not be determined automatically. The bot continues working normally.',
    );
    const alert = ownerNotice.closest('[role="alert"]');
    expect(alert).not.toBeNull();
    const link = within(alert as HTMLElement).getByRole('link', {
      name: enMessages.workspace.unresolvedUsage.openSettings,
    });
    expect(link).toHaveAttribute(
      'href',
      '/settings/budgets#subscription-reconciliation',
    );
    const badge = container.querySelector('[data-avatar-badge="warning"]');
    expect(badge).not.toBeNull();
    expect(badge).toHaveAttribute('aria-label', '2 unresolved usage records');
    unmount();

    stubWorkspaceFetch({ role: 'member', bot: { unresolvedUsageCount: 1 } });
    renderWorkspace();
    await screen.findByRole('heading', { name: 'Atlas' });
    const memberNotice = screen.getByText(
      enMessages.workspace.unresolvedUsage.askAdmin,
    );
    const memberAlert = memberNotice.closest('[role="alert"]');
    expect(memberAlert).not.toBeNull();
    expect(within(memberAlert as HTMLElement).queryByRole('link')).toBeNull();
  });
});
