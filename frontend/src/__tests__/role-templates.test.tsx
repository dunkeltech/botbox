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
import { type ReactNode, useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { BotBuilderForm } from '@/components/bots/BotBuilderForm';
import { RoleTemplatesPanel } from '@/components/roles/RoleTemplatesPanel';
import {
  composeRole,
  countChars,
  type RoleTemplate,
} from '@/components/roles/useRoleTemplates';
import { setAccessToken } from '@/lib/api-client';
import { canManageRoleTemplates } from '@/lib/rbac';
import type { Bot, WorkspaceRole, WorkspaceSummary } from '@/types/api';
import messages from '../../messages/en.json';

vi.mock('next/navigation', () => ({ useRouter: () => ({ push: vi.fn() }) }));
vi.mock('@/context/AuthContext', () => ({
  useAuth: () => ({ user: { id: 'me' } }),
}));

const copy = messages.roleTemplates;
const workspace: WorkspaceSummary = {
  id: 'ws',
  name: 'Team',
  slug: 'team',
  defaultDriver: 'docker',
  defaultLocale: 'en',
  role: 'owner',
  createdAt: '',
};

function makeBot(id: string, name: string, changes: Partial<Bot> = {}): Bot {
  return {
    id,
    workspaceId: 'ws',
    ownerUserId: 'me',
    name,
    description: '',
    roleAddition: '',
    avatarSeed: id,
    llmMode: 'cli',
    llmProvider: 'openai',
    llmModel: 'fixture',
    driverType: 'docker',
    replyLanguage: 'en',
    turnTimeoutMinutes: 10,
    status: 'idle',
    mood: 'idle',
    createdAt: '',
    updatedAt: '',
    ...changes,
  };
}

let templates: RoleTemplate[];
let bots: Bot[];
let calls: { method: string; path: string; body: unknown }[];
let failures: Record<string, { status: number; code: string }>;

function template(id: string, name: string, content: string): RoleTemplate {
  return {
    id,
    name,
    content,
    version: 3,
    updatedAt: '2026-12-15T10:00:00Z',
    updatedByName: 'Jan',
    bots: bots
      .filter((bot) => bot.roleTemplateId === id)
      .map((bot) => ({
        id: bot.id,
        name: bot.name,
        avatarSeed: bot.avatarSeed,
        roleAddition: bot.roleAddition ?? '',
      })),
  };
}

function json(status: number, body: unknown) {
  return new Response(status === 204 ? null : JSON.stringify(body), { status });
}

beforeEach(() => {
  bots = [
    makeBot('b-atlas', 'Atlas', {
      roleTemplateId: 't-odoo',
      roleAddition: 'Own IMAP.',
      description: 'Build modules.\n\nOwn IMAP.',
    }),
    makeBot('b-kobold', 'Kobold', {
      roleTemplateId: 't-ops',
      description: 'Watch servers.',
    }),
    makeBot('b-quarz', 'Quarz', { description: 'My own text' }),
    makeBot('b-pixel', 'Pixel', { ownerUserId: 'somebody-else' }),
  ];
  templates = [
    template('t-odoo', 'Odoo developer', 'Build modules.'),
    template('t-ops', 'Server operations', 'Watch servers.'),
  ];
  calls = [];
  failures = {};
  setAccessToken('token');
  vi.stubGlobal(
    'fetch',
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = (
        input instanceof Request ? input.url : input.toString()
      ).replace('/api/workspaces/ws', '');
      const method = init?.method ?? 'GET';
      const body: unknown =
        typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
      if (method !== 'GET') calls.push({ method, path, body });
      const failure = failures[`${method} ${path}`];
      if (failure) {
        return Promise.resolve(
          json(failure.status, { error: { code: failure.code, message: 'x' } }),
        );
      }
      if (path === '/role-templates' && method === 'GET')
        return Promise.resolve(json(200, { templates }));
      if (path === '/role-templates' && method === 'POST') {
        const created = {
          ...template('t-new', '', ''),
          ...(body as object),
        };
        templates = [...templates, created];
        return Promise.resolve(json(201, created));
      }
      if (path === '/bots') return Promise.resolve(json(200, { bots }));
      if (path.startsWith('/bots/') && method === 'PATCH')
        return Promise.resolve(json(200, { ...bots[0], ...(body as object) }));
      if (path.startsWith('/role-templates/') && method === 'PATCH')
        return Promise.resolve(json(200, templates[0]));
      if (method !== 'GET') return Promise.resolve(json(204, null));
      return Promise.resolve(json(200, { prices: [], endpoints: [] }));
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  setAccessToken(null);
});

function show(children: ReactNode) {
  return render(
    <NextIntlClientProvider locale="en" messages={messages} timeZone="UTC">
      <QueryClientProvider client={new QueryClient()}>
        {children}
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

function Panel({ role }: { role: WorkspaceRole }) {
  const [id, setId] = useState<string | null>(null);
  return (
    <RoleTemplatesPanel
      workspaceId="ws"
      role={role}
      templateId={id}
      onSelect={setId}
    />
  );
}

const button = (name: string | RegExp) => screen.getByRole('button', { name });

describe('role template helpers', () => {
  it('composes and counts like the backend', () => {
    expect(composeRole('A', ' \n')).toBe('A');
    expect(composeRole('A', ' b ')).toBe('A\n\nb');
    expect(countChars('ä🤖')).toBe(2);
  });

  it.each([
    ['owner', true],
    ['admin', true],
    ['member', false],
    ['viewer', false],
  ] as const)('%s may manage templates: %s', (role, allowed) => {
    expect(canManageRoleTemplates(role)).toBe(allowed);
  });
});

describe('role templates settings', () => {
  it('shows the bots of a template and switches templates', async () => {
    show(<Panel role="owner" />);
    await screen.findByRole('heading', { name: 'Odoo developer' });
    expect(screen.getByText(copy.withAddition)).toBeVisible();
    fireEvent.click(button(/^Server operations/));
    await screen.findByRole('heading', { name: 'Server operations' });
    expect(screen.getByRole('link', { name: /Kobold/ })).toHaveAttribute(
      'href',
      '/bots/b-kobold/settings',
    );
  });

  it('creates a template and rejects blank input', async () => {
    show(<Panel role="admin" />);
    await screen.findByRole('heading', { name: 'Odoo developer' });
    fireEvent.click(button(copy.newTemplate));
    expect(button(copy.save)).toBeDisabled();
    fireEvent.change(screen.getByLabelText(copy.nameLabel), {
      target: { value: '  Reviewer ' },
    });
    fireEvent.change(screen.getByLabelText(copy.contentLabel), {
      target: { value: '   ' },
    });
    expect(button(copy.save)).toBeDisabled();
    fireEvent.change(screen.getByLabelText(copy.contentLabel), {
      target: { value: 'Review.' },
    });
    fireEvent.click(button(copy.save));
    await screen.findByRole('heading', { name: 'Reviewer' });
    expect(calls).toEqual([
      {
        method: 'POST',
        path: '/role-templates',
        body: { name: 'Reviewer', content: 'Review.' },
      },
    ]);
  });

  it('names the affected bots and keeps the draft after a conflict', async () => {
    failures['PATCH /role-templates/t-odoo'] = {
      status: 409,
      code: 'role_template.version_conflict',
    };
    show(<Panel role="owner" />);
    await screen.findByRole('heading', { name: 'Odoo developer' });
    fireEvent.click(button(copy.edit));
    expect(
      screen.getByText('This changes the role of Atlas from its next turn.'),
    ).toBeVisible();
    const text = screen.getByLabelText(copy.contentLabel);
    fireEvent.change(text, { target: { value: 'Test first.' } });
    fireEvent.click(button(copy.save));
    expect(
      await screen.findByText(messages.errors.roleTemplateVersionConflict),
    ).toBeVisible();
    expect(text).toHaveValue('Test first.');
    expect(calls[0]?.body).toEqual({
      name: 'Odoo developer',
      content: 'Test first.',
      version: 3,
    });
  });

  it('blocks a text that is too long together with an addition', async () => {
    show(<Panel role="owner" />);
    await screen.findByRole('heading', { name: 'Odoo developer' });
    fireEvent.click(button(copy.edit));
    fireEvent.change(screen.getByLabelText(copy.contentLabel), {
      target: { value: 'x'.repeat(3995) },
    });
    expect(screen.getByRole('alert')).toHaveTextContent('Atlas');
    expect(button(copy.save)).toBeDisabled();
  });

  it('assigns bots, warns about replaced roles and sends only changes', async () => {
    show(<Panel role="member" />);
    await screen.findByRole('heading', { name: 'Odoo developer' });
    fireEvent.click(button(copy.assignBots));
    const dialog = within(await screen.findByRole('dialog'));
    const quarz = await dialog.findByRole('checkbox', { name: 'Quarz' });
    expect(quarz).toHaveAccessibleDescription(copy.noteOwn);
    fireEvent.click(quarz);
    expect(quarz).toHaveAccessibleDescription(
      'Replaces the role text written for Quarz',
    );
    const kobold = dialog.getByRole('checkbox', { name: 'Kobold' });
    expect(kobold).toHaveAccessibleDescription('Has Server operations');
    fireEvent.click(kobold);
    expect(kobold).toHaveAccessibleDescription('Replaces Server operations');
    fireEvent.click(kobold);
    const atlas = dialog.getByRole('checkbox', { name: 'Atlas' });
    fireEvent.click(atlas);
    expect(atlas).toHaveAccessibleDescription(copy.noteLoses);
    // A member cannot change the bot of somebody else.
    expect(dialog.getByRole('checkbox', { name: 'Pixel' })).toBeDisabled();
    fireEvent.click(dialog.getByRole('button', { name: copy.saveAssignment }));
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument(),
    );
    expect(calls).toEqual([
      {
        method: 'POST',
        path: '/role-templates/t-odoo/assignments',
        body: { assign: ['b-quarz'], unassign: ['b-atlas'] },
      },
    ]);
  });

  it('keeps the dialog open when the assignment fails', async () => {
    failures['POST /role-templates/t-odoo/assignments'] = {
      status: 409,
      code: 'role_template.role_too_long',
    };
    show(<Panel role="owner" />);
    await screen.findByRole('heading', { name: 'Odoo developer' });
    fireEvent.click(button(copy.assignBots));
    const dialog = within(await screen.findByRole('dialog'));
    const quarz = await dialog.findByRole('checkbox', { name: 'Quarz' });
    fireEvent.click(quarz);
    fireEvent.click(dialog.getByRole('button', { name: copy.saveAssignment }));
    expect(
      await dialog.findByText(messages.errors.roleTemplateRoleTooLong),
    ).toBeVisible();
    expect(quarz).toBeChecked();
  });

  it('explains what a deletion does before it deletes', async () => {
    show(<Panel role="owner" />);
    await screen.findByRole('heading', { name: 'Odoo developer' });
    fireEvent.click(button(copy.deleteTemplate));
    const dialog = within(await screen.findByRole('dialog'));
    expect(
      dialog.getByText(/^Atlas keeps this text as its own role/),
    ).toBeVisible();
    expect(calls).toEqual([]);
    fireEvent.click(dialog.getByRole('button', { name: copy.deleteTemplate }));
    await waitFor(() =>
      expect(calls).toEqual([
        { method: 'DELETE', path: '/role-templates/t-odoo', body: undefined },
      ]),
    );
  });

  it.each(['member', 'viewer'] as const)(
    'offers no template changes to a %s',
    async (role) => {
      show(<Panel role={role} />);
      await screen.findByRole('heading', { name: 'Odoo developer' });
      for (const name of [copy.newTemplate, copy.edit, copy.deleteTemplate]) {
        expect(screen.queryByRole('button', { name })).not.toBeInTheDocument();
      }
      expect(
        screen.queryAllByRole('button', { name: copy.assignBots }),
      ).toHaveLength(role === 'member' ? 1 : 0);
    },
  );

  it('shows an empty state and a load error', async () => {
    templates = [];
    const first = show(<Panel role="owner" />);
    expect(await screen.findByText(copy.empty)).toBeVisible();
    first.unmount();
    failures['GET /role-templates'] = { status: 500, code: 'internal_error' };
    show(<Panel role="owner" />);
    expect(await screen.findByText(copy.loadFailed)).toBeVisible();
  });
});

describe('role of a bot', () => {
  const form = (bot: Bot, role: WorkspaceRole = 'owner') =>
    show(
      <BotBuilderForm
        mode="edit"
        workspace={{ ...workspace, role }}
        bot={bot}
      />,
    );
  const saveBot = () => fireEvent.click(button(messages.builder.saveSubmit));

  it('saves the template and the addition without a description', async () => {
    form(bots[0] as Bot);
    expect(await screen.findByText('Build modules.')).toBeVisible();
    expect(screen.getByLabelText(copy.templateLabel)).toHaveValue('t-odoo');
    fireEvent.change(screen.getByLabelText('Only for Atlas (optional)'), {
      target: { value: ' Own mail. ' },
    });
    saveBot();
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]?.body).toMatchObject({
      roleTemplateId: 't-odoo',
      roleAddition: 'Own mail.',
    });
    expect(calls[0]?.body).not.toHaveProperty('description');
  });

  it('copies the complete role when the bot gets its own text', async () => {
    form(bots[0] as Bot);
    await screen.findByText('Build modules.');
    fireEvent.click(button(copy.ownText));
    expect(
      screen.getByText(/^This is now a copy of Odoo developer/),
    ).toBeVisible();
    expect(
      screen.getByLabelText(messages.builder.descriptionLabel),
    ).toHaveValue('Build modules.\n\nOwn IMAP.');
    saveBot();
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]?.body).toMatchObject({
      description: 'Build modules.\n\nOwn IMAP.',
      clearRoleTemplate: true,
    });
    expect(calls[0]?.body).not.toHaveProperty('roleTemplateId');
  });

  it('turns an own text into a template without saving the bot', async () => {
    form(bots[2] as Bot);
    fireEvent.click(
      await screen.findByRole('button', { name: copy.saveAsTemplate }),
    );
    const name = screen.getByLabelText(copy.nameLabel);
    expect(button(copy.createAndUse)).toBeDisabled();
    fireEvent.change(name, { target: { value: 'Quality' } });
    fireEvent.keyDown(name, { key: 'Enter' });
    expect(await screen.findByLabelText(copy.templateLabel)).toHaveValue(
      't-new',
    );
    expect(calls).toEqual([
      {
        method: 'POST',
        path: '/role-templates',
        body: { name: 'Quality', content: 'My own text' },
      },
    ]);
  });

  it('reports a taken template name and keeps the own text', async () => {
    failures['POST /role-templates'] = {
      status: 409,
      code: 'role_template.name_taken',
    };
    form(bots[2] as Bot);
    fireEvent.click(
      await screen.findByRole('button', { name: copy.saveAsTemplate }),
    );
    fireEvent.change(screen.getByLabelText(copy.nameLabel), {
      target: { value: 'Odoo developer' },
    });
    fireEvent.click(button(copy.createAndUse));
    expect(
      await screen.findByText(messages.errors.roleTemplateNameTaken),
    ).toBeVisible();
    expect(
      screen.getByLabelText(messages.builder.descriptionLabel),
    ).toHaveValue('My own text');
  });

  it('hides the choice without templates and from viewers', async () => {
    templates = [];
    const first = form(bots[2] as Bot);
    await screen.findByRole('button', { name: copy.saveAsTemplate });
    expect(
      screen.queryByRole('button', { name: copy.fromTemplate }),
    ).not.toBeInTheDocument();
    first.unmount();
    templates = [template('t-odoo', 'Odoo developer', 'Build modules.')];
    form(bots[0] as Bot, 'viewer');
    await screen.findByText('Build modules.');
    expect(screen.getByLabelText(copy.templateLabel)).toBeDisabled();
    expect(
      screen.queryByRole('button', { name: copy.ownText }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole('link', { name: copy.editTemplate }),
    ).not.toBeInTheDocument();
  });
});
