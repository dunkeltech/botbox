// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { cloneElement, type ReactElement } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ChatPanel } from '@/components/chat/ChatPanel';
import { GroupConversation } from '@/components/team/GroupConversation';
import { ApiClientError, requestJson } from '@/lib/api-client';
import type { WorkspaceRole } from '@/types/api';
import type { components } from '@/types/openapi.gen';
import messages from '../../messages/en.json';

vi.mock('@/lib/api-client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/api-client')>()),
  getAccessToken: vi.fn(() => null),
  requestJson: vi.fn(),
}));

const request = vi.mocked(requestJson);
type ChatMessage = components['schemas']['ChatMessage'];
type Kind = 'group' | 'direct';
const thread = messages.chat.thread;

const group: components['schemas']['Group'] = {
  id: 'group-1',
  name: 'Launch',
  goal: '',
  leadBotId: 'bot-1',
  botTalk: false,
  turnLimit: 20,
  handoffLimit: 3,
  answerPolicy: 'mentioned_else_lead',
  askBefore: [],
  paused: false,
  pauseReason: '',
  turnsSinceHuman: 0,
  unread: 0,
  members: [
    { id: 'bot-1', type: 'bot', name: 'Atlas', roleText: '' },
    { id: 'user-2', type: 'user', name: 'Mara Lind', roleText: '' },
    { id: 'user-1', type: 'user', name: 'Jan', roleText: '' },
  ],
};
const clients: QueryClient[] = [];

afterEach(() => {
  cleanup();
  for (const client of clients.splice(0)) client.clear();
  vi.clearAllMocks();
});

function text(id: string, overrides: Partial<ChatMessage> = {}): ChatMessage {
  return {
    id,
    position: Number(id.replace(/\D/g, '')) || 1,
    senderType: 'bot',
    senderBotId: 'bot-1',
    kind: 'text',
    content: 'Message ' + id,
    createdAt: '2026-11-17T14:43:00Z',
    ...overrides,
  };
}

/** Text whose parts are split across <strong> and plain text nodes. */
function sentence(value: string) {
  return (_: string, element: Element | null) =>
    element?.tagName === 'P' && element.textContent === value;
}

function show(
  kind: Kind,
  {
    main,
    threadResponse,
    role = 'member',
    canPost = true,
    pageProps = {},
  }: {
    main: ChatMessage[];
    threadResponse?: (url: URL) => Promise<unknown>;
    role?: WorkspaceRole;
    canPost?: boolean;
    /** Thread props that a page such as the team screen passes down. */
    pageProps?: Record<string, unknown>;
  },
) {
  const path =
    kind === 'group'
      ? `/api/workspaces/ws-1/groups/${group.id}/messages`
      : '/api/workspaces/ws-1/conversations/conversation-1/messages';
  request.mockImplementation((url, options) => {
    const parsed = new URL(url, 'http://localhost');
    if (parsed.pathname.endsWith('/read')) return Promise.resolve(undefined);
    if (url.endsWith('/dm')) return Promise.resolve({ id: 'conversation-1' });
    if (url.endsWith('/approvals')) return Promise.resolve({ approvals: [] });
    if (url.includes('/budgets')) return Promise.resolve({ budgets: [] });
    if (options?.method === 'POST' && url === path)
      return Promise.resolve(undefined);
    if (parsed.pathname === path && parsed.searchParams.has('thread')) {
      return (
        threadResponse?.(parsed) ??
        Promise.resolve({ messages: [], turns: [], hasMore: false })
      );
    }
    if (url === path) return Promise.resolve({ messages: main, turns: [] });
    throw new Error(`Unexpected request ${url}`);
  });
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  clients.push(client);
  const content: ReactElement<Record<string, unknown>> =
    kind === 'group' ? (
      <GroupConversation
        workspaceId="ws-1"
        userId="user-1"
        group={group}
        role={role}
        canPost={canPost}
        query=""
      />
    ) : (
      <ChatPanel
        workspaceId="ws-1"
        userId="user-1"
        botId="bot-1"
        name="Atlas"
        avatarSeed="atlas"
        canChat={canPost}
        role={role}
      />
    );
  const tree = (extra: Record<string, unknown>) => (
    <NextIntlClientProvider locale="en" timeZone="UTC" messages={messages}>
      <QueryClientProvider client={client}>
        {cloneElement(content, extra)}
      </QueryClientProvider>
    </NextIntlClientProvider>
  );
  const view = render(tree(pageProps));
  return {
    ...view,
    rerenderWith: (extra: Record<string, unknown>) =>
      view.rerender(tree({ ...pageProps, ...extra })),
  };
}

async function openThreadFrom(rootText: string) {
  const article = (await screen.findByText(rootText)).closest(
    '.group\\/message',
  ) as HTMLElement;
  fireEvent.click(within(article).getByRole('button', { name: thread.reply }));
  return screen.getByRole('complementary', { name: thread.title });
}

describe('thread summary', () => {
  it('names repliers, the following bot and its live turn, and reopens the thread', async () => {
    const root = text('message-1', {
      content: 'It needs a migration.',
      replyCount: 3,
      lastReplyAt: '2026-11-17T14:50:00Z',
      replySenders: [
        { senderType: 'user', senderUserId: 'user-2' },
        { senderType: 'bot', senderBotId: 'bot-1' },
        { senderType: 'user', senderUserId: 'user-1' },
      ],
      threadActivity: { botId: 'bot-1', status: 'running' },
    });
    const quiet = text('message-2', {
      senderType: 'user',
      senderBotId: undefined,
      senderUserId: 'user-2',
      content: 'Who owns the rollback?',
      replyCount: 1,
      lastReplyAt: '2026-11-17T14:52:00Z',
      replySenders: [{ senderType: 'user', senderUserId: 'user-1' }],
    });
    show('group', { main: [root, quiet] });

    const summary = await screen.findByRole('button', { name: /3 replies/ });
    expect(summary).toHaveTextContent('Atlas is thinking…');
    expect(summary).toHaveTextContent('Atlas follows');
    expect(summary).toHaveAttribute('aria-expanded', 'false');
    const avatars = summary.querySelector('[aria-hidden="true"]');
    expect(avatars?.children).toHaveLength(3);
    // The viewer appears as "You", so their tile reads Y.
    expect(avatars).toHaveTextContent('MLY');

    // A human message has no follower, and a finished thread shows its last reply.
    const human = screen.getByRole('button', { name: /1 reply/ });
    expect(human).toHaveTextContent(/Last reply/);
    expect(human).not.toHaveTextContent(/follows/);

    const notice = screen.getByRole('status');
    expect(notice).toHaveTextContent('Atlas is thinking in a thread');
    fireEvent.click(within(notice).getByRole('button', { name: thread.open }));
    expect(
      screen.getByRole('complementary', { name: thread.title }),
    ).toBeInTheDocument();
    expect(summary).toHaveAttribute('aria-expanded', 'true');
    expect(summary).toHaveClass('border-green');
    // The open thread already shows its own activity.
    expect(screen.queryByText('Atlas is thinking in a thread')).toBeNull();
  });

  it('offers the thread action only on top-level text messages', async () => {
    show('group', {
      main: [
        text('message-1', { content: 'Top-level text' }),
        text('message-2', {
          senderType: 'system',
          senderBotId: undefined,
          kind: 'system',
          content: 'Bot-to-bot paused',
        }),
        text('message-3', {
          kind: 'progress',
          content: 'Halfway through the migration',
        }),
        text('message-4', {
          content: 'A stray reply',
          threadRootId: 'message-1',
        }),
      ],
    });
    await screen.findByText('A stray reply');
    expect(screen.getAllByRole('button', { name: thread.reply })).toHaveLength(
      1,
    );
    expect(screen.queryByRole('button', { name: /repl(y|ies)$/ })).toBeNull();
  });
});

describe('thread panel', () => {
  it.each([
    [
      'group',
      'a bot message',
      text('message-1'),
      'bot-1',
      'Atlas follows this thread. Each reply here goes to Atlas.',
    ],
    [
      'group',
      'a human message',
      text('message-1', { senderType: 'user', senderUserId: 'user-2' }),
      undefined,
      'No bot follows this thread. Group members discuss it here.',
    ],
    [
      'group',
      'the message of a bot that left',
      text('message-1', { senderBotId: 'bot-9' }),
      undefined,
      'Bot is no longer in this group. Replies stay with the group.',
    ],
    [
      'direct',
      'your message',
      text('message-1', { senderType: 'user', senderUserId: 'user-1' }),
      'bot-1',
      'Atlas answers in this thread. Replies stay out of the main chat.',
    ],
  ] as const)(
    'explains who follows a %s thread on %s',
    async (kind, _, root, botId, note) => {
      show(kind, {
        main: [root],
        threadResponse: () =>
          Promise.resolve({
            messages: [],
            turns: [],
            threadRoot: root,
            threadBotId: botId,
          }),
      });
      const panel = await openThreadFrom(root.content);
      expect(await within(panel).findByText(sentence(note))).toBeVisible();
      expect(within(panel).getByText(thread.emptyTitle)).toBeInTheDocument();
      expect(
        within(panel).getByText(
          kind === 'group'
            ? 'Everyone in #Launch can read this thread.'
            : 'Only you and Atlas see this thread.',
        ),
      ).toBeInTheDocument();
    },
  );

  it('shows skeleton rows while the replies load', async () => {
    show('group', {
      main: [text('message-1')],
      threadResponse: () => new Promise(() => {}),
    });
    const panel = await openThreadFrom('Message message-1');
    expect(
      within(panel).getByRole('status', { name: thread.loading }),
    ).toBeInTheDocument();
    expect(within(panel).queryByText(thread.emptyTitle)).toBeNull();
  });

  it('hides the composer for a thread that is gone and returns focus on close', async () => {
    show('group', {
      main: [text('message-1')],
      threadResponse: () =>
        Promise.reject(
          new ApiClientError(404, 'chat.not_found', 'thread not found'),
        ),
    });
    const article = (await screen.findByText('Message message-1')).closest(
      '.group\\/message',
    ) as HTMLElement;
    const trigger = within(article).getByRole('button', {
      name: thread.reply,
    });
    trigger.focus();
    fireEvent.click(trigger);
    const panel = screen.getByRole('complementary', { name: thread.title });
    expect(await within(panel).findByText(thread.notFoundTitle)).toBeVisible();
    expect(within(panel).getByText(thread.notFoundBody)).toBeInTheDocument();
    expect(within(panel).queryByRole('textbox')).toBeNull();
    expect(within(panel).queryByText('thread not found')).toBeNull();
    const closers = within(panel).getAllByRole('button', {
      name: thread.close,
    });
    fireEvent.click(closers[closers.length - 1]!);
    expect(panel).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it('keeps raw errors private and loads the thread again on retry', async () => {
    let attempts = 0;
    show('direct', {
      main: [text('message-1')],
      threadResponse: () => {
        attempts += 1;
        return attempts === 1
          ? Promise.reject(
              new ApiClientError(503, 'chat.unavailable', 'pool exhausted'),
            )
          : Promise.resolve({
              messages: [
                text('message-7', {
                  senderType: 'user',
                  senderBotId: undefined,
                  senderUserId: 'user-1',
                  content: 'Why five attempts?',
                  threadRootId: 'message-1',
                }),
              ],
              turns: [],
              threadBotId: 'bot-1',
            });
      },
    });
    const panel = await openThreadFrom('Message message-1');
    expect(await within(panel).findByText(thread.loadError)).toBeVisible();
    expect(within(panel).queryByText(/pool exhausted/)).toBeNull();
    fireEvent.click(within(panel).getByRole('button', { name: thread.retry }));
    const reply = await within(panel).findByText('Why five attempts?');
    // The bot workspace renders your replies as dark bubbles.
    expect(reply.closest('.bg-dark')).not.toBeNull();
    expect(within(panel).queryByText(thread.loadError)).toBeNull();
  });

  it('labels group repliers and shows the live bot turn with a stop control', async () => {
    show('group', {
      main: [text('message-1')],
      threadResponse: () =>
        Promise.resolve({
          messages: [
            text('message-5', {
              senderType: 'user',
              senderBotId: undefined,
              senderUserId: 'user-2',
              content: 'Can you batch it?',
              threadRootId: 'message-1',
            }),
          ],
          turns: [
            {
              id: 'turn-1',
              botId: 'bot-1',
              status: 'running',
              queueAhead: 0,
              errorCode: '',
            },
          ],
          threadBotId: 'bot-1',
        }),
    });
    const panel = await openThreadFrom('Message message-1');
    const reply = await within(panel).findByText('Can you batch it?');
    const row = reply.closest('article') as HTMLElement;
    expect(within(row).getByText('Mara Lind')).toBeInTheDocument();
    expect(within(row).getByText(messages.team.humanBadge)).toBeInTheDocument();
    expect(within(panel).getByText('Atlas is thinking…')).toBeInTheDocument();
    expect(within(panel).queryByText(thread.emptyTitle)).toBeNull();
  });

  it('lets viewers read a thread without a composer', async () => {
    show('group', {
      main: [text('message-1')],
      role: 'viewer',
      canPost: false,
      threadResponse: () =>
        Promise.resolve({ messages: [], turns: [], threadBotId: 'bot-1' }),
    });
    const panel = await openThreadFrom('Message message-1');
    expect(within(panel).queryByRole('textbox')).toBeNull();
    expect(
      within(panel).getAllByRole('button', { name: thread.close })[0],
    ).toHaveFocus();
  });
});

describe('docked thread', () => {
  it.each(['group', 'direct'] as const)(
    'renders the %s thread into the page column and reports when it closes',
    async (kind) => {
      const host = document.createElement('div');
      document.body.appendChild(host);
      const onOpenChange = vi.fn();
      const view = show(kind, {
        main: [text('message-1')],
        pageProps: {
          threadHost: host,
          onThreadOpenChange: onOpenChange,
          closeThreadSignal: 0,
        },
      });
      const panel = await openThreadFrom('Message message-1');
      expect(host).toContainElement(panel);
      expect(onOpenChange).toHaveBeenLastCalledWith(true);

      // The page asks for its own side panel, so the thread closes.
      view.rerenderWith({ closeThreadSignal: 1 });
      await waitFor(() => expect(host).toBeEmptyDOMElement());
      expect(onOpenChange).toHaveBeenLastCalledWith(false);
      host.remove();
    },
  );
});
