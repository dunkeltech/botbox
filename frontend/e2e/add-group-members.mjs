// SPDX-License-Identifier: AGPL-3.0-only

// Adds a bot and a person to an existing group in a real browser, on desktop
// and on a phone. The API is a small in-memory fixture.

import assert from 'node:assert/strict';
import { pathToFileURL, URL } from 'node:url';

// Use the driver and matching browser declared in devenv, never a global install.
const modulePath = process.env.BOTBOX_PLAYWRIGHT_MODULE;
assert.ok(modulePath, 'Run this browser test inside devenv shell');
const { chromium } = await import(
  pathToFileURL(`${modulePath}/index.mjs`).href
);
const now = '2026-12-18T10:00:00Z';
const workspace = {
  id: 'ws-fixture',
  name: 'dunkel.Tech',
  slug: 'fixture',
  role: 'member',
  defaultDriver: 'docker',
  defaultLocale: 'en',
  createdAt: now,
};
const people = [
  ['user-jan', 'Jan G'],
  ['user-sam', 'Sam B'],
  ['user-kim', 'Kim L'],
].map(([userId, displayName]) => ({
  workspaceId: workspace.id,
  userId,
  email: `${userId}@example.com`,
  displayName,
  locale: 'en',
  role: 'member',
  joinedAt: now,
}));
const user = {
  id: people[0].userId,
  email: people[0].email,
  displayName: people[0].displayName,
  locale: 'en',
  createdAt: now,
};
const bots = [
  ['bot-atlas', 'Atlas', 'atlas-005a'],
  ['bot-nimbus', 'Nimbus', 'nimbus-00c3'],
].map(([id, name, avatarSeed]) => ({
  id,
  workspaceId: workspace.id,
  name,
  description: 'Reviews merge requests',
  avatarSeed,
  llmMode: 'cli',
  llmProvider: 'claude',
  llmModel: 'claude-sonnet-4-5',
  driverType: 'docker',
  replyLanguage: 'en',
  status: 'idle',
  mood: 'idle',
  createdAt: now,
  updatedAt: now,
}));
const names = new Map([
  ...people.map((row) => [row.userId, row.displayName]),
  ...bots.map((row) => [row.id, row.name]),
]);
const member = (type, id) => ({ type, id, name: names.get(id), roleText: '' });
const group = {
  id: 'group-fixture',
  name: 'odoo-maintenance',
  goal: 'Ship the IMAP retry fix',
  leadBotId: bots[0].id,
  botTalk: true,
  turnLimit: 20,
  handoffLimit: 3,
  answerPolicy: 'mentioned_else_lead',
  askBefore: [],
  paused: false,
  pauseReason: '',
  turnsSinceHuman: 0,
  unread: 0,
  members: [member('user', user.id), member('bot', bots[0].id)],
};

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
  if (method === 'POST' && path.endsWith(`/groups/${group.id}/members`)) {
    group.members = [
      ...group.members,
      ...body.members.map((row) => member(row.type, row.id)),
    ];
    return group;
  }
  if (path.endsWith('/groups')) return [group];
  if (path.endsWith('/bots')) return { bots };
  if (path.endsWith('/members')) return { members: people };
  if (path.endsWith('/messages')) return { turns: [], messages: [] };
  if (path.endsWith('/approvals')) return { approvals: [] };
  if (path.endsWith('/notifications')) return { notifications: [] };
  return {};
}

const browser = await chromium.launch({ headless: true });
try {
  const page = await browser.newPage({
    viewport: { width: 1440, height: 1000 },
  });
  page.setDefaultTimeout(10000);
  const base = process.env.BOTBOX_E2E_URL || 'http://127.0.0.1:3000';
  const shot = (name) =>
    page.screenshot({ path: `/tmp/botbox-add-members-${name}.png` });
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
  await page.routeWebSocket('**/ws/chat/**', () => {});
  const open = () =>
    page.getByRole('button', { name: 'Add members', exact: true }).click();
  const dialog = page.getByRole('dialog', {
    name: 'Add members to odoo-maintenance',
  });

  // Desktop: only people and bots outside the group are on offer.
  await page.goto(new URL('/team', base).href);
  await open();
  await dialog.getByRole('button', { name: /Nimbus/ }).click();
  await dialog.getByRole('button', { name: /Sam B/ }).click();
  assert.equal(await dialog.getByRole('button', { name: /Atlas/ }).count(), 0);
  assert.equal(await dialog.getByRole('button', { name: /Jan G/ }).count(), 0);
  await shot('desktop');
  await dialog.getByRole('button', { name: 'Add members' }).click();
  await dialog.waitFor({ state: 'hidden' });
  await page.getByText('4 members').waitFor();
  // The header actions must not squeeze the group name away.
  const title = await page
    .getByRole('heading', { name: 'odoo-maintenance' })
    .boundingBox();
  assert.ok(title.width >= 120, `group name has only ${title.width}px`);
  await shot('added');

  // Phone: the action stays reachable and the page does not scroll sideways.
  await page.setViewportSize({ width: 390, height: 844 });
  await open();
  await dialog.getByRole('button', { name: /Kim L/ }).click();
  await shot('phone');
  const overflow = await page.evaluate(
    'document.documentElement.scrollWidth - window.innerWidth',
  );
  assert.ok(overflow <= 0, `page is ${overflow}px too wide on a phone`);
  await dialog.getByRole('button', { name: 'Add members' }).click();
  await dialog.waitFor({ state: 'hidden' });
  await open();
  await dialog
    .getByText('Everyone in this workspace is already in this group.')
    .waitFor();
  await shot('phone-empty');
  console.log('Passed: add members on desktop and phone');
} finally {
  await browser.close();
}
