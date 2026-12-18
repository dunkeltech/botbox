// SPDX-License-Identifier: AGPL-3.0-only

// Drives the build lines in a real browser: create a line with the wizard,
// turn on automatic pickup, follow a run with parallel parts, approve a merge,
// and check the phone layout. The API is a small in-memory fixture.

import assert from 'node:assert/strict';
import { pathToFileURL, URL } from 'node:url';

// Use the driver and matching browser declared in devenv, never a global install.
const modulePath = process.env.BOTBOX_PLAYWRIGHT_MODULE;
assert.ok(modulePath, 'Run this browser test inside devenv shell');
const { chromium } = await import(
  pathToFileURL(`${modulePath}/index.mjs`).href
);
const now = '2026-12-18T09:00:00Z';
const workspace = {
  id: 'ws-fixture',
  name: 'dunkel.Tech',
  slug: 'fixture',
  role: 'owner',
  defaultDriver: 'docker',
  defaultLocale: 'en',
  createdAt: now,
};
const user = {
  id: 'user-fixture',
  email: 'fixture@example.com',
  displayName: 'Jan G',
  locale: 'en',
  createdAt: now,
};
const store = { bots: [], lines: [], runs: [], decisions: [] };

function makeLine(body) {
  const bot = (id) => {
    const { name, avatarSeed } = store.bots.find((b) => b.id === id);
    return { id, name, avatarSeed };
  };
  return {
    ...body,
    id: 'line-1',
    conversationId: 'chat-1',
    createdByUserId: user.id,
    version: 1,
    ready: true,
    updatedAt: now,
    roles: body.roles.map(({ botIds, ...role }) => ({
      ...role,
      bots: botIds.map(bot),
    })),
  };
}

function makeRun(line, stepKey, changes) {
  const current = line.steps.findIndex((s) => s.key === stepKey);
  return {
    id: `run-${stepKey}`,
    lineId: line.id,
    lineName: line.name,
    issueNumber: 482,
    issueTitle: 'Export invoices as CSV',
    issueUrl: 'https://gitlab.com/odoo/addons/-/issues/482',
    status: 'running',
    stepKey,
    stepName: line.steps[current].name,
    createdAt: now,
    conversationId: line.conversationId,
    spentMicros: 4_200_000,
    budgetMicros: 25_000_000,
    timeLimitMinutes: 480,
    canManage: true,
    canDecide: true,
    steps: line.steps.map((s, i) => ({
      key: s.key,
      name: s.name,
      kind: s.kind,
      roleName: line.roles.find((r) => r.key === s.role)?.name,
      state: i < current ? 'done' : i === current ? 'current' : 'pending',
      failures: 0,
      maxAttempts: s.maxAttempts,
    })),
    gates: [],
    questions: [],
    decisions: [],
    events: [
      { actor: 'bot.Box', text: 'queued #482', createdAt: now },
      { actor: 'bot.Box', text: 'started the run', createdAt: now },
    ],
    bots: line.roles.flatMap((r) =>
      r.bots.map((b) => ({ ...b, role: r.name, working: false })),
    ),
    results: [],
    parts: [],
    ...changes,
  };
}

/** Two runs of the line: one builds two parts, one waits for a person. */
function addRuns(line) {
  const developers = line.roles.find((r) => r.key === 'developer').bots;
  store.runs = [
    makeRun(line, 'build', {
      parts: developers.slice(0, 2).map((b, i) => ({
        title: ['CSV writer', 'Export button'][i],
        branch: `botbox/482-export-invoices-as-csv-part-${i + 1}`,
        botName: b.name,
        state: ['done', 'working'][i],
      })),
    }),
    makeRun(line, 'merge', {
      status: 'waiting',
      waitReason: 'approval',
      issueNumber: 479,
      issueTitle: 'Round tax per line',
      mergeRequest: 7,
      mergeRequestUrl: 'https://gitlab.com/odoo/addons/-/merge_requests/7',
      headSha: 'a1b2c3d4e5f6',
      gates: [
        {
          step: 'merge',
          type: 'human_approval',
          status: 'pending',
          detail: 'Waiting for a person to approve.',
          checkedAt: now,
        },
      ],
      decisions: [
        { id: 'd-1', status: 'pending', sha: 'a1b2c3d4e5f6', createdAt: now },
      ],
    }),
  ];
}

function answer(method, path, body) {
  if (path.endsWith('/setup/status')) return { setupRequired: false };
  if (path.endsWith('/auth/refresh'))
    return {
      user,
      workspaces: [workspace],
      activeWorkspace: workspace,
      accessToken: 'fixture-token',
      expiresIn: 3600,
    };
  if (path.endsWith('/bots') && method === 'POST') {
    const bot = { ...body, id: `bot-${store.bots.length + 1}` };
    store.bots.push(bot);
    return bot;
  }
  if (path.endsWith('/bots')) return { bots: store.bots };
  if (path.endsWith('/build-lines') && method === 'POST') {
    store.lines = [makeLine(body)];
    addRuns(store.lines[0]);
    return store.lines[0];
  }
  if (path.endsWith('/build-lines')) return { lines: store.lines };
  if (path.endsWith('/build-lines/line-1')) return store.lines[0];
  if (path.endsWith('/build-runs')) return { runs: store.runs };
  const run = store.runs.find((r) => path.includes(`/build-runs/${r.id}`));
  if (run && method === 'POST') {
    store.decisions.push({ path: path.split('/build-runs/')[1], body });
    run.status = 'done';
    run.waitReason = undefined;
    run.decisions = [];
    return {};
  }
  if (run) return run;
  if (path.endsWith('/workspace-secrets') || path.endsWith('/secrets'))
    return {
      secrets: [
        {
          id: 'sec-1',
          name: 'GitLab bot.Box',
          domainMatch: 'gitlab.com',
          createdAt: now,
        },
      ],
    };
  if (path.endsWith('/model-prices'))
    return {
      prices: [{ provider: 'anthropic', model: 'fixture', createdAt: now }],
    };
  if (path.endsWith('/members')) return { members: [] };
  if (path.endsWith('-instances')) return { instances: [] };
  if (path.endsWith('/role-templates')) return { templates: [] };
  if (path.endsWith('/approvals')) return { approvals: [] };
  if (path.endsWith('/notifications')) return { notifications: [] };
  return {};
}

const browser = await chromium.launch({ headless: true });
try {
  const page = await browser.newPage({
    viewport: { width: 1440, height: 1000 },
  });
  page.setDefaultTimeout(15000);
  const base = process.env.BOTBOX_E2E_URL || 'http://127.0.0.1:3000';
  const shot = (name) =>
    page.screenshot({
      path: `/tmp/botbox-builds-${name}.png`,
      fullPage: true,
      animations: 'disabled',
    });
  await page.route('**/api/**', async (route) => {
    const request = route.request();
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(
        answer(
          request.method(),
          new URL(request.url()).pathname,
          request.postDataJSON(),
        ),
      ),
    });
  });
  await page.routeWebSocket('**/ws/**', () => {});

  // The wizard: four steps, with a split build step and automatic pickup.
  const tabTo = (name) =>
    page
      .getByRole('navigation', { name: 'Wizard steps' })
      .getByRole('button', { name })
      .click();
  await page.goto(new URL('/builds/new', base).href);
  await page.getByLabel('Name', { exact: true }).fill('Feature delivery');
  await page.getByLabel('Repository').fill('odoo/addons');
  await page.getByLabel('Access token').selectOption({ index: 1 });
  await shot('wizard-basics');
  await tabTo(/Team/);
  await page.getByLabel('Model for new bots').selectOption({ index: 1 });
  await shot('wizard-team');
  await tabTo(/Steps and gates/);
  await page
    .getByRole('list', { name: 'Steps', exact: true })
    .getByRole('button', { name: /Build/ })
    .first()
    .click();
  await page.getByRole('switch', { name: 'Lead splits the work' }).click();
  await page.getByText(/Up to 2 Developer bots work in parallel/).waitFor();
  await shot('wizard-steps');
  await tabTo(/Issue and start/);
  await page
    .getByRole('switch', { name: 'Pick up new issues automatically' })
    .click();
  assert.equal(
    await page.getByLabel('Label', { exact: true }).inputValue(),
    'bot-ready',
  );
  await shot('wizard-start');
  await page.getByRole('button', { name: 'Create build line' }).click();

  // The overview lists the line with its label and runs.
  await page.getByText(/picks up the label bot-ready/).waitFor();
  const saved = store.lines[0];
  assert.equal(saved.autoLabel, 'bot-ready');
  assert.equal(saved.steps.find((s) => s.key === 'build').split, true);
  assert.equal(store.bots.length, 4);
  await page.getByText('Export invoices as CSV').first().waitFor();
  await shot('overview');

  // A run that builds two parts at the same time.
  await page.goto(new URL('/builds/runs/run-build', base).href);
  await page.getByText('2 parts in parallel').waitFor();
  await shot('run-parts');

  // A run that waits for a person.
  await page.goto(new URL('/builds/runs/run-merge', base).href);
  await page.getByRole('button', { name: 'Approve' }).waitFor();
  await shot('run-approval');
  await page.getByRole('button', { name: 'Approve' }).click();
  await page.getByRole('button', { name: 'Approve' }).waitFor({
    state: 'hidden',
  });
  assert.equal(store.decisions.length, 1);
  assert.match(store.decisions[0].path, /^run-merge\/decisions\/d-1/);

  // Phone: nothing is wider than the screen.
  await page.setViewportSize({ width: 390, height: 844 });
  for (const [path, text] of [
    ['/builds', /picks up the label/],
    ['/builds/runs/run-build', '2 parts in parallel'],
    ['/builds/line-1/edit', 'Pick up new issues automatically'],
  ]) {
    await page.goto(new URL(path, base).href);
    await page.getByText(text).first().waitFor();
    await shot(`phone${path.replaceAll('/', '-')}`);
    const overflow = await page.evaluate(
      'document.documentElement.scrollWidth - window.innerWidth',
    );
    assert.ok(overflow <= 0, `${path} is ${overflow}px too wide on a phone`);
  }
  console.log(
    'Passed: wizard, pickup, overview, parts, approval, phone layout',
  );
} finally {
  await browser.close();
}
