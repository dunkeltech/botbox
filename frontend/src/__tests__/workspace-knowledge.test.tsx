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
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ChatTranscriptRow } from '@/components/chat/ChatTranscriptRow';
import { describeToolMessage } from '@/components/chat/toolMessage';
import type { ToolChatMessage } from '@/components/chat/toolTrace';
import { KnowledgeSuggestionsView } from '@/components/knowledge/KnowledgeSuggestionsView';
import { KnowledgeView } from '@/components/knowledge/KnowledgeView';
import { diffLines, parseTags } from '@/components/knowledge/textDiff';
import type {
  KnowledgeEntryDetail,
  KnowledgeSuggestion,
} from '@/components/knowledge/useKnowledge';
import { setAccessToken } from '@/lib/api-client';
import { canManageKnowledge, canWriteKnowledge } from '@/lib/rbac';
import type { WorkspaceRole } from '@/types/api';
import enMessages from '../../messages/en.json';

const KB = '/api/workspaces/ws-1/knowledge';
const jan = { type: 'user' as const, id: 'u-jan', name: 'Jan' };
const atlas = {
  type: 'bot' as const,
  id: 'b-atlas',
  name: 'Atlas',
  avatarSeed: 'atlas-005a',
};

function detail(
  id: string,
  changes: Partial<KnowledgeEntryDetail['entry']> = {},
  rest: Partial<KnowledgeEntryDetail> = {},
): KnowledgeEntryDetail {
  return {
    entry: {
      id,
      title: `Entry ${id}`,
      mode: 'on_demand',
      tags: ['ops'],
      version: 1,
      tokenEstimate: 12,
      author: jan,
      createdAt: '2026-12-01T08:00:00Z',
      updatedAt: '2026-12-02T08:00:00Z',
      ...changes,
    },
    content: `Text of ${id}.`,
    canEdit: true,
    canDelete: true,
    history: [
      {
        version: 1,
        action: 'created',
        changedFields: [],
        author: jan,
        createdAt: '2026-12-01T08:00:00Z',
      },
    ],
    readers: [],
    ...rest,
  };
}

function suggestion(
  changes: Partial<KnowledgeSuggestion> = {},
): KnowledgeSuggestion {
  return {
    id: 's-1',
    status: 'pending',
    isNew: false,
    title: 'Entry a',
    content: 'Wait 15 s.\nReuse one connection.',
    tags: ['ops'],
    reason: 'The job failed today.',
    bot: atlas,
    conversationId: 'g-1',
    conversationType: 'group',
    conversationName: 'ops',
    entry: {
      id: 'a',
      title: 'Entry a',
      content: 'Wait 2 s.\nReuse one connection.',
      tags: ['ops'],
      mode: 'on_demand',
      version: 3,
    },
    publishedByPolicy: false,
    canDecide: true,
    createdAt: '2026-12-17T14:46:00Z',
    ...changes,
  };
}

interface Call {
  method: string;
  path: string;
  body: unknown;
}

/** Answers requests from a table. A handler may return a status and a body. */
class FakeAPI {
  calls: Call[] = [];
  entries: KnowledgeEntryDetail[] = [];
  suggestions: KnowledgeSuggestion[] = [];
  policy: 'suggest' | 'add_new' = 'suggest';
  alwaysTokens = 145;
  overrides: Record<string, () => [number, unknown]> = {};

  private answer(call: Call): [number, unknown] {
    const [path, search] = call.path.split('?');
    const override = this.overrides[`${call.method} ${path}`];
    if (override) return override();
    if (call.method === 'GET' && path === KB) {
      const params = new URLSearchParams(search);
      const found = this.entries.filter(
        ({ entry }) =>
          entry.title
            .toLowerCase()
            .includes((params.get('q') ?? '').toLowerCase()) &&
          (!params.get('tag') || entry.tags.includes(params.get('tag')!)) &&
          (params.get('author') !== 'bots' || entry.author.type === 'bot'),
      );
      const offset = Number(params.get('offset'));
      return [
        200,
        {
          summary: {
            totalCount: this.entries.length,
            peopleCount: this.entries.length,
            botCount: 0,
            alwaysTokens: this.alwaysTokens,
            alwaysTokenLimit: 2000,
            maxEntries: 500,
            botPolicy: this.policy,
            openSuggestions: this.suggestions.length,
          },
          entries: found.slice(offset, offset + 50).map(({ entry }) => entry),
          filteredCount: found.length,
          tags: ['ops'],
        },
      ];
    }
    if (call.method === 'GET' && path === `${KB}/suggestions`) {
      return [200, { suggestions: this.suggestions }];
    }
    const entry = this.entries.find(
      (item) => path === `${KB}/${item.entry.id}`,
    );
    if (call.method === 'GET' && entry) return [200, entry];
    return [404, { error: { code: 'knowledge.not_found', message: 'gone' } }];
  }

  install() {
    vi.stubGlobal(
      'fetch',
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const call: Call = {
          method: (init?.method ?? 'GET').toUpperCase(),
          path: input instanceof Request ? input.url : input.toString(),
          body:
            typeof init?.body === 'string' ? JSON.parse(init.body) : undefined,
        };
        this.calls.push(call);
        const [status, body] = this.answer(call);
        return Promise.resolve(
          new Response(body === undefined ? null : JSON.stringify(body), {
            status,
            headers: { 'Content-Type': 'application/json' },
          }),
        );
      }),
    );
  }

  sent(method: string, path: string): Call[] {
    return this.calls.filter(
      (call) => call.method === method && call.path === path,
    );
  }
}

const conflict = (): [number, unknown] => [
  409,
  { error: { code: 'knowledge.version_conflict', message: 'changed' } },
];

function renderUI(ui: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <NextIntlClientProvider locale="en" timeZone="UTC" messages={enMessages}>
        {ui}
      </NextIntlClientProvider>
    </QueryClientProvider>,
  );
}

function Page({
  role = 'owner',
  entry = null,
}: {
  role?: WorkspaceRole;
  entry?: string | null;
}) {
  const [entryId, setEntryId] = useState<string | null>(entry);
  return (
    <KnowledgeView
      workspaceId="ws-1"
      workspaceName="dunkel.Tech"
      role={role}
      entryId={entryId}
      onSelect={setEntryId}
    />
  );
}

describe('workspace knowledge', () => {
  let api: FakeAPI;

  beforeEach(() => {
    setAccessToken('jwt-knowledge-test');
    api = new FakeAPI();
    api.entries = [
      detail('a', { mode: 'always', title: 'Deploys' }),
      detail('b', { title: 'Mail', author: atlas }),
    ];
    api.install();
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it('lists entries, opens the first one and follows a selection', async () => {
    api.entries[1] = detail(
      'b',
      { title: 'Mail', author: atlas, version: 3, approvedBy: jan },
      {
        content: 'Use `dt_cron`.\n\n- Start at 2 s\n\n<img src=x onerror=1>',
        readers: [atlas],
        history: [
          {
            version: 3,
            action: 'edited',
            changedFields: ['title', 'content'],
            author: { type: 'bot', id: 'b-gone' },
            approvedBy: { type: 'user', id: 'u-gone' },
            createdAt: '2026-12-03T08:00:00Z',
          },
        ],
      },
    );
    renderUI(<Page />);
    expect(
      await screen.findByRole('heading', { level: 2, name: 'Deploys' }),
    ).toBeInTheDocument();
    expect(
      screen.getByText('This entry is in every prompt of every bot.'),
    ).toBeInTheDocument();
    expect(screen.getByRole('progressbar')).toHaveAttribute(
      'aria-valuenow',
      '145',
    );

    fireEvent.click(screen.getByRole('button', { name: /^Mail/ }));
    expect(
      await screen.findByRole('heading', { level: 2, name: 'Mail' }),
    ).toBeInTheDocument();
    expect(screen.getByText('dt_cron').tagName).toBe('CODE');
    expect(document.querySelector('img[src="x"]')).toBeNull();
    // Authors who are gone still have a readable name.
    expect(
      screen.getByText('Changed the title, text, approved by Former member'),
    ).toBeInTheDocument();
    expect(screen.getByText(/Deleted bot/)).toBeInTheDocument();
  });

  it('sends the filters to the API and explains an empty result', async () => {
    renderUI(<Page />);
    await screen.findByRole('heading', { level: 2, name: 'Deploys' });
    fireEvent.change(screen.getByRole('searchbox'), {
      target: { value: 'nothing like this' },
    });
    expect(
      await screen.findByText('Nothing matches your search.'),
    ).toBeInTheDocument();
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: '' } });
    fireEvent.click(
      await screen.findByRole('button', { name: 'Show entries tagged ops' }),
    );
    expect(
      await screen.findByRole('button', { name: 'Remove the tag filter ops' }),
    ).toBeInTheDocument();
    await waitFor(() =>
      expect(api.calls.some((call) => call.path.includes('tag=ops'))).toBe(
        true,
      ),
    );
    fireEvent.click(screen.getByRole('button', { name: /^By bots/ }));
    await waitFor(() =>
      expect(api.calls.some((call) => call.path.includes('author=bots'))).toBe(
        true,
      ),
    );
  });

  it('loads further pages of a long list', async () => {
    api.entries = Array.from({ length: 60 }, (_, i) => detail(`n${i}`));
    renderUI(<Page />);
    const list = await screen.findByRole('region', { name: 'Entries' });
    await within(list).findByRole('button', { name: /Entry n0/ });
    expect(
      within(list).queryByRole('button', { name: /Entry n55/ }),
    ).toBeNull();
    fireEvent.click(within(list).getByRole('button', { name: 'Show more' }));
    expect(
      await within(list).findByRole('button', { name: /Entry n55/ }),
    ).toBeInTheDocument();
    expect(
      within(list).queryByRole('button', { name: 'Show more' }),
    ).toBeNull();
  });

  it('creates an entry and shows what the server refused', async () => {
    let refused = true;
    api.overrides[`POST ${KB}`] = () => {
      if (refused) {
        refused = false;
        return [
          400,
          { error: { code: 'knowledge.secret_rejected', message: 'secret' } },
        ];
      }
      const created = detail('c', { title: 'VPN' });
      api.entries.push(created);
      return [201, created];
    };
    renderUI(<Page />);
    await screen.findByRole('heading', { level: 2, name: 'Deploys' });
    fireEvent.click(screen.getByRole('button', { name: 'New entry' }));
    const save = screen.getByRole('button', { name: 'Save entry' });
    expect(save).toBeDisabled();
    fireEvent.change(screen.getByLabelText('Title'), {
      target: { value: ' VPN ' },
    });
    expect(save).toBeDisabled();
    fireEvent.change(screen.getByLabelText('What should they know?'), {
      target: { value: 'glpat-secret' },
    });
    fireEvent.change(screen.getByLabelText('Tags'), {
      target: { value: '#Net, net,, ops' },
    });
    fireEvent.click(save);
    expect(
      await screen.findByText(/looks like an access token/),
    ).toBeInTheDocument();
    expect(screen.getByLabelText('What should they know?')).toHaveValue(
      'glpat-secret',
    );

    fireEvent.click(screen.getByRole('button', { name: 'Save entry' }));
    expect(
      await screen.findByRole('heading', { level: 2, name: 'VPN' }),
    ).toBeInTheDocument();
    expect(
      screen.getByText('Saved. Bots use this from their next turn.'),
    ).toBeInTheDocument();
    expect(api.sent('POST', KB).at(-1)?.body).toEqual({
      title: 'VPN',
      content: 'glpat-secret',
      tags: ['net', 'ops'],
      mode: 'on_demand',
    });
  });

  it('keeps the draft when someone else saved first', async () => {
    let current = 1;
    api.overrides[`PATCH ${KB}/a`] = () => {
      const sent = api.sent('PATCH', `${KB}/a`).at(-1)?.body as {
        version: number;
        content: string;
      };
      if (sent.version !== current) return conflict();
      const saved = detail(
        'a',
        { title: 'Deploys', version: 3 },
        { content: sent.content },
      );
      api.entries[0] = saved;
      return [200, saved];
    };
    renderUI(<Page entry="a" />);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
    fireEvent.change(screen.getByLabelText('What should they know?'), {
      target: { value: 'My version.' },
    });
    current = 2;
    api.entries[0] = detail(
      'a',
      { title: 'Deploys', version: 2 },
      { content: 'Their version.' },
    );
    fireEvent.click(screen.getByRole('button', { name: 'Save entry' }));

    expect(
      await screen.findByText('Someone else saved this entry first'),
    ).toBeInTheDocument();
    const diff = await screen.findByRole('region', {
      name: 'New version compared with your text',
    });
    expect(diff).toHaveTextContent('Removed: Their version.');
    expect(diff).toHaveTextContent('Added: My version.');
    expect(screen.getByLabelText('What should they know?')).toHaveValue(
      'My version.',
    );
    fireEvent.click(screen.getByRole('button', { name: 'Save my version' }));
    expect(await screen.findByText('My version.')).toBeInTheDocument();
    expect(
      api
        .sent('PATCH', `${KB}/a`)
        .map((call) => (call.body as { version: number }).version),
    ).toEqual([1, 2]);
  });

  it('asks before it drops an unsaved draft', async () => {
    renderUI(<Page entry="a" />);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
    fireEvent.change(screen.getByLabelText('Title'), {
      target: { value: 'Changed' },
    });
    fireEvent.click(screen.getByRole('button', { name: /^Mail/ }));
    const dialog = await screen.findByRole('dialog', {
      name: 'Discard your changes?',
    });
    fireEvent.click(
      within(dialog).getByRole('button', { name: 'Keep editing' }),
    );
    expect(screen.getByLabelText('Title')).toHaveValue('Changed');
    fireEvent.click(screen.getByRole('button', { name: /^Mail/ }));
    fireEvent.click(
      await screen.findByRole('button', { name: 'Discard my changes' }),
    );
    expect(
      await screen.findByRole('heading', { level: 2, name: 'Mail' }),
    ).toBeInTheDocument();
  });

  it('offers each role only what the API allows', async () => {
    const expected: Record<WorkspaceRole, [boolean, boolean]> = {
      owner: [true, true],
      admin: [true, true],
      member: [true, false],
      viewer: [false, false],
    };
    for (const role of Object.keys(expected) as WorkspaceRole[]) {
      const [write, manage] = expected[role];
      expect(canWriteKnowledge(role)).toBe(write);
      expect(canManageKnowledge(role)).toBe(manage);
      api.entries = [
        detail('b', { title: 'Mail' }, { canEdit: write, canDelete: manage }),
      ];
      renderUI(<Page role={role} />);
      await screen.findByRole('heading', { level: 2, name: 'Mail' });
      const button = (name: string) => screen.queryByRole('button', { name });
      expect(Boolean(button('New entry'))).toBe(write);
      expect(Boolean(button('Edit'))).toBe(write);
      expect(Boolean(button('Delete entry'))).toBe(manage);
      if (write) {
        fireEvent.click(button('New entry')!);
        const always = screen.getByRole('radio', { name: /^Always/ });
        expect(always.hasAttribute('disabled')).toBe(!manage);
        expect(
          Boolean(screen.queryByText(/Only owners and admins can do this/)),
        ).toBe(!manage);
      }
      cleanup();
    }
    expect(canWriteKnowledge(undefined)).toBe(false);
    expect(canManageKnowledge(undefined)).toBe(false);
  });

  it('shows an older version and restores it', async () => {
    api.entries[0] = detail(
      'a',
      { title: 'Deploys', version: 2 },
      {
        history: [2, 1].map((version) => ({
          version,
          action: version === 1 ? 'created' : 'edited',
          changedFields: version === 1 ? [] : ['content'],
          author: jan,
          createdAt: '2026-12-01T08:00:00Z',
        })),
      },
    );
    api.overrides[`GET ${KB}/a/revisions/1`] = () => [
      200,
      {
        version: 1,
        title: 'Deploys',
        content: 'The old text.',
        tags: [],
        mode: 'on_demand',
        createdAt: '2026-12-01T08:00:00Z',
      },
    ];
    api.overrides[`POST ${KB}/a/restore`] = () => [200, api.entries[0]];
    renderUI(<Page entry="a" />);
    fireEvent.click(
      await screen.findByRole('button', { name: 'Show version 1' }),
    );
    expect(screen.queryByRole('button', { name: 'Show version 2' })).toBeNull();
    expect(await screen.findByText('The old text.')).toBeInTheDocument();
    fireEvent.click(
      screen.getByRole('button', { name: 'Restore this version' }),
    );
    await waitFor(() =>
      expect(api.sent('POST', `${KB}/a/restore`)[0]?.body).toEqual({
        version: 2,
        restoreVersion: 1,
      }),
    );
  });

  it('deletes only after a confirmation', async () => {
    api.overrides[`DELETE ${KB}/a`] = () => {
      api.entries = api.entries.slice(1);
      return [204, undefined];
    };
    renderUI(<Page entry="a" />);
    fireEvent.click(
      await screen.findByRole('button', { name: 'Delete entry' }),
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Keep' }));
    expect(api.sent('DELETE', `${KB}/a`)).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: 'Delete entry' }));
    fireEvent.click(
      await screen.findByRole('button', { name: 'Delete for everyone' }),
    );
    expect(
      await screen.findByText('Deleted. Bots no longer find this entry.'),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole('heading', { level: 2, name: 'Mail' }),
    ).toBeInTheDocument();
  });

  it('handles an empty workspace, a deleted entry and a failed request', async () => {
    renderUI(<Page entry="gone" />);
    expect(
      await screen.findByText('This entry was deleted.'),
    ).toBeInTheDocument();
    cleanup();

    api.entries = [];
    renderUI(<Page />);
    expect(
      await screen.findByText(
        'Write down the first thing your bots should know',
      ),
    ).toBeInTheDocument();
    cleanup();

    api.overrides[`GET ${KB}`] = () => [
      500,
      { error: { code: 'internal_error', message: 'db password leaked' } },
    ];
    renderUI(<Page />);
    expect(
      await screen.findByText('The knowledge base could not be loaded.'),
    ).toBeInTheDocument();
    expect(screen.queryByText(/password/)).toBeNull();
    delete api.overrides[`GET ${KB}`];
    api.entries = [detail('a', { title: 'Deploys' })];
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(
      await screen.findByRole('heading', { level: 2, name: 'Deploys' }),
    ).toBeInTheDocument();
  });

  it('warns when the always budget is almost full', async () => {
    api.alwaysTokens = 1700;
    renderUI(<Page />);
    expect(await screen.findByText(/^Almost full/)).toBeInTheDocument();
  });

  it('approves a change with the version that was compared, then undoes it', async () => {
    api.suggestions = [suggestion()];
    const done = suggestion({ status: 'approved', decidedBy: jan });
    api.overrides[`POST ${KB}/suggestions/s-1/approve`] = () => {
      api.suggestions = [];
      return [200, done];
    };
    api.overrides[`POST ${KB}/suggestions/s-1/undo`] = () => {
      api.suggestions = [suggestion()];
      return [200, suggestion()];
    };
    renderUI(<KnowledgeSuggestionsView workspaceId="ws-1" role="member" />);
    const card = await screen.findByRole('article');
    expect(card).toHaveTextContent('Removed: Wait 2 s.');
    expect(card).toHaveTextContent('Added: Wait 15 s.');
    expect(card).toHaveTextContent('The job failed today.');
    expect(within(card).getByRole('link', { name: '#ops' })).toHaveAttribute(
      'href',
      '/team?group=g-1',
    );
    const apply = within(card).getByRole('button', { name: 'Apply change' });
    fireEvent.click(apply);
    fireEvent.click(apply);
    expect(await screen.findByText(/^Jan approved this/)).toBeInTheDocument();
    expect(api.sent('POST', `${KB}/suggestions/s-1/approve`)).toEqual([
      expect.objectContaining({ body: { entryVersion: 3 } }),
    ]);
    expect(
      screen.getByText('Nothing is waiting for a decision.'),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
    expect(
      await screen.findByRole('button', { name: 'Apply change' }),
    ).toBeInTheDocument();
  });

  it('lets a reviewer correct a new entry and reloads after a conflict', async () => {
    api.suggestions = [
      suggestion({
        isNew: true,
        entry: undefined,
        title: 'New',
        content: '<b>bold</b> text',
        conversationType: 'dm',
        conversationName: undefined,
      }),
    ];
    api.overrides[`POST ${KB}/suggestions/s-1/approve`] = () => [
      409,
      { error: { code: 'knowledge.already_decided', message: 'decided' } },
    ];
    renderUI(<KnowledgeSuggestionsView workspaceId="ws-1" role="owner" />);
    const card = await screen.findByRole('article');
    expect(card.querySelector('b')).toBeNull();
    expect(
      within(card).getByRole('link', { name: 'Your direct messages' }),
    ).toHaveAttribute('href', '/team?dm=b-atlas');
    fireEvent.click(within(card).getByRole('button', { name: 'Edit first' }));
    fireEvent.change(within(card).getByLabelText('Text'), {
      target: { value: ' ' },
    });
    const add = within(card).getByRole('button', { name: 'Add to knowledge' });
    expect(add).toBeDisabled();
    fireEvent.change(within(card).getByLabelText('Text'), {
      target: { value: 'Plain text' },
    });
    const loads = api.sent('GET', `${KB}/suggestions`).length;
    fireEvent.click(add);
    expect(
      await screen.findByText('Someone has already decided this suggestion.'),
    ).toBeInTheDocument();
    expect(api.sent('POST', `${KB}/suggestions/s-1/approve`)[0]?.body).toEqual({
      title: 'New',
      content: 'Plain text',
    });
    await waitFor(() =>
      expect(api.sent('GET', `${KB}/suggestions`).length).toBeGreaterThan(
        loads,
      ),
    );
  });

  it('explains why someone cannot decide', async () => {
    const entry = { ...suggestion().entry!, mode: 'always' as const };
    api.suggestions = [
      suggestion({ canDecide: false, entry }),
      suggestion({ id: 's-2', canDecide: false }),
    ];
    renderUI(<KnowledgeSuggestionsView workspaceId="ws-1" role="viewer" />);
    expect(
      await screen.findByText(/Only owners and admins can change an entry/),
    ).toBeInTheDocument();
    expect(
      screen.getByText('Waiting for someone with write access.'),
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Decline' })).toBeNull();
    for (const radio of screen.getAllByRole('radio')) {
      expect(radio).toBeDisabled();
    }
  });

  it('changes the bot policy for owners and admins', async () => {
    api.overrides[`PUT ${KB}/policy`] = () => {
      api.policy = 'add_new';
      return [204, undefined];
    };
    renderUI(<KnowledgeSuggestionsView workspaceId="ws-1" role="admin" />);
    const addNew = await screen.findByRole('radio', {
      name: /Add new entries directly/,
    });
    await waitFor(() => expect(addNew).toBeEnabled());
    fireEvent.click(addNew);
    await waitFor(() => expect(addNew).toBeChecked());
    expect(api.sent('PUT', `${KB}/policy`)[0]?.body).toEqual({
      botPolicy: 'add_new',
    });
  });

  it('shows the suggestion and the entries a bot has read in the chat', async () => {
    const refreshHistory = vi.fn(() => Promise.resolve());
    const row = (message: Partial<ToolChatMessage>) => (
      <ChatTranscriptRow
        message={{
          id: 'm-1',
          position: 1,
          senderType: 'bot',
          senderBotId: atlas.id,
          kind: 'text',
          content: '',
          createdAt: '2026-12-17T14:46:00Z',
          ...message,
        }}
        workspaceId="ws-1"
        role="member"
        secretControl={{
          busyRequestId: null,
          requestError: null,
          openModal: vi.fn(),
          openTakeover: vi.fn(),
          deny: vi.fn(),
        }}
        canManageMemory={() => false}
        refreshHistory={refreshHistory}
        toolTurnsAfter={null}
        renderMessage={() => <p>{message.content}</p>}
      />
    );
    api.overrides[`POST ${KB}/suggestions/s-1/decline`] = () => [
      200,
      suggestion({ status: 'declined', decidedBy: jan }),
    ];
    renderUI(
      <>
        {row({
          kind: 'knowledge_suggestion',
          knowledgeSuggestion: suggestion(),
        })}
        {row({ kind: 'knowledge_suggestion' })}
        {row({
          content: 'Wait 15 s.',
          knowledgeReads: [{ entryId: 'a', title: 'Mail' }],
        })}
      </>,
    );
    expect(
      screen.getByText('This suggestion was removed together with its entry.'),
    ).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Read Mail' })).toHaveAttribute(
      'href',
      '/knowledge?entry=a',
    );
    fireEvent.click(screen.getByRole('button', { name: 'Decline' }));
    await waitFor(() => expect(refreshHistory).toHaveBeenCalledOnce());
  });

  it('names the tools and compares texts', () => {
    expect(
      ['knowledge_search', 'knowledge_read', 'knowledge_suggest'].map(
        (name) =>
          describeToolMessage(
            'tool',
            `mcp__botbox-memory__${name}\n{"query":"x"}`,
          )?.key,
      ),
    ).toEqual([
      'toolKnowledgeSearch',
      'toolKnowledgeRead',
      'toolKnowledgeSuggest',
    ]);
    expect(
      diffLines('a\nb\nc', 'a\nx\nc\nd').map((l) => `${l.type} ${l.text}`),
    ).toEqual(['same a', 'removed b', 'added x', 'same c', 'added d']);
    expect(diffLines('same', 'same')).toEqual([{ type: 'same', text: 'same' }]);
    expect(parseTags(' #Ops, ops ,, Mail')).toEqual(['ops', 'mail']);
  });
});
