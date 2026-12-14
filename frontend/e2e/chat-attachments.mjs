// SPDX-License-Identifier: AGPL-3.0-only

import assert from 'node:assert/strict';
import { Buffer } from 'node:buffer';
import { pathToFileURL, URL } from 'node:url';

// Use the driver and matching browser declared in devenv, never a global install.
const modulePath = process.env.BOTBOX_PLAYWRIGHT_MODULE;
assert.ok(modulePath, 'Run this browser test inside devenv shell');
const { chromium } = await import(
  pathToFileURL(`${modulePath}/index.mjs`).href
);

// Valid 1x1 transparent PNG bytes.
const tinyPNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=',
  'base64',
);

const browser = await chromium.launch({ headless: true });
try {
  const page = await browser.newPage({
    viewport: { width: 1440, height: 1000 },
  });
  page.setDefaultTimeout(10000);
  const now = '2026-12-15T12:00:00Z';
  const workspace = {
    id: 'ws-fixture',
    name: 'Fixture',
    slug: 'fixture',
    role: 'owner',
    defaultDriver: 'docker',
    defaultLocale: 'en',
    createdAt: now,
  };
  const user = {
    id: 'user-fixture',
    email: 'fixture@example.com',
    displayName: 'Fixture',
    locale: 'en',
    createdAt: now,
  };
  const bot = {
    id: 'bot-0',
    workspaceId: workspace.id,
    name: 'Atlas',
    description: '',
    avatarSeed: 'atlas-e2e',
    llmMode: 'cli',
    llmProvider: 'claude',
    llmModel: 'claude-sonnet-4-5',
    driverType: 'docker',
    replyLanguage: 'en',
    status: 'idle',
    mood: 'idle',
    createdAt: now,
    updatedAt: now,
  };
  const group = {
    id: 'group-fixture',
    name: 'Design',
    goal: 'Review visual mockups',
    leadBotId: bot.id,
    botTalk: true,
    turnLimit: 20,
    answerPolicy: 'mentioned_else_lead',
    askBefore: [],
    paused: false,
    pauseReason: '',
    turnsSinceHuman: 0,
    unread: 0,
    members: [
      { type: 'user', id: user.id, name: user.displayName, roleText: '' },
      { type: 'bot', id: bot.id, name: bot.name, roleText: 'lead' },
    ],
  };

  const messages = [];
  const postedBodies = [];
  const humanAtt = {
    id: 'att-e2e-human',
    filename: 'mockup.png',
    mimeType: 'image/png',
    sizeBytes: tinyPNG.length,
    width: 1,
    height: 1,
  };

  await page.route('**/api/**', async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname;

    if (
      req.method() === 'GET' &&
      path ===
        `/api/workspaces/${workspace.id}/groups/${group.id}/attachments/${humanAtt.id}`
    ) {
      await route.fulfill({
        status: 200,
        contentType: 'image/png',
        headers: {
          'X-Content-Type-Options': 'nosniff',
          'Content-Security-Policy': "default-src 'none'; sandbox",
        },
        body: tinyPNG,
      });
      return;
    }

    if (
      req.method() === 'POST' &&
      path === `/api/workspaces/${workspace.id}/groups/${group.id}/attachments`
    ) {
      await route.fulfill({
        status: 201,
        contentType: 'application/json',
        body: JSON.stringify(humanAtt),
      });
      return;
    }

    if (
      req.method() === 'POST' &&
      path === `/api/workspaces/${workspace.id}/groups/${group.id}/messages`
    ) {
      const payload = JSON.parse(req.postData() || '{}');
      postedBodies.push(payload);
      const created = {
        id: payload.id || 'msg-human-1',
        position: messages.length + 1,
        senderType: 'user',
        senderUserId: user.id,
        kind: 'text',
        content: payload.content || '',
        createdAt: now,
        attachments: (payload.attachmentIds || []).length > 0 ? [humanAtt] : [],
      };
      messages.push(created);
      await route.fulfill({
        status: 202,
        contentType: 'application/json',
        body: JSON.stringify(created),
      });
      return;
    }

    let body = {};
    if (path.endsWith('/setup/status')) body = { setupRequired: false };
    else if (path.endsWith('/auth/refresh'))
      body = {
        user,
        workspaces: [workspace],
        activeWorkspace: workspace,
        accessToken: 'fixture-token',
        expiresIn: 3600,
      };
    else if (path.endsWith('/groups')) body = [group];
    else if (path.endsWith('/bots')) body = { bots: [bot] };
    else if (path.endsWith('/members'))
      body = {
        members: [
          {
            workspaceId: workspace.id,
            userId: user.id,
            email: user.email,
            displayName: user.displayName,
            locale: 'en',
            role: 'owner',
            joinedAt: now,
          },
        ],
      };
    else if (path.endsWith('/messages')) body = { messages, turns: [] };
    else if (path.endsWith('/approvals')) body = { approvals: [] };
    else if (path.endsWith('/notifications')) body = { notifications: [] };
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(body),
    });
  });

  await page.routeWebSocket('**/ws/chat/**', () => {});

  const url = new URL(
    '/team',
    process.env.BOTBOX_E2E_URL || 'http://127.0.0.1:3000',
  );
  await page.goto(url.href);

  // Stage an image via exact file input selector without text and send image-only message.
  const fileInput = page.locator(
    'input[type="file"][accept="image/png,image/jpeg,image/webp,image/gif"]',
  );
  await fileInput.setInputFiles({
    name: 'mockup.png',
    mimeType: 'image/png',
    buffer: tinyPNG,
  });

  await page.getByText('mockup.png', { exact: true }).waitFor();
  await page.getByRole('button', { name: 'Send', exact: true }).click();

  await page
    .locator(`[data-testid="chat-attachment-${humanAtt.id}"]`)
    .waitFor();
  assert.equal(postedBodies.length, 1);
  assert.deepEqual(postedBodies[0].attachmentIds, [humanAtt.id]);

  // Open Lightbox via exact accessible button name and close via Escape.
  await page
    .getByRole('button', { name: 'View image mockup.png', exact: true })
    .click();
  const dialog = page.getByRole('dialog', { name: 'mockup.png', exact: true });
  await dialog.waitFor();
  await dialog
    .getByRole('link', { name: 'Download mockup.png', exact: true })
    .waitFor();

  await page.keyboard.press('Escape');
  await dialog.waitFor({ state: 'hidden' });

  console.log(
    'Passed: group attachment upload, image-only send, blob thumbnail render, and Lightbox preview',
  );
} finally {
  await browser.close();
}
