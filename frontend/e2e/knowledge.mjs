// SPDX-License-Identifier: AGPL-3.0-only

// Drives the workspace knowledge screens in a real browser: write and edit an
// entry, approve a suggestion in the chat, undo it on the review page, and use
// the phone layout. The API is a small in-memory fixture.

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
const jan = { type: 'user', id: user.id, name: user.displayName };
const bots = [
  ['bot-atlas', 'Atlas', 'atlas-005a'],
  ['bot-nimbus', 'Nimbus', 'nimbus-00c3'],
].map(([id, name, avatarSeed]) => ({
  id,
  workspaceId: workspace.id,
  name,
  description: '',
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
const author = (index) => ({
  type: 'bot',
  id: bots[index].id,
  name: bots[index].name,
  avatarSeed: bots[index].avatarSeed,
});
const group = {
  id: 'group-fixture',
  name: 'odoo-maintenance',
  goal: 'Ship the IMAP retry fix',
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
    ...bots.map((bot) => ({
      type: 'bot',
      id: bot.id,
      name: bot.name,
      roleText: '',
    })),
  ],
};

const entry = (id, title, content, who, mode = 'on_demand') => ({
  id,
  title,
  content,
  mode,
  author: who,
  tags: ['ops'],
  version: 1,
  history: [
    {
      version: 1,
      action: 'created',
      changedFields: [],
      author: who,
      createdAt: now,
    },
  ],
});
const store = {
  entries: [
    entry(
      'deploy',
      'When we deploy to customers',
      'Only on Tuesday and Thursday, between 06:00 and 08:00.\n\n- Never on the last two working days of a month.\n- Announce it in #infra-nightshift the evening before.',
      jan,
      'always',
    ),
    entry(
      'mail',
      'Mail servers that throttle us',
      'Wrap polling in `dt_cron` with a growing delay.\nStart at 2 s and stop at 60 s.\nReuse one connection per mailbox.',
      author(0),
    ),
  ],
  suggestion: { status: 'pending' },
};
const meta = (item) => ({
  id: item.id,
  title: item.title,
  mode: item.mode,
  tags: item.tags,
  version: item.version,
  tokenEstimate: Math.ceil(item.content.length / 4),
  author: item.author,
  createdAt: now,
  updatedAt: now,
});
const detail = (item) => ({
  entry: meta(item),
  content: item.content,
  canEdit: true,
  canDelete: true,
  history: item.history,
  readers: [author(1)],
});
const suggested =
  'Wrap polling in `dt_cron` with a growing delay.\nStart at 2 s and stop at 60 s. For `mx2.example.net`, start at 15 s.\nReuse one connection per mailbox.';
const suggestion = () => {
  const target = store.entries.find((item) => item.id === 'mail');
  return {
    id: 'suggestion-fixture',
    status: store.suggestion.status,
    isNew: false,
    title: target.title,
    content: suggested,
    tags: target.tags,
    reason:
      'The fetch job failed three times today. It ran through with 15 s between logins.',
    bot: author(0),
    conversationId: group.id,
    conversationType: 'group',
    conversationName: group.name,
    entry: { ...target },
    ...(store.suggestion.status === 'pending'
      ? {}
      : { decidedBy: jan, decidedAt: now }),
    publishedByPolicy: false,
    canDecide: true,
    createdAt: now,
  };
};
const message = (position, fields) => ({
  id: `message-${position}`,
  position,
  kind: 'text',
  content: '',
  createdAt: now,
  ...fields,
});

function answer(method, path, body) {
  const kb = path.split('/knowledge')[1];
  if (path.endsWith('/setup/status')) return { setupRequired: false };
  if (path.endsWith('/auth/refresh'))
    return {
      user,
      workspaces: [workspace],
      activeWorkspace: workspace,
      accessToken: 'fixture-token',
      expiresIn: 3600,
    };
  if (kb === '' && method === 'GET')
    return {
      summary: {
        totalCount: store.entries.length,
        peopleCount: store.entries.filter((e) => e.author.type === 'user')
          .length,
        botCount: store.entries.filter((e) => e.author.type === 'bot').length,
        alwaysTokens: 145,
        alwaysTokenLimit: 2000,
        maxEntries: 500,
        botPolicy: 'suggest',
        openSuggestions: store.suggestion.status === 'pending' ? 1 : 0,
      },
      entries: store.entries.map(meta),
      filteredCount: store.entries.length,
      tags: ['ops'],
    };
  if (kb === '' && method === 'POST') {
    const created = { ...entry('vpn', body.title, body.content, jan), ...body };
    store.entries.push(created);
    return detail(created);
  }
  if (kb === '/suggestions')
    return {
      suggestions: store.suggestion.status === 'pending' ? [suggestion()] : [],
    };
  if (kb?.startsWith('/suggestions/')) {
    const target = store.entries.find((item) => item.id === 'mail');
    if (kb.endsWith('/approve')) {
      assert.equal(body.entryVersion, target.version);
      store.suggestion = { status: 'approved', before: target.content };
      target.content = suggested;
    } else {
      target.content = store.suggestion.before;
      store.suggestion = { status: 'pending' };
    }
    target.version += 1;
    return suggestion();
  }
  if (kb) {
    const item = store.entries.find((e) => kb === `/${e.id}`);
    if (method === 'PATCH') {
      assert.equal(body.version, item.version);
      Object.assign(item, body, { version: item.version + 1 });
      item.history = [
        {
          version: item.version,
          action: 'edited',
          changedFields: ['content'],
          author: jan,
          createdAt: now,
        },
        ...item.history,
      ];
    }
    return detail(item);
  }
  if (path.endsWith('/groups')) return [group];
  if (path.endsWith('/bots')) return { bots };
  if (path.endsWith('/members'))
    return {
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
  if (path.endsWith('/messages'))
    return {
      turns: [],
      messages: [
        message(1, {
          senderType: 'user',
          senderUserId: user.id,
          content: '@Atlas why does the mailbox on mx2.example.net fail?',
        }),
        message(2, {
          senderType: 'bot',
          senderBotId: bots[0].id,
          content:
            'The server closes the connection after 5 logins per minute. With 15 s between logins the fetch runs through.',
          knowledgeReads: [
            { entryId: 'mail', title: 'Mail servers that throttle us' },
          ],
        }),
        message(3, {
          senderType: 'bot',
          senderBotId: bots[0].id,
          kind: 'knowledge_suggestion',
          knowledgeSuggestion: suggestion(),
        }),
      ],
    };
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
    page.screenshot({
      path: `/tmp/botbox-knowledge-${name}.png`,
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
  await page.routeWebSocket('**/ws/chat/**', () => {});

  // Desktop: read, edit, create.
  await page.goto(new URL('/team', base).href);
  await page
    .getByRole('navigation', { name: 'Primary navigation' })
    .getByRole('link', { name: 'Knowledge' })
    .click();
  await page
    .getByRole('heading', { name: 'When we deploy to customers' })
    .waitFor();
  await shot('page');
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  await shot('editor');
  await page.getByLabel('What should they know?').fill('Only on Tuesday.');
  await page.getByRole('button', { name: 'Save entry' }).click();
  await page.getByText('Saved. Bots use this from their next turn.').waitFor();
  await page.getByText('Changed the text').waitFor();
  await page.getByRole('button', { name: 'New entry' }).click();
  await page.getByLabel('Title', { exact: true }).fill('VPN for night shifts');
  await page.getByLabel('What should they know?').fill('Ask Jan for access.');
  await page.getByRole('button', { name: 'Save entry' }).click();
  await page.getByRole('heading', { name: 'VPN for night shifts' }).waitFor();
  assert.ok(page.url().endsWith('/knowledge?entry=vpn'));

  // Chat: what the bot has read, and the decision in place.
  await page.goto(new URL(`/team?group=${group.id}`, base).href);
  const card = page.getByRole('article', { name: /^Suggestion:/ });
  await card.getByRole('button', { name: 'Apply change' }).waitFor();
  await shot('chat');
  await card.getByRole('button', { name: 'Apply change' }).click();
  await card.getByText(/^Jan G approved this/).waitFor();
  await page
    .getByRole('link', { name: 'Read Mail servers that throttle us' })
    .click();
  await page.getByText(/start at 15 s/).waitFor();

  // Review page: the decision from the chat can be taken back in the chat, and
  // the suggestion is open again here.
  store.suggestion.status = 'approved';
  await page.goto(new URL(`/team?group=${group.id}`, base).href);
  await card.getByRole('button', { name: 'Undo' }).click();
  await card.getByRole('button', { name: 'Apply change' }).waitFor();
  await page.goto(new URL('/knowledge/suggestions', base).href);
  await page.getByText(/^One suggestion is waiting/).waitFor();
  await shot('suggestions');
  await page.getByRole('button', { name: 'Apply change' }).click();
  await page.getByText('Nothing is waiting for a decision.').waitFor();

  // Phone: the list and the entry replace each other.
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(new URL('/knowledge', base).href);
  const row = page.getByRole('button', { name: /^Mail servers/ });
  await row.waitFor();
  await shot('phone-list');
  const overflow = await page.evaluate(
    'document.documentElement.scrollWidth - window.innerWidth',
  );
  assert.ok(overflow <= 0, `page is ${overflow}px too wide on a phone`);
  await row.click();
  await page
    .getByRole('heading', { name: 'Mail servers that throttle us' })
    .waitFor();
  await row.waitFor({ state: 'hidden' });
  await shot('phone-entry');
  await page.getByRole('button', { name: 'All knowledge' }).click();
  await row.waitFor();
  console.log(
    'Passed: read, edit, create, approve and undo in the chat, review page, phone layout',
  );
} finally {
  await browser.close();
}
