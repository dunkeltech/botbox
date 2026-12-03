// Episode 8 "MCP servers": register the Gitea MCP server for the workspace
// with Jan's read-only token as the default, let Nova read pull requests, require an
// approval for pull_request_write, give Nova its own token, and approve the
// merge of Nova's open pull request from episode 7.
// Starts from the end state of episode 7: nova/speichenwerk has exactly one
// open pull request, and no MCP server is registered in the workspace.
// A person pastes two tokens into blurred fields; the script never reads,
// prints or stores them, so it needs BOTBOX_HEADED=1.
// BOTBOX_DRY_RUN=1 walks all menus and changes nothing.
// Usage inside devenv: BOTBOX_HEADED=1 BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode8
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { login, handOver, startRecording, sleep, quietChromium } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const outDir = process.env.BOTBOX_OUT_DIR ?? path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'public', 'episode8');
const dry = !!process.env.BOTBOX_DRY_RUN;
const GITEA = 'https://gitea.dunkel.tech';
const REPO = 'nova/speichenwerk';
const GROUP = 'speichenwerk';
const MCP_NAME = 'Gitea MCP';
const MCP_SLUG = 'gitea';
const MCP_URL = 'https://gitea-mcp.dunkel.tech/mcp';
const PASTE_TIMEOUT_MS = 15 * 60000;
const WORK_TIMEOUT_MS = 30 * 60000;

/** Reads the public Gitea API; the repository is public, so no token is needed. */
async function gitea(pathname) {
  const res = await fetch(`${GITEA}/api/v1/repos/${REPO}${pathname}`);
  if (!res.ok) throw new Error(`Gitea ${pathname}: ${res.status}`);
  return res.json();
}

// The story merges the pull request from episode 7, so exactly one must be open.
// A dry run only walks the UI, so it may go on while Gitea is unreachable.
const open = await gitea('/pulls?state=open').catch((err) => {
  if (!dry) throw err;
  console.log(`WARNING: ${err.message}; the dry run goes on without Gitea`);
  return [{ number: 0 }];
});
if (open.length !== 1) throw new Error(`${REPO} must have exactly one open pull request, found ${open.length}`);
const PR = open[0].number;
console.log(`pull request #${PR} (${open[0].head?.ref})`);

const session = await login({ base, email: process.env.BOTBOX_DEMO_EMAIL, password: process.env.BOTBOX_DEMO_PASSWORD });
await session.page.locator('a[href^="/bots/"]:not([href="/bots/new"])').first().waitFor({ timeout: 30000 });
const novaPath = await session.page.$$eval('a[href^="/bots/"]', (as) => {
  for (const a of as) {
    const href = a.getAttribute('href') ?? '';
    if (!/^\/bots\/[0-9a-f-]{36}$/.test(href)) continue;
    let el = a;
    for (let i = 0; i < 8 && el; i++) {
      el = el.parentElement;
      const t = el?.innerText ?? '';
      if (/\bNova\b/.test(t) && !/\bRex\b/.test(t)) return href;
    }
  }
  return null;
});
if (!novaPath) throw new Error('Nova not found');

// The registration is part of the story, so the registry must still be empty.
{
  const p = session.page;
  await p.goto(base + '/settings/integrations');
  await p.waitForLoadState('networkidle').catch(() => {});
  await p.getByRole('heading', { name: 'Register workspace MCP server' }).waitFor({ timeout: 20000 });
  if ((await p.getByText('No workspace MCP servers registered yet.').count()) === 0) throw new Error('an MCP server is already registered');
}

// Both sandboxes run before recording, so the video never waits for Docker.
await session.page.goto(base + '/');
await session.page.locator('a[href^="/bots/"]:not([href="/bots/new"])').first().waitFor({ timeout: 30000 });
const botLinks = await session.page.$$eval('a[href^="/bots/"]', (as) => [...new Set(as.map((a) => a.getAttribute('href')).filter((h) => /^\/bots\/[0-9a-f-]{36}$/.test(h ?? '')))]);
for (const p of botLinks) {
  await session.page.goto(base + p);
  await session.page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1500);
  const start = session.page.getByRole('button', { name: 'Start sandbox' });
  if (await start.isVisible().catch(() => false)) {
    await start.click();
    await session.page.getByRole('button', { name: 'Stop sandbox' }).waitFor({ timeout: 240000 });
    await sleep(15000);
  }
}
if (!dry) {
  for (const p of botLinks) quietChromium(p.split('/').pop());
  console.log('chromium quiet');
}

const rec = await startRecording({ browser: session.browser, storageState: await handOver(session), outDir });
const { page } = rec;

// The registry shows a masked preview with the first and last characters of
// the workspace token. Blur it on every render, so no part of a token ends up
// in a published video.
const blurPreview = () => {
  const blur = () => {
    for (const el of document.querySelectorAll('p,span,div')) {
      if (el.childElementCount === 0 && /^Secret injected outside sandbox/.test(el.textContent ?? '')) el.style.filter = 'blur(6px)';
    }
  };
  // Init scripts run before the page has a root element, so observe the document itself.
  new MutationObserver(blur).observe(document, { subtree: true, childList: true, characterData: true });
};
await page.context().addInitScript(blurPreview);

const topNav = (name) => page.getByRole('navigation', { name: 'Primary navigation' }).getByRole('link', { name, exact: true }).first();
const sideLink = (name) => page.getByRole('link', { name, exact: true }).first();
const settled = async (ms = 1500) => {
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(ms);
};
const scrollTo = async (loc, offset = 110) => {
  const y = await loc.evaluate((e) => e.getBoundingClientRect().top + window.scrollY);
  await page.evaluate(([top, off]) => window.scrollTo({ top: top - off, behavior: 'smooth' }), [y, offset]);
  await sleep(1300);
};
const composer = () => page.getByPlaceholder('Message the group');
const log = () => page.getByRole('log', { name: 'Group messages' });
const policy = (tool, mode) => page.getByRole('group', { name: tool, exact: true }).getByRole('button', { name: mode, exact: true });
const approveCommand = () => page.getByRole('button', { name: /^Approve command/ });

/**
 * Blurs a token field and waits until a person has pasted at least `min`
 * characters. The marks around the wait let the edit cut it out.
 */
async function pasteInto(field, what, marks, min = 20) {
  await field.evaluate((e) => {
    e.style.filter = 'blur(9px)';
  });
  await rec.click(field, { zoom: false });
  rec.mark(marks[0]);
  console.log(`\n>>> Paste ${what} into the blurred field now. Do not click anything else.\n`);
  await page.waitForFunction(([el, m]) => el.value.trim().length >= m, [await field.elementHandle(), min], { timeout: PASTE_TIMEOUT_MS, polling: 500 });
  await sleep(1500);
  rec.mark(marks[1]);
}

/** Bots → Nova → Settings → MCP & GitLab, without zoom, so the path stays visible. */
async function openNovaMcp() {
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'smooth' }));
  await sleep(800);
  await rec.click(topNav('Bots'), { zoom: false });
  await settled();
  await rec.click(page.locator(`a[href="${novaPath}"]`).first(), { zoom: false });
  await settled(2000);
  await rec.click(page.getByRole('main').getByRole('link', { name: 'Settings', exact: true }), { zoom: false });
  await settled();
  await rec.click(sideLink('MCP & GitLab'), { zoom: false });
  await settled();
}

/** Opens the group from the Team sidebar, without zoom. */
async function openGroup() {
  await rec.click(topNav('Team'), { zoom: false });
  await settled();
  await rec.click(page.getByRole('link', { name: new RegExp(GROUP) }).first(), { zoom: false });
  await settled(2000);
}

/** Types a message with @mentions picked from the mention list. */
async function writeMessage(parts) {
  await rec.click(composer(), { zoom: false });
  for (const part of parts) {
    if (part.mention) {
      await composer().pressSequentially('@' + part.mention.slice(0, 2), { delay: 60 });
      const option = page.getByRole('option').filter({ hasText: part.mention }).first();
      await option.waitFor({ timeout: 10000 });
      await sleep(500);
      await rec.click(option, { zoom: false });
    } else {
      await composer().pressSequentially(part.text, { delay: 40 });
    }
  }
  await sleep(600);
  await rec.click(page.getByRole('button', { name: 'Send', exact: true }).last(), { zoom: false });
}

async function busy() {
  const stop = await page.getByRole('button', { name: /^Stop response/ }).count();
  const working = await page.getByText(/^(Working|Thinking)$/).count();
  return stop + working > 0;
}

/**
 * Waits until `ready` returns a value. Fails fast on a secret request, and,
 * with `idleFails`, when the bots go quiet without it.
 */
async function waitFor(ready, what, { idleFails = false } = {}) {
  const t = Date.now();
  let quiet = 0;
  while (Date.now() - t < WORK_TIMEOUT_MS) {
    await sleep(1500);
    if ((await page.getByRole('button', { name: 'Provide secret securely' }).count()) > 0) throw new Error('a bot asks for a secret');
    const found = await ready();
    if (found) return found;
    quiet = idleFails && Date.now() - t > 30000 && !(await busy()) ? quiet + 1 : 0;
    if (quiet >= 10) throw new Error(`the bots stopped without ${what}`);
  }
  throw new Error(`timed out waiting for ${what}`);
}

/** Waits until no bot works and no approval is open; a stuck approval fails fast. */
async function waitIdle() {
  let quiet = 0;
  let stuck = 0;
  await waitFor(async () => {
    const pending = await page.getByRole('button', { name: /^Approve/ }).count();
    const working = await busy();
    stuck = pending > 0 && !working ? stuck + 1 : 0;
    if (stuck >= 40) throw new Error('an unexpected approval is open');
    quiet = !working && pending === 0 ? quiet + 1 : 0;
    return quiet >= 4;
  }, 'the bots to finish');
}

/** Scrolls to the newest message, because a group opens at the first unread one. */
async function toLatest() {
  await log().hover();
  for (let i = 0; i < 3; i++) {
    await page.mouse.wheel(0, 20000);
    await sleep(400);
  }
  await sleep(800);
}

try {
  await page.goto(base + '/');
  await settled(2500);

  // Scene 0: a calm hold while the voice says what we do.
  rec.mark('plan_start');
  await sleep(4000);
  rec.mark('plan_end');

  // Scene 1: register the server for the workspace, with a read-only default token.
  rec.mark('reg_start');
  await rec.click(topNav('Settings'), { zoom: false });
  await settled();
  await rec.click(sideLink('MCP servers & GitLab'), { zoom: false });
  await settled();
  const form = page.getByRole('heading', { name: 'Register workspace MCP server' }).locator('..');
  await scrollTo(form, 90);
  if (dry) {
    for (const label of ['Display name', 'Slug', 'Canonical HTTPS endpoint']) await form.getByLabel(label).waitFor({ timeout: 5000 });
    await form.getByLabel('Auth scheme').selectOption('bearer');
    await form.getByLabel('Secret value (write-only)').waitFor({ timeout: 5000 });
    await form.getByRole('button', { name: 'Register MCP server' }).waitFor({ timeout: 5000 });
    await page.goto(base + novaPath + '/settings/integrations');
    await page.getByText('Register an MCP server in Workspace settings before assigning commands to this bot.').first().waitFor({ timeout: 20000 });
    await page.goto(base + '/');
    await settled();
    await rec.click(topNav('Team'), { zoom: false });
    await settled();
    await page.getByRole('link', { name: new RegExp(GROUP) }).first().waitFor({ timeout: 10000 });
    throw new Error('dry run: all menu paths found');
  }
  await rec.type(form.getByLabel('Display name'), MCP_NAME);
  await rec.type(form.getByLabel('Slug'), MCP_SLUG);
  await rec.type(form.getByLabel('Canonical HTTPS endpoint'), MCP_URL);
  const scheme = form.getByLabel('Auth scheme');
  await rec.focus(scheme, { durationMs: 1000 });
  await scheme.selectOption('bearer');
  await sleep(900);
  const workspaceToken = form.getByLabel('Secret value (write-only)');
  await pasteInto(workspaceToken, "JAN's READ-ONLY Gitea token (workspace default)", ['secret_paste', 'secret_pasted']);
  await rec.focus(workspaceToken, { durationMs: 2200, callout: 'Stays outside every sandbox' });
  await rec.click(form.getByRole('button', { name: 'Register MCP server' }));
  const sync = page.getByRole('button', { name: 'Sync tools' }).first();
  await sync.waitFor({ timeout: 20000 });
  await sleep(1200);
  rec.mark('reg_end');

  // Scene 2: fetch the tool catalog; registering grants no bot access.
  rec.mark('sync_start');
  await scrollTo(sync, 260);
  await rec.click(sync);
  const discovered = page.getByText(/^[1-9]\d* tools discovered$/).first();
  await discovered.waitFor({ timeout: 60000 });
  await sleep(1000);
  console.log(await discovered.innerText());
  await rec.focus(discovered.locator('..').locator('..'), { durationMs: 3200, callout: 'No bot access yet' });
  rec.mark('sync_end');

  // Scene 3: Nova's command policy.
  rec.mark('policy_start');
  await openNovaMcp();
  const panel = page.getByRole('heading', { name: 'Assigned MCP servers & command policy' });
  await scrollTo(panel, 90);
  await rec.focus(page.getByText('New tools: Blocked by default (fail-closed)').first(), { durationMs: 2200 });
  const filter = page.getByPlaceholder('Filter discovered tools…');
  await scrollTo(filter, 200);
  await rec.type(filter, 'pull_request', { zoom: false });
  await sleep(1000);
  await rec.click(policy('list_pull_requests', 'Allow'));
  await rec.click(policy('pull_request_read', 'Allow'));
  await rec.click(policy('pull_request_write', 'Ask approval'));
  await sleep(600);
  await rec.focus(page.getByRole('group', { name: 'pull_request_write', exact: true }).locator('xpath=ancestor::tr[1]'), { durationMs: 2600, callout: 'Merge only after approval' });
  rec.mark('policy_end');

  // Scene 3b: Nova's own token overrides the workspace token.
  rec.mark('token_start');
  const botToken = page.getByLabel('Bot token (optional)');
  await scrollTo(botToken, 260);
  await rec.focus(page.getByText('This bot inherits the workspace token.').first(), { durationMs: 2400 });
  await pasteInto(botToken, "NOVA's own Gitea token (write access)", ['token_paste', 'token_pasted']);
  await rec.focus(botToken, { durationMs: 2000, callout: "Nova's own Gitea token" });
  await rec.click(page.getByRole('button', { name: 'Save MCP policy' }));
  await page.getByText('MCP command policy saved.').first().waitFor({ timeout: 20000 });
  const own = page.getByText('This bot uses its own token.').first();
  await own.waitFor({ timeout: 20000 });
  await sleep(800);
  await rec.focus(own.locator('..'), { durationMs: 2600, callout: 'Overrides the workspace token' });
  rec.mark('token_end');

  // Scene 4: the task; reading runs, the merge stops at a card.
  rec.mark('task_start');
  await openGroup();
  await toLatest();
  await writeMessage([
    { mention: 'Nova' },
    { text: ` please review your pull request #${PR} and merge it if everything looks good. Use the Gitea MCP tools for this, not gt.` },
  ]);
  rec.mark('task_sent');
  const card = await waitFor(async () => ((await approveCommand().count()) > 0 ? approveCommand().last() : null), 'the MCP command card', { idleFails: true });
  await sleep(1500);
  const cardBox = card.locator('xpath=ancestor::*[contains(., "MCP command approval")][1]');
  const preview = await cardBox.innerText();
  if (!/merge/.test(preview)) console.log(`WARNING: the first command card is not the merge:\n${preview}`);
  rec.mark('card_seen');
  await rec.focus(cardBox, { durationMs: 3500, callout: 'One command, one approval' });
  rec.mark('task_end');

  // Scene 5: approve; Nova retries the same call, and the merge goes through.
  rec.mark('approve_start');
  await rec.click(card);
  await sleep(1500);
  rec.mark('approve_clicked');
  await waitFor(async () => (await gitea(`/pulls/${PR}`)).merged === true, 'the merge', { idleFails: true });
  await waitIdle();
  await toLatest();
  await sleep(1500);
  rec.mark('work_end');
  const merged = await gitea(`/pulls/${PR}`);
  console.log(`merged by ${merged.merged_by?.login}`);
  await rec.focus(log(), { durationMs: 4000, callout: 'Merged as Nova' });
  rec.mark('approve_end');

  // Scene 6: the decision log in Nova's MCP settings.
  rec.mark('log_start');
  await openNovaMcp();
  const decisions = page.getByRole('heading', { name: 'Command decision log' });
  await scrollTo(decisions, 90);
  await rec.focus(decisions.locator('..').locator('..'), { durationMs: 4500, callout: 'Every call is logged' });
  rec.mark('log_end');
} finally {
  await rec.finish();
  await session.browser.close();
}
