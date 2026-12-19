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
import { QueryProvider } from '@/components/providers/QueryProvider';
import { TeamScreen } from '@/components/team/TeamScreen';
import { ApiClientError, requestJson } from '@/lib/api-client';
import type { Bot, WorkspaceMember, WorkspaceRole } from '@/types/api';
import type { components } from '@/types/openapi.gen';
import messages from '../../messages/en.json';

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

type Group = components['schemas']['Group'];
const request = vi.mocked(requestJson);

const group: Group = {
  id: 'group-1',
  name: 'Launch',
  goal: 'Ship the fix',
  leadBotId: 'bot-1',
  botTalk: false,
  turnLimit: 20,
  handoffLimit: 3,
  answerPolicy: 'mentioned_else_lead',
  askBefore: [],
  budgetLimitMicros: null,
  paused: false,
  pauseReason: '',
  turnsSinceHuman: 0,
  unread: 0,
  members: [
    { type: 'bot', id: 'bot-1', roleText: 'lead', name: 'Atlas' },
    { type: 'user', id: 'user-1', roleText: '', name: 'Jan' },
  ],
};
const everyone: Group = {
  ...group,
  members: [
    ...group.members,
    { type: 'bot', id: 'bot-2', roleText: '', name: 'Nova' },
    { type: 'user', id: 'user-2', roleText: '', name: 'Sam' },
  ],
};

function bot(id: string, name: string): Bot {
  return {
    id,
    workspaceId: 'ws-1',
    name,
    description: '',
    avatarSeed: id,
    llmMode: 'cli',
    llmProvider: 'claude',
    llmModel: 'opus',
    driverType: 'docker',
    replyLanguage: 'en',
    turnTimeoutMinutes: 10,
    status: 'idle',
    mood: 'idle',
    createdAt: '2026-11-15T00:00:00Z',
    updatedAt: '2026-11-15T00:00:00Z',
  };
}

function human(userId: string, displayName: string): WorkspaceMember {
  return {
    workspaceId: 'ws-1',
    userId,
    email: `${userId}@example.com`,
    displayName,
    locale: 'en',
    role: 'member',
    joinedAt: '2026-11-15T00:00:00Z',
  };
}

let groupRow: Group;
let add: () => Promise<Group>;

function show(role: WorkspaceRole = 'member') {
  return render(
    <NextIntlClientProvider locale="en" messages={messages}>
      <QueryProvider>
        <TeamScreen
          workspaceId="ws-1"
          userId="user-1"
          displayName="Jan"
          role={role}
          workspaceName="dunkel.Tech"
        />
      </QueryProvider>
    </NextIntlClientProvider>,
  );
}

async function openDialog() {
  fireEvent.click(
    await screen.findByRole('button', { name: messages.team.addMembers }),
  );
  const heading = await screen.findByRole('heading', {
    name: 'Add members to Launch',
  });
  return within(heading.closest('dialog') as HTMLElement);
}

function addCalls() {
  return request.mock.calls.filter(
    ([path, options]) =>
      options?.method === 'POST' && String(path).endsWith('/members'),
  );
}

beforeEach(() => {
  groupRow = group;
  add = () => Promise.resolve(everyone);
  request.mockImplementation(
    (path: string, options?: { method?: string; body?: unknown }) => {
      if (options?.method === 'POST' && path.endsWith('/members')) return add();
      if (path.endsWith('/groups')) return Promise.resolve([groupRow]);
      if (path.endsWith('/bots'))
        return Promise.resolve({
          bots: [bot('bot-1', 'Atlas'), bot('bot-2', 'Nova')],
        });
      if (path.endsWith('/members'))
        return Promise.resolve({
          members: [human('user-1', 'Jan'), human('user-2', 'Sam')],
        });
      if (path.includes('/messages'))
        return Promise.resolve({ messages: [], turns: [] });
      if (path.includes('/approvals'))
        return Promise.resolve({ approvals: [] });
      if (path.includes('/notifications'))
        return Promise.resolve({ notifications: [] });
      return Promise.resolve({});
    },
  );
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe('Adding members to a group', () => {
  it('offers only people and bots outside the group and sends only the new ones', async () => {
    show();
    const dialog = await openDialog();
    const submit = dialog.getByRole('button', {
      name: messages.team.addMembers,
    });
    expect(submit).toBeDisabled();
    expect(dialog.getByText(messages.team.addMembersLead)).toBeInTheDocument();
    const nova = await dialog.findByRole('button', { name: /Nova/ });
    const sam = await dialog.findByRole('button', { name: /Sam/ });
    expect(dialog.queryByRole('button', { name: /Atlas/ })).toBeNull();
    expect(dialog.queryByRole('button', { name: /Jan/ })).toBeNull();

    fireEvent.click(nova);
    expect(nova).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(nova);
    expect(submit).toBeDisabled();
    fireEvent.click(nova);
    fireEvent.click(sam);
    fireEvent.click(submit);

    await waitFor(() =>
      expect(
        screen.queryByRole('heading', { name: 'Add members to Launch' }),
      ).toBeNull(),
    );
    expect(addCalls()).toHaveLength(1);
    expect(addCalls()[0]?.[0]).toBe(
      '/api/workspaces/ws-1/groups/group-1/members',
    );
    expect(addCalls()[0]?.[1]?.body).toEqual({
      members: [
        { type: 'bot', id: 'bot-2', roleText: '' },
        { type: 'user', id: 'user-2', roleText: '' },
      ],
    });
    expect(screen.getByText(/4 members/)).toBeInTheDocument();
  });

  it('keeps the dialog and the choice open after a failure', async () => {
    add = () =>
      Promise.reject(
        new ApiClientError(409, 'group.member_limit', 'secret detail'),
      );
    show();
    const dialog = await openDialog();
    const nova = await dialog.findByRole('button', { name: /Nova/ });
    fireEvent.click(nova);
    const submit = dialog.getByRole('button', {
      name: messages.team.addMembers,
    });
    fireEvent.click(submit);
    expect(await dialog.findByRole('alert')).toHaveTextContent(
      messages.errors.groupMemberLimit,
    );
    expect(screen.queryByText('secret detail')).toBeNull();
    expect(nova).toHaveAttribute('aria-pressed', 'true');
    expect(submit).toBeEnabled();
  });

  it('blocks a second request and closing while the first one runs', async () => {
    let finish: (value: Group) => void = () => undefined;
    add = () =>
      new Promise<Group>((resolve) => {
        finish = resolve;
      });
    show();
    const dialog = await openDialog();
    fireEvent.click(await dialog.findByRole('button', { name: /Nova/ }));
    fireEvent.click(
      dialog.getByRole('button', { name: messages.team.addMembers }),
    );
    const busy = await dialog.findByRole('button', {
      name: messages.team.addMembersAdding,
    });
    expect(busy).toBeDisabled();
    fireEvent.submit(busy.closest('form') as HTMLFormElement);
    fireEvent.click(
      dialog.getByRole('button', { name: messages.actions.close }),
    );
    expect(addCalls()).toHaveLength(1);
    expect(busy).toBeInTheDocument();
    finish(everyone);
    await waitFor(() => expect(busy).not.toBeInTheDocument());
  });

  it('says so when nobody is left to add', async () => {
    groupRow = everyone;
    show();
    const dialog = await openDialog();
    expect(
      await dialog.findByText(messages.team.addMembersNobodyLeft),
    ).toBeInTheDocument();
    expect(
      dialog.getByRole('button', { name: messages.team.addMembers }),
    ).toBeDisabled();
  });

  it('is hidden from viewers', async () => {
    show('viewer');
    await screen.findByRole('heading', { name: /Launch/ });
    expect(
      screen.queryByRole('button', { name: messages.team.addMembers }),
    ).toBeNull();
  });
});
