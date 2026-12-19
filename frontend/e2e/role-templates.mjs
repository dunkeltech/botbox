// SPDX-License-Identifier: AGPL-3.0-only

// Drives the role templates in a real browser: edit a template, assign it to
// bots, give a bot its own text, and check the phone layout. The API is a small
// in-memory fixture.

import assert from 'node:assert/strict';
import { pathToFileURL, URL } from 'node:url';

// Use the driver and matching browser declared in devenv, never a global install.
const modulePath = process.env.BOTBOX_PLAYWRIGHT_MODULE;
assert.ok(modulePath, 'Run this browser test inside devenv shell');
const { chromium } = await import(
  pathToFileURL(`${modulePath}/index.mjs`).href
);
const now = '2026-12-17T14:46:00Z';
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
const store = {
  templates: [
    {
      id: 'odoo',
      name: 'Odoo developer',
      content:
        'You build and maintain Odoo modules for our customers.\n\n- Write a failing test first, then the fix.\n- One migration per merge request.\n- Ask Mara before you change anything that touches accounting.',
    },
    {
      id: 'ops',
      name: 'Server operations',
      content: 'You keep our servers running.',
    },
  ].map((item) => ({
    ...item,
    version: 1,
    updatedAt: now,
    updatedByName: 'Jan G',
  })),
  bots: [
    ['bot-atlas', 'Atlas', 'atlas-005a', 'odoo', 'You own the IMAP modules.'],
    ['bot-nimbus', 'Nimbus', 'nimbus-00c3', 'odoo', ''],
    ['bot-kobold', 'Kobold', 'kobold-0017', 'ops', ''],
    ['bot-quarz', 'Quarz', 'quarz-01b2', undefined, ''],
  ].map(([id, name, avatarSeed, roleTemplateId, roleAddition]) => ({
    id,
    workspaceId: workspace.id,
    ownerUserId: user.id,
    name,
    description: 'Own text.',
    roleTemplateId,
    roleAddition,
    avatarSeed,
    llmMode: 'cli',
    llmProvider: 'anthropic',
    llmModel: 'fixture',
    driverType: 'docker',
    replyLanguage: 'en',
    turnTimeoutMinutes: 10,
    status: 'idle',
    mood: 'idle',
    createdAt: now,
    updatedAt: now,
  })),
};
const view = (item) => ({
  ...item,
  bots: store.bots.filter((bot) => bot.roleTemplateId === item.id),
});

function answer(method, path, body) {
  const rest = path.split('/role-templates')[1];
  if (path.endsWith('/setup/status')) return { setupRequired: false };
  if (path.endsWith('/auth/refresh'))
    return {
      user,
      workspaces: [workspace],
      activeWorkspace: workspace,
      accessToken: 'fixture-token',
      expiresIn: 3600,
    };
  if (rest === '') return { templates: store.templates.map(view) };
  if (rest) {
    const item = store.templates.find((t) => t.id === rest.split('/')[1]);
    if (rest.endsWith('/assignments')) {
      for (const bot of store.bots) {
        if (body.assign.includes(bot.id)) bot.roleTemplateId = item.id;
        if (body.unassign.includes(bot.id)) bot.roleTemplateId = undefined;
      }
      return {};
    }
    assert.equal(body.version, item.version);
    Object.assign(item, body, { version: item.version + 1 });
    return view(item);
  }
  const bot = store.bots.find((item) => path.endsWith(`/bots/${item.id}`));
  if (bot && method === 'PATCH') {
    const { clearRoleTemplate, ...fields } = body;
    Object.assign(bot, fields);
    if (clearRoleTemplate) {
      bot.roleTemplateId = undefined;
      bot.roleAddition = '';
    }
  }
  if (bot) return bot;
  if (path.endsWith('/bots')) return { bots: store.bots };
  if (path.endsWith('/model-prices')) return { prices: [] };
  if (path.endsWith('/llm-endpoints')) return { endpoints: [] };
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
      path: `/tmp/botbox-role-templates-${name}.png`,
      fullPage: true,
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

  // Settings: edit a template for all of its bots.
  await page.goto(new URL('/settings/role-templates', base).href);
  await page.getByRole('heading', { name: 'Odoo developer' }).waitFor();
  await shot('page');
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  await page.getByText(/changes the role of Atlas and Nimbus/).waitFor();
  await page.getByLabel('Role & responsibilities').fill('Test first.');
  await shot('editor');
  await page.getByRole('button', { name: 'Save template' }).click();
  await page.getByText('Test first.').waitFor();

  // Assign a bot that has its own text.
  await page.getByRole('button', { name: 'Assign bots' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('checkbox', { name: 'Quarz' }).check();
  await dialog.getByText('Replaces the role text written for Quarz').waitFor();
  await page.screenshot({ path: '/tmp/botbox-role-templates-assign.png' });
  await dialog.getByRole('button', { name: 'Save assignment' }).click();
  await dialog.waitFor({ state: 'hidden' });
  await page.getByRole('link', { name: /Quarz/ }).waitFor();

  // Bot settings: the linked role, then a copy as its own text.
  await page.goto(new URL('/bots/bot-atlas/settings', base).href);
  await page.getByLabel('Only for Atlas (optional)').waitFor();
  await page.getByText('Test first.').waitFor();
  assert.ok(await page.getByLabel('Template', { exact: true }).isEnabled());
  await shot('bot');
  await page.getByRole('button', { name: 'Own text' }).click();
  assert.equal(
    await page.getByLabel('Global role & responsibilities').inputValue(),
    'Test first.\n\nYou own the IMAP modules.',
  );
  await page.getByRole('button', { name: 'Save as template' }).click();
  await shot('bot-own');
  await page.getByRole('button', { name: 'Save bot changes' }).click();
  await page.getByText('Bot configuration saved.').waitFor();
  assert.equal(store.bots[0].roleTemplateId, undefined);

  // Phone: nothing is wider than the screen.
  await page.setViewportSize({ width: 390, height: 844 });
  for (const path of [
    '/settings/role-templates',
    '/bots/bot-nimbus/settings',
  ]) {
    await page.goto(new URL(path, base).href);
    await page.getByText('Test first.').waitFor();
    await shot(path.startsWith('/bots') ? 'phone-bot' : 'phone');
    const overflow = await page.evaluate(
      'document.documentElement.scrollWidth - window.innerWidth',
    );
    assert.ok(overflow <= 0, `${path} is ${overflow}px too wide on a phone`);
  }
  console.log('Passed: edit, assign, own text, phone layout');
} finally {
  await browser.close();
}
