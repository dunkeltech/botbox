// SPDX-License-Identifier: AGPL-3.0-only

import assert from 'node:assert/strict';
import { pathToFileURL, URL } from 'node:url';

// Use the driver and matching browser declared in devenv, never a global install.
const modulePath = process.env.BOTBOX_PLAYWRIGHT_MODULE;
assert.ok(modulePath, 'Run this browser test inside devenv shell');
const { chromium } = await import(
  pathToFileURL(`${modulePath}/index.mjs`).href
);
const browser = await chromium.launch({ headless: true });
try {
  const page = await browser.newPage({
    viewport: { width: 1440, height: 1000 },
  });
  page.setDefaultTimeout(10000);
  const now = '2026-12-09T12:00:00Z';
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
  const bots = ['Yoda', 'Nova'].map((name, i) => ({
    id: `bot-${i}`,
    workspaceId: workspace.id,
    name,
    description: '',
    avatarSeed: `fixture-${i}`,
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
  const group = {
    id: 'group-fixture',
    name: 'Context',
    goal: 'Inspect context usage',
    leadBotId: bots[0].id,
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
      ...bots.map((b, i) => ({
        type: 'bot',
        id: b.id,
        name: b.name,
        roleText: i === 0 ? 'lead' : 'reviewer',
      })),
    ],
  };
  // The second turn grows the context; a status event must refresh the panel.
  let inputTokens = 120000;
  const usageRequests = [];
  const usage = (botId) => ({
    botId,
    provider: 'claude',
    model: 'claude-sonnet-4-5',
    contextWindow: 200000,
    contextWindowSource: 'model_table',
    selected: {
      requestId: 'req-1',
      turnId: 'turn-1',
      createdAt: now,
      model: 'claude-sonnet-4-5',
      protocol: 'anthropic_messages',
      extendedContext: false,
      messageCount: 30,
      toolCount: 12,
      inputTokens,
      outputTokens: 900,
      cacheReadTokens: inputTokens - 2000,
      cacheWriteTokens: 1000,
      usageKnown: true,
      estimated: false,
      providerState: false,
      categories: [
        { category: 'system', bytes: 40000, tokens: 20000 },
        {
          category: 'tool_results',
          bytes: 300000,
          tokens: inputTokens - 20000,
        },
      ],
      tools: [{ name: 'Bash', bytes: 2000, tokens: 500 }],
      toolsOmitted: 0,
      toolResults: [
        { name: 'Bash', count: 4, bytes: 300000, tokens: 80000, images: 0 },
      ],
      toolResultsOmitted: 0,
      images: { count: 0, tokens: 0, unestimated: 0 },
      resumed: true,
      promptSections: [
        { section: 'group_messages', bytes: 9000, tokens: 2500 },
      ],
    },
    timeline: [
      {
        requestId: 'req-1',
        turnId: 'turn-1',
        createdAt: now,
        model: 'claude-sonnet-4-5',
        inputTokens,
        outputTokens: 900,
        cacheReadTokens: inputTokens - 2000,
        cacheWriteTokens: 1000,
        usageKnown: true,
        primary: true,
      },
    ],
  });
  let socket;
  await page.route('**/api/**', async (route) => {
    const path = new URL(route.request().url()).pathname;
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
    else if (path.endsWith('/context-usage')) {
      const botId = path.split('/bots/')[1].split('/')[0];
      usageRequests.push(botId);
      body = usage(botId);
    } else if (path.endsWith('/groups')) body = [group];
    else if (path.endsWith('/bots')) body = { bots };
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
    else if (path.endsWith('/messages')) body = { messages: [], turns: [] };
    else if (path.endsWith('/approvals')) body = { approvals: [] };
    else if (path.endsWith('/notifications')) body = { notifications: [] };
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(body),
    });
  });
  await page.routeWebSocket('**/ws/chat/**', (ws) => {
    socket = ws;
  });
  const url = new URL(
    '/team',
    process.env.BOTBOX_E2E_URL || 'http://127.0.0.1:3000',
  );
  await page.goto(url.href);

  await page.getByRole('button', { name: 'Tokens', exact: true }).click();
  const aside = page.getByRole('complementary', { name: 'Context usage' });
  await aside.getByText('120,000', { exact: true }).waitFor();
  await aside.getByText('120,000 of 200,000 tokens (60%)').waitFor();
  assert.deepEqual(usageRequests.slice(-1), ['bot-0']);

  inputTokens = 170000;
  socket.send(
    JSON.stringify({
      Kind: 'status',
      BotID: 'bot-0',
      TurnID: 'turn-2',
      Status: 'idle',
    }),
  );
  await aside.getByText('170,000', { exact: true }).waitFor();
  await aside.getByText(/Close to the limit/).waitFor();

  await aside.getByLabel('Bot').selectOption('bot-1');
  await aside.getByText('170,000', { exact: true }).waitFor();
  assert.equal(usageRequests.at(-1), 'bot-1');
  await page.screenshot({
    path: '/tmp/botbox-context-usage.png',
    fullPage: true,
  });

  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('button', { name: 'Context usage' }).first().click();
  const sheet = page.getByRole('dialog', { name: 'Context usage' });
  await sheet.getByText('170,000', { exact: true }).waitFor();
  await page.keyboard.press('Escape');
  await sheet.waitFor({ state: 'hidden' });
  console.log(
    'Passed: Tokens tab, live refresh after a turn, 80% warning, bot picker, mobile sheet',
  );
} finally {
  await browser.close();
}
