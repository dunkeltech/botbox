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
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { BuildCard } from '@/components/builds/BuildCard';
import { BuildLineWizard } from '@/components/builds/BuildLineWizard';
import { BuildRunView } from '@/components/builds/BuildRunView';
import { BuildsView } from '@/components/builds/BuildsView';
import {
  type BuildLine,
  type BuildRun,
  canManageLine,
  chatName,
  randomName,
  seedFor,
  templateWorkflow,
} from '@/components/builds/useBuilds';
import { TeamSidebar } from '@/components/team/TeamSidebar';
import { setAccessToken } from '@/lib/api-client';
import messages from '../../messages/en.json';

const push = vi.fn();
vi.mock('next/navigation', () => ({
  useRouter: () => ({ push }),
  usePathname: () => '/builds',
}));

let calls: { method: string; path: string; body: unknown }[];
let routes: Record<string, unknown>;
let failures: Record<string, { status: number; code: string }>;

function json(status: number, body: unknown) {
  return new Response(status === 204 ? null : JSON.stringify(body), { status });
}

const line: BuildLine = {
  id: 'line-1',
  name: 'Feature delivery',
  gitProvider: 'gitlab',
  gitOrigin: 'https://gitlab.com:443',
  projectPath: 'odoo/addons',
  gitTokenSecretId: 'sec-1',
  conversationId: 'chat-1',
  leadBotId: 'b-atlas',
  createdByUserId: 'me',
  runTimeLimitMinutes: 480,
  maxParallelRuns: 2,
  version: 3,
  ready: true,
  updatedAt: '2026-12-18T09:00:00Z',
  roles: [
    {
      key: 'lead',
      name: 'Lead',
      bots: [{ id: 'b-atlas', name: 'Atlas', avatarSeed: 'atlas' }],
    },
    {
      key: 'developer',
      name: 'Developer',
      bots: [{ id: 'b-nimbus', name: 'Nimbus', avatarSeed: 'nimbus' }],
    },
  ],
  steps: [
    {
      key: 'build',
      name: 'Build',
      kind: 'bot',
      role: 'developer',
      instructions: 'Build.',
      gates: [
        { type: 'merge_request_open' },
        { type: 'ci_jobs', jobs: ['test'] },
      ],
      onFail: 'build',
      maxAttempts: 3,
    },
    {
      key: 'merge',
      name: 'Merge',
      kind: 'merge',
      instructions: '',
      gates: [{ type: 'human_approval' }],
      onFail: 'build',
      maxAttempts: 1,
    },
  ],
};

function run(changes: Partial<BuildRun> = {}): BuildRun {
  return {
    id: 'run-1',
    lineId: 'line-1',
    lineName: 'Feature delivery',
    issueNumber: 482,
    issueTitle: 'Export invoices as CSV',
    issueUrl: 'https://gitlab.com/odoo/addons/-/issues/482',
    status: 'waiting',
    waitReason: 'approval',
    stepKey: 'merge',
    stepName: 'Merge',
    createdAt: '2026-12-18T09:00:00Z',
    conversationId: 'chat-1',
    mergeRequest: 7,
    mergeRequestUrl: 'https://gitlab.com/odoo/addons/-/merge_requests/7',
    headSha: 'aaaaaaaabbbb',
    spentMicros: 9_400_000,
    budgetMicros: 25_000_000,
    timeLimitMinutes: 480,
    canManage: true,
    canDecide: true,
    steps: [
      {
        key: 'build',
        name: 'Build',
        kind: 'bot',
        roleName: 'Developer',
        state: 'done',
        failures: 1,
        maxAttempts: 3,
      },
      {
        key: 'merge',
        name: 'Merge',
        kind: 'merge',
        state: 'current',
        failures: 0,
        maxAttempts: 1,
      },
    ],
    gates: [
      {
        step: 'merge',
        type: 'human_approval',
        status: 'pending',
        detail: 'Waiting for a person to approve.',
        checkedAt: '2026-12-18T09:10:00Z',
      },
      {
        step: 'build',
        type: 'ci_jobs',
        status: 'failed',
        detail: 'CI on aaaaaaaa: test failed.',
        checkedAt: '2026-12-18T09:05:00Z',
      },
    ],
    questions: [
      {
        id: 'q-1',
        botId: 'b-atlas',
        botName: 'Atlas',
        open: true,
        question: 'Comma or semicolon?',
        options: ['Comma', 'Semicolon'],
        createdAt: '2026-12-18T09:01:00Z',
      },
    ],
    decisions: [
      {
        id: 'd-1',
        status: 'pending',
        sha: 'aaaaaaaabbbb',
        createdAt: '2026-12-18T09:10:00Z',
      },
    ],
    events: [
      {
        actor: 'bot.Box',
        text: 'started the run',
        createdAt: '2026-12-18T09:00:00Z',
      },
    ],
    bots: [
      {
        id: 'b-atlas',
        name: 'Atlas',
        avatarSeed: 'atlas',
        role: 'Lead',
        working: false,
      },
    ],
    results: [
      {
        step: 'build',
        botId: 'b-nimbus',
        kind: 'result',
        summary: 'Built the export.',
        mergeRequest: 7,
        createdAt: '2026-12-18T09:03:00Z',
      },
    ],
    parts: [],
    ...changes,
  };
}

beforeEach(() => {
  push.mockReset();
  calls = [];
  failures = {};
  routes = {
    'GET /build-lines': { lines: [line] },
    'GET /build-runs': {
      runs: [
        {
          id: 'run-1',
          lineId: 'line-1',
          lineName: 'Feature delivery',
          issueNumber: 482,
          issueTitle: 'Export invoices as CSV',
          issueUrl: 'u',
          status: 'waiting',
          waitReason: 'approval',
          stepKey: 'merge',
          stepName: 'Merge',
          createdAt: '',
        },
        {
          id: 'run-2',
          lineId: 'line-1',
          lineName: 'Feature delivery',
          issueNumber: 479,
          issueTitle: 'Remember the filter',
          issueUrl: 'u',
          status: 'running',
          stepKey: 'build',
          stepName: 'Build',
          createdAt: '',
        },
      ],
    },
    'GET /build-runs/run-1': run(),
    'GET /build-lines/line-1/issues': {
      issues: [
        {
          number: 484,
          title: 'Show delivery date',
          url: 'u',
          labels: ['feature'],
        },
      ],
    },
    'GET /bots': { bots: [] },
    'GET /members': {
      members: [
        {
          workspaceId: 'ws',
          userId: 'me',
          email: 'me@x',
          displayName: 'Jan',
          locale: 'en',
          role: 'owner',
          roleDescription: '',
          joinedAt: '',
        },
        {
          workspaceId: 'ws',
          userId: 'mara',
          email: 'm@x',
          displayName: 'Mara',
          locale: 'en',
          role: 'member',
          roleDescription: 'Releases',
          joinedAt: '',
        },
      ],
    },
    'GET /model-prices': {
      prices: [
        {
          provider: 'anthropic',
          model: 'claude-sonnet',
          inputMicrosPerMillion: 1,
          outputMicrosPerMillion: 1,
          cacheMicrosPerMillion: 1,
        },
        {
          provider: 'openai-compatible',
          model: 'local',
          inputMicrosPerMillion: 0,
          outputMicrosPerMillion: 0,
          cacheMicrosPerMillion: 0,
        },
      ],
    },
    'GET /secrets': {
      secrets: [
        {
          id: 'sec-1',
          name: 'gitlab-build',
          domainMatch: 'gitlab.com',
          maskedPreview: 'glp…',
          scope: 'workspace',
        },
        {
          id: 'sec-2',
          name: 'github',
          domainMatch: 'api.github.com',
          maskedPreview: 'ghp…',
          scope: 'workspace',
        },
      ],
    },
    'GET /gitlab-instances': { instances: [] },
    'GET /gitea-instances': { instances: [] },
    'GET /role-templates': {
      templates: [{ id: 't-dev', name: 'Odoo developer' }],
    },
  };
  setAccessToken('token');
  let botCounter = 0;
  vi.stubGlobal(
    'fetch',
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = input instanceof Request ? input.url : input.toString();
      const path = url.replace('/api/workspaces/ws', '').replace(/\?.*$/, '');
      const method = init?.method ?? 'GET';
      const body: unknown =
        typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
      if (method !== 'GET') calls.push({ method, path, body });
      const failure = failures[`${method} ${path}`];
      if (failure)
        return Promise.resolve(
          json(failure.status, { error: { code: failure.code, message: 'x' } }),
        );
      if (method === 'POST' && path === '/bots') {
        botCounter++;
        return Promise.resolve(
          json(201, { id: `new-${botCounter}`, ...(body as object) }),
        );
      }
      if (method === 'POST' && path === '/build-lines')
        return Promise.resolve(
          json(201, { ...line, id: 'line-new', ready: true }),
        );
      if (method === 'POST' && path.endsWith('/runs'))
        return Promise.resolve(json(202, run({ id: 'run-new' })));
      if (method !== 'GET') return Promise.resolve(json(204, null));
      const answer = routes[`GET ${path}`];
      return Promise.resolve(
        answer === undefined
          ? json(404, { error: { code: 'build_run.not_found', message: 'x' } })
          : json(200, answer),
      );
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
      <QueryClientProvider
        client={
          new QueryClient({ defaultOptions: { queries: { retry: false } } })
        }
      >
        {children}
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

const copy = messages.builds;

/** A tab of the wizard's step navigation. */
const tab = (name: string) =>
  within(screen.getByRole('navigation', { name: copy.wizardSteps })).getByRole(
    'button',
    { name },
  );

describe('build helpers', () => {
  it('lets owners, admins and the creator manage a line', () => {
    expect(canManageLine('owner', { createdByUserId: 'x' }, 'me')).toBe(true);
    expect(canManageLine('admin', {}, 'me')).toBe(true);
    expect(canManageLine('member', { createdByUserId: 'me' }, 'me')).toBe(true);
    expect(canManageLine('member', { createdByUserId: 'x' }, 'me')).toBe(false);
    expect(canManageLine('viewer', { createdByUserId: 'me' }, 'me')).toBe(
      false,
    );
  });

  it.each(['feature', 'bugfix', 'blank'] as const)(
    'builds a valid %s workflow',
    (key) => {
      const { roles, steps } = templateWorkflow(key, (id) => id);
      const keys = new Set(roles.map((r) => r.key));
      steps.forEach((step, i) => {
        if (step.kind === 'bot') expect(keys.has(step.role ?? '')).toBe(true);
        if (step.kind === 'merge') expect(i).toBe(steps.length - 1);
        expect(
          steps
            .slice(0, i + 1)
            .some((s) => s.key === step.onFail && s.kind === 'bot'),
        ).toBe(true);
      });
    },
  );

  it('makes names and seeds the API accepts', () => {
    expect(chatName('Bug fixes (Odoo)')).toBe('bug-fixes-odoo');
    expect(chatName('!!!')).toBe('build-line');
    expect(seedFor('Ünïcode Bot', () => 0.5)).toMatch(/^[a-z0-9-]+$/);
    expect(randomName(['Ferrit'], () => 0)).not.toBe('Ferrit');
  });
});

describe('build lines overview', () => {
  it('lists lines with runs and starts a run for an issue', async () => {
    show(<BuildsView workspaceId="ws" role="owner" userId="me" />);
    const card = await screen.findByRole('region', {
      name: 'Feature delivery',
    });
    expect(within(card).getByText('Export invoices as CSV')).toBeTruthy();
    expect(within(card).getByText(copy.status.wait.approval)).toBeTruthy();
    expect(screen.getByText(/1 run needs you\./)).toBeTruthy();
    expect(
      within(card)
        .getByRole('link', { name: copy.overview.chat })
        .getAttribute('href'),
    ).toBe('/team?group=chat-1');
    fireEvent.click(
      within(card).getByRole('button', { name: copy.overview.addIssue }),
    );
    fireEvent.click(
      await screen.findByRole('radio', { name: /Show delivery date/ }),
    );
    fireEvent.click(screen.getByRole('button', { name: copy.startRun.start }));
    await waitFor(() =>
      expect(push).toHaveBeenCalledWith('/builds/runs/run-new'),
    );
    expect(calls).toContainEqual({
      method: 'POST',
      path: '/build-lines/line-1/runs',
      body: { issueNumber: 484 },
    });
  });

  it('hides management from viewers and other members', async () => {
    show(<BuildsView workspaceId="ws" role="member" userId="someone" />);
    const card = await screen.findByRole('region', {
      name: 'Feature delivery',
    });
    expect(
      within(card).queryByRole('button', { name: copy.overview.addIssue }),
    ).toBeNull();
    expect(
      within(card).queryByRole('link', { name: copy.overview.edit }),
    ).toBeNull();
    cleanup();
    show(<BuildsView workspaceId="ws" role="viewer" userId="me" />);
    await screen.findByRole('region', { name: 'Feature delivery' });
    expect(screen.queryByRole('link', { name: copy.overview.new })).toBeNull();
  });
});

describe('build line wizard', () => {
  async function fillBasics() {
    fireEvent.change(await screen.findByLabelText(copy.basics.project), {
      target: { value: 'odoo/addons' },
    });
    await waitFor(() =>
      expect(screen.getByRole('option', { name: /gitlab-build/ })).toBeTruthy(),
    );
    fireEvent.change(screen.getByLabelText(copy.basics.token), {
      target: { value: 'sec-1' },
    });
  }

  it('creates the bots, the line and the first run', async () => {
    show(<BuildLineWizard workspaceId="ws" role="owner" userId="me" />);
    await fillBasics();
    fireEvent.click(tab(copy.tab.team));
    // Endpoints that need extra settings are not offered for new bots.
    await waitFor(() =>
      expect(
        screen.getByRole('option', { name: 'anthropic · claude-sonnet' }),
      ).toBeTruthy(),
    );
    expect(
      screen.queryByRole('option', { name: /openai-compatible/ }),
    ).toBeNull();
    fireEvent.change(screen.getByLabelText(copy.team.model), {
      target: { value: 'anthropic|claude-sonnet' },
    });
    fireEvent.click(screen.getByRole('checkbox', { name: /Mara/ }));
    fireEvent.click(tab(copy.tab.start));
    fireEvent.change(screen.getByLabelText(copy.start.issue), {
      target: { value: '482' },
    });
    fireEvent.click(screen.getByRole('button', { name: copy.createLine }));
    await waitFor(() =>
      expect(push).toHaveBeenCalledWith('/builds/runs/run-new'),
    );
    const created = calls.filter((c) => c.path === '/bots');
    expect(created).toHaveLength(4);
    expect(created[0]?.body).toMatchObject({
      llmMode: 'cli',
      llmProvider: 'anthropic',
      llmModel: 'claude-sonnet',
    });
    const lineCall = calls.find((c) => c.path === '/build-lines');
    expect(lineCall?.body).toMatchObject({
      gitProvider: 'gitlab',
      projectPath: 'odoo/addons',
      gitTokenSecretId: 'sec-1',
      memberUserIds: ['mara'],
      leadBotId: 'new-1',
      runBudgetMicros: 25_000_000,
      runTimeLimitMinutes: 480,
    });
    expect(calls).toContainEqual({
      method: 'POST',
      path: '/build-lines/line-new/runs',
      body: { issueNumber: 482 },
    });
  });

  it('offers existing bots of every provider, but each only once', async () => {
    const providers = [
      'anthropic',
      'openai-compatible',
      'google-cloud',
      'google-acp',
    ];
    routes['GET /bots'] = {
      bots: providers.map((llmProvider) => ({
        id: `b-${llmProvider}`,
        name: `Bot ${llmProvider}`,
        avatarSeed: llmProvider,
        llmProvider,
      })),
    };
    show(<BuildLineWizard workspaceId="ws" role="owner" userId="me" />);
    await fillBasics();
    fireEvent.click(tab(copy.tab.team));
    const pickers = await screen.findAllByLabelText(copy.team.addExisting);
    const picker = pickers[0]!;
    for (const provider of providers)
      expect(
        within(picker).getByRole('option', { name: `Bot ${provider}` }),
      ).toBeTruthy();
    fireEvent.change(picker, { target: { value: 'b-google-cloud' } });
    await waitFor(() =>
      expect(
        screen.queryByRole('option', { name: 'Bot google-cloud' }),
      ).toBeNull(),
    );
  });

  it('keeps created bots when the line is rejected', async () => {
    failures['POST /build-lines'] = {
      status: 409,
      code: 'build_line.name_taken',
    };
    show(<BuildLineWizard workspaceId="ws" role="owner" userId="me" />);
    await fillBasics();
    fireEvent.click(tab(copy.tab.team));
    await waitFor(() =>
      expect(
        screen.getByRole('option', { name: 'anthropic · claude-sonnet' }),
      ).toBeTruthy(),
    );
    fireEvent.change(screen.getByLabelText(copy.team.model), {
      target: { value: 'anthropic|claude-sonnet' },
    });
    fireEvent.click(tab(copy.tab.start));
    fireEvent.click(screen.getByRole('button', { name: copy.createLine }));
    expect(
      await screen.findByText(messages.errors.buildLineNameTaken),
    ).toBeTruthy();
    delete failures['POST /build-lines'];
    fireEvent.click(screen.getByRole('button', { name: copy.createLine }));
    await waitFor(() => expect(push).toHaveBeenCalledWith('/builds'));
    expect(calls.filter((c) => c.path === '/bots')).toHaveLength(4);
  });

  it('names what is missing and saves nothing', async () => {
    show(<BuildLineWizard workspaceId="ws" role="owner" userId="me" />);
    fireEvent.click(
      (await screen.findByRole('navigation', { name: copy.wizardSteps }),
      tab(copy.tab.start)),
    );
    fireEvent.click(screen.getByRole('button', { name: copy.createLine }));
    expect((await screen.findByRole('alert')).textContent).toContain(
      copy.problems.project,
    );
    expect(calls).toHaveLength(0);
  });

  it('lets only owners and admins choose the access token', async () => {
    show(<BuildLineWizard workspaceId="ws" role="member" userId="me" />);
    const token = await screen.findByLabelText(copy.basics.token);
    expect((token as HTMLSelectElement).disabled).toBe(true);
    expect(screen.getByText(copy.basics.tokenAdminOnly)).toBeTruthy();
  });

  it('edits a line with its version and without new people', async () => {
    show(
      <BuildLineWizard workspaceId="ws" role="owner" userId="me" line={line} />,
    );
    fireEvent.change(await screen.findByLabelText(copy.basics.name), {
      target: { value: 'Delivery' },
    });
    fireEvent.click(tab(copy.tab.steps));
    fireEvent.click(
      within(screen.getByRole('list', { name: copy.steps.listAria })).getByRole(
        'button',
        { name: /Merge/ },
      ),
    );
    expect(
      screen.getByText(messages.builds.gates.human_approval.label),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: copy.saveLine }));
    await waitFor(() => expect(push).toHaveBeenCalledWith('/builds'));
    const put = calls.find((c) => c.method === 'PUT');
    expect(put?.path).toBe('/build-lines/line-1');
    expect(put?.body).toMatchObject({
      version: 3,
      name: 'Delivery',
      roles: [
        { key: 'lead', botIds: ['b-atlas'] },
        { key: 'developer', botIds: ['b-nimbus'] },
      ],
    });
    expect(put?.body).not.toHaveProperty('memberUserIds');
    expect(calls.filter((c) => c.path === '/bots')).toHaveLength(0);
  });
});

describe('automatic pickup', () => {
  it('is off for a new line and asks for one label', async () => {
    show(<BuildLineWizard workspaceId="ws" role="owner" userId="me" />);
    await screen.findByLabelText(copy.basics.name);
    fireEvent.click(tab(copy.tab.start));
    const toggle = screen.getByRole('switch', { name: copy.pickup.title });
    expect(toggle.getAttribute('aria-checked')).toBe('false');
    expect(screen.queryByLabelText(copy.pickup.label)).toBeNull();
    fireEvent.click(toggle);
    const label = screen.getByLabelText<HTMLInputElement>(copy.pickup.label);
    expect(label.value).toBe('bot-ready');
    for (const value of [' ', 'bot,ready']) {
      fireEvent.change(label, { target: { value } });
      fireEvent.click(screen.getByRole('button', { name: copy.createLine }));
      expect((await screen.findByRole('alert')).textContent).toContain(
        copy.problems.label,
      );
    }
    expect(calls.filter((c) => c.method === 'POST')).toHaveLength(0);
  });

  it('saves the label and turns it off again', async () => {
    const { unmount } = show(
      <BuildLineWizard workspaceId="ws" role="owner" userId="me" line={line} />,
    );
    fireEvent.click(
      await screen.findByRole('switch', { name: copy.pickup.title }),
    );
    fireEvent.change(screen.getByLabelText(copy.pickup.label), {
      target: { value: ' bot ' },
    });
    fireEvent.click(screen.getByRole('button', { name: copy.saveLine }));
    await waitFor(() => expect(push).toHaveBeenCalledWith('/builds'));
    expect(calls.find((c) => c.method === 'PUT')?.body).toMatchObject({
      autoLabel: 'bot',
    });
    unmount();
    calls.length = 0;
    push.mockClear();
    show(
      <BuildLineWizard
        workspaceId="ws"
        role="owner"
        userId="me"
        line={{ ...line, autoLabel: 'bot' }}
      />,
    );
    fireEvent.click(
      await screen.findByRole('switch', { name: copy.pickup.title }),
    );
    fireEvent.click(screen.getByRole('button', { name: copy.saveLine }));
    await waitFor(() => expect(push).toHaveBeenCalledWith('/builds'));
    expect(calls.find((c) => c.method === 'PUT')?.body).not.toHaveProperty(
      'autoLabel',
    );
  });
});

describe('split steps', () => {
  it('lets the lead split a step of a role with several bots', async () => {
    const twoDevs: BuildLine = {
      ...line,
      roles: [
        line.roles[0]!,
        {
          key: 'developer',
          name: 'Developer',
          bots: [
            { id: 'b-nimbus', name: 'Nimbus', avatarSeed: 'nimbus' },
            { id: 'b-tilda', name: 'Tilda', avatarSeed: 'tilda' },
          ],
        },
      ],
    };
    show(
      <BuildLineWizard
        workspaceId="ws"
        role="owner"
        userId="me"
        line={twoDevs}
      />,
    );
    await screen.findByLabelText(copy.basics.name);
    fireEvent.click(tab(copy.tab.steps));
    fireEvent.click(screen.getByRole('switch', { name: copy.steps.split }));
    expect(
      screen.getByText(/Up to 2 Developer bots work in parallel/),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: copy.saveLine }));
    await waitFor(() => expect(push).toHaveBeenCalledWith('/builds'));
    const put = calls.find((c) => c.method === 'PUT');
    expect(put?.body).toMatchObject({
      steps: [{ key: 'build', split: true }, { key: 'merge' }],
    });
  });

  it('offers no split when the role has one bot', async () => {
    show(
      <BuildLineWizard workspaceId="ws" role="owner" userId="me" line={line} />,
    );
    await screen.findByLabelText(copy.basics.name);
    fireEvent.click(tab(copy.tab.steps));
    expect(screen.queryByRole('switch', { name: copy.steps.split })).toBeNull();
  });

  it('shows the parts of the current step', async () => {
    routes['GET /build-runs/run-1'] = run({
      status: 'running',
      waitReason: undefined,
      stepKey: 'build',
      stepName: 'Build',
      decisions: [],
      parts: [
        {
          title: 'CSV writer',
          branch: 'botbox/482-part-1',
          botName: 'Nimbus',
          state: 'done',
        },
        {
          title: 'Export button',
          branch: 'botbox/482-part-2',
          state: 'waiting',
        },
      ],
    });
    show(<BuildRunView workspaceId="ws" runId="run-1" />);
    expect(await screen.findByText('2 parts in parallel')).toBeTruthy();
    expect(screen.getByText('botbox/482-part-1')).toBeTruthy();
    expect(screen.getByText(copy.run.noBotYet, { exact: false })).toBeTruthy();
  });
});

describe('build run page', () => {
  it('shows gates per step and approves the current commit', async () => {
    show(<BuildRunView workspaceId="ws" runId="run-1" />);
    expect(
      await screen.findByRole('heading', { name: 'Export invoices as CSV' }),
    ).toBeTruthy();
    expect(
      screen.getByText(copy.run.approveCommit.replace('{sha}', 'aaaaaaaa')),
    ).toBeTruthy();
    fireEvent.click(
      screen.getByRole('button', { name: /Build/, pressed: false }),
    );
    expect(screen.getByText('CI on aaaaaaaa: test failed.')).toBeTruthy();
    expect(screen.getByText(copy.run.gateState.failed)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: copy.decide.approve }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/build-runs/run-1/decisions/d-1',
        body: { approve: true, comment: '' },
      }),
    );
  });

  it('sends a step back with a reason', async () => {
    show(<BuildRunView workspaceId="ws" runId="run-1" />);
    fireEvent.click(
      await screen.findByRole('button', { name: copy.decide.reject }),
    );
    fireEvent.change(screen.getByLabelText(copy.decide.comment), {
      target: { value: 'Wrong column order' },
    });
    fireEvent.click(screen.getByRole('button', { name: copy.decide.sendBack }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/build-runs/run-1/decisions/d-1',
        body: { approve: false, comment: 'Wrong column order' },
      }),
    );
  });

  it('shows no decision buttons without the right', async () => {
    routes['GET /build-runs/run-1'] = run({
      canDecide: false,
      canManage: false,
    });
    show(<BuildRunView workspaceId="ws" runId="run-1" />);
    expect(await screen.findByText(copy.run.noRight)).toBeTruthy();
    expect(
      screen.queryByRole('button', { name: copy.decide.approve }),
    ).toBeNull();
    expect(
      screen.queryByRole('button', { name: copy.cancel.cancel }),
    ).toBeNull();
  });

  it('raises the budget of a run that ran out', async () => {
    routes['GET /build-runs/run-1'] = run({
      waitReason: 'budget',
      decisions: [],
    });
    show(<BuildRunView workspaceId="ws" runId="run-1" />);
    fireEvent.change(await screen.findByLabelText(copy.resume.budget), {
      target: { value: '5' },
    });
    expect(
      screen.getByRole<HTMLButtonElement>('button', { name: copy.resume.raise })
        .disabled,
    ).toBe(true);
    fireEvent.change(screen.getByLabelText(copy.resume.budget), {
      target: { value: '40' },
    });
    fireEvent.click(screen.getByRole('button', { name: copy.resume.raise }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/build-runs/run-1/resume',
        body: { budgetMicros: 40_000_000 },
      }),
    );
  });

  it('cancels only after a second click', async () => {
    show(<BuildRunView workspaceId="ws" runId="run-1" />);
    fireEvent.click(
      await screen.findByRole('button', { name: copy.cancel.cancel }),
    );
    expect(calls).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: copy.cancel.confirm }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/build-runs/run-1/cancel',
        body: {},
      }),
    );
  });

  it('reports a run that does not exist', async () => {
    show(<BuildRunView workspaceId="ws" runId="missing" />);
    expect(
      await screen.findByText(messages.errors.buildRunNotFound),
    ).toBeTruthy();
  });
});

describe('build card in the chat', () => {
  it('answers a question with an option', async () => {
    show(
      <BuildCard
        workspaceId="ws"
        card={{ runId: 'run-1', type: 'question', questionId: 'q-1' }}
        content="@Jan Atlas asks: Comma or semicolon?"
      />,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Comma' }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: 'POST',
        path: '/build-runs/run-1/questions/q-1/answer',
        body: { answer: 'Comma' },
      }),
    );
  });

  it('shows the answer once given', async () => {
    routes['GET /build-runs/run-1'] = run({
      questions: [
        {
          id: 'q-1',
          botId: 'b-atlas',
          botName: 'Atlas',
          open: false,
          question: 'Comma?',
          answer: 'Comma',
          answeredByName: 'Mara',
          createdAt: '',
        },
      ],
    });
    show(
      <BuildCard
        workspaceId="ws"
        card={{ runId: 'run-1', type: 'question', questionId: 'q-1' }}
        content="x"
      />,
    );
    expect(await screen.findByText('Mara answered: Comma')).toBeTruthy();
    expect(screen.queryByRole('button', { name: copy.answer.send })).toBeNull();
  });

  it('approves from the chat and shows an expired request', async () => {
    show(
      <BuildCard
        workspaceId="ws"
        card={{ runId: 'run-1', type: 'approval', decisionId: 'd-1' }}
        content="Please approve"
      />,
    );
    fireEvent.click(
      await screen.findByRole('button', { name: copy.decide.approve }),
    );
    await waitFor(() =>
      expect(
        calls.some((c) => c.path === '/build-runs/run-1/decisions/d-1'),
      ).toBe(true),
    );
    cleanup();
    routes['GET /build-runs/run-1'] = run({
      decisions: [{ id: 'd-1', status: 'expired', createdAt: '' }],
    });
    show(
      <BuildCard
        workspaceId="ws"
        card={{ runId: 'run-1', type: 'approval', decisionId: 'd-1' }}
        content="Please approve"
      />,
    );
    expect(await screen.findByText(copy.card.decision.expired)).toBeTruthy();
  });
});

describe('build run markdown rendering', () => {
  it('renders markdown in feedback, gates, results, test plan and events safely', async () => {
    routes['GET /build-runs/run-1'] = run({
      status: 'running',
      waitReason: undefined,
      stepKey: 'build',
      stepName: 'Build',
      feedback:
        '**Review:**\n- `public/app.js:1371` loop on error\n- [bad](javascript:alert(1)) <script>alert(2)</script>',
      gates: [
        {
          step: 'build',
          type: 'bot_review',
          status: 'failed',
          detail:
            'Changes requested:\n- `collector/split.py:158` check severity',
          checkedAt: '2026-12-18T09:05:00Z',
        },
      ],
      results: [
        {
          step: 'build',
          botId: 'b-atlas',
          kind: 'result',
          summary: '**Done:** updated `assess.py`.',
          acceptanceCriteria: ['Runs `pytest` cleanly'],
          testPlan: '1. Run `go test`\n2. Verify `check-decisions`',
          createdAt: '2026-12-18T09:03:00Z',
        },
      ],
      events: [
        {
          actor: 'bot.Box',
          text: 'started the run',
          createdAt: '2026-12-18T09:00:00Z',
        },
        {
          actor: 'bot.Box',
          text: 'Review failed its check:\n- `public/app.js:1371` blocker',
          createdAt: '2026-12-18T09:06:00Z',
        },
      ],
    });
    const { container } = show(<BuildRunView workspaceId="ws" runId="run-1" />);

    const alert = await screen.findByRole('alert');
    expect(within(alert).getByText('Review:').tagName).toBe('STRONG');
    expect(within(alert).getByText('public/app.js:1371').tagName).toBe('CODE');
    expect(alert.querySelector('script')).toBeNull();
    expect(alert.querySelector('a[href^="javascript:"]')).toBeNull();

    expect(screen.getByText('collector/split.py:158').tagName).toBe('CODE');
    expect(screen.getByText('Done:').tagName).toBe('STRONG');
    expect(screen.getByText('assess.py').tagName).toBe('CODE');
    expect(
      screen.getByRole('heading', {
        name: messages.builds.run.acceptanceCriteria,
      }),
    ).toBeTruthy();
    expect(screen.getByText('pytest').tagName).toBe('CODE');
    expect(
      screen.getByRole('heading', { name: messages.builds.run.testPlan }),
    ).toBeTruthy();
    expect(screen.getByText('go test').tagName).toBe('CODE');
    expect(screen.getByText('check-decisions').tagName).toBe('CODE');
    expect(screen.getByText('started the run')).toBeTruthy();
    expect(
      container.querySelectorAll('li > div > strong.block').length,
    ).toBeGreaterThan(0);
  });
});

describe('team sidebar', () => {
  it('lists the chats of build lines apart', () => {
    const group = (id: string, name: string) => ({
      id,
      name,
      goal: '',
      leadBotId: 'b',
      botTalk: true,
      turnLimit: 20,
      handoffLimit: 3,
      answerPolicy: 'mentioned_else_lead' as const,
      askBefore: [],
      paused: false,
      pauseReason: '' as const,
      turnsSinceHuman: 0,
      unread: 0,
      members: [],
    });
    show(
      <TeamSidebar
        workspaceName="Team"
        role="owner"
        groups={[group('chat-1', 'feature-delivery'), group('g-2', 'ops')]}
        bots={[]}
        humans={[]}
        totalBots={0}
        totalHumans={1}
        selection={{ type: 'none' }}
        canChange
        buildLineChatIds={new Set(['chat-1'])}
      />,
    );
    const lines = screen
      .getByRole('heading', { name: messages.team.buildLines })
      .closest('section');
    const chats = screen
      .getByRole('heading', { name: messages.team.groups })
      .closest('section');
    expect(lines?.textContent).toContain('feature-delivery');
    expect(lines?.textContent).not.toContain('ops');
    expect(chats?.textContent).toContain('ops');
    expect(chats?.textContent).not.toContain('feature-delivery');
  });
});
