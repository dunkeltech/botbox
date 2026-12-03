// Episode 7 "Approvals": rules for when a bot must ask first, one approved
// request (a new host for a header photo) and one denied request (a push to
// the protected main branch). A denial starts no new bot turn, so Jan then
// tells Nova to open a pull request instead.
// Starts from the end state of episode 6: the group #speichenwerk exists
// without ask-before rules, main is protected in Gitea, and
// images.unsplash.com is neither allowed nor blocked for Nova.
// BOTBOX_DRY_RUN=1 walks all menus and changes nothing.
// Usage inside devenv: BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode7
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { login, handOver, startRecording, sleep, quietChromium } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const outDir = process.env.BOTBOX_OUT_DIR ?? path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'public', 'episode7');
const dry = !!process.env.BOTBOX_DRY_RUN;
const GROUP = 'speichenwerk';
const PHOTO_HOST = 'images.unsplash.com';
// A direct image link, so Nova needs no search page and goes straight to the new host.
const PHOTO_URL = process.env.BOTBOX_PHOTO_URL ?? '';
if (!PHOTO_URL.startsWith(`https://${PHOTO_HOST}/`)) throw new Error('Set BOTBOX_PHOTO_URL to an https://images.unsplash.com/... link');
const WORK_TIMEOUT_MS = 30 * 60000;
const GITEA = 'https://gitea.dunkel.tech';
const REPO = 'nova/speichenwerk';
// Chromium on the bot's desktop fetches component updates from changing CDN
// hosts (rr5---sn-….gvt1.com). With "New outbound hosts" on, each one would
// open a card and pause the group, so the wildcard is allowed before recording.
const BROWSER_UPDATES = '*.gvt1.com';

/** Reads the public Gitea API; the repository is public, so no token is needed. */
async function pulls(state) {
  const res = await fetch(`${GITEA}/api/v1/repos/${REPO}/pulls?state=${state}`);
  if (!res.ok) throw new Error(`Gitea pulls: ${res.status}`);
  return res.json();
}
if ((await pulls('open')).length > 0) throw new Error(`${REPO} already has an open pull request`);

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

// The story needs a host Nova has never used. Stop early otherwise.
{
  const p = session.page;
  await p.goto(base + novaPath + '/secrets');
  await p.waitForLoadState('networkidle').catch(() => {});
  await p.getByLabel('Add allowed host or wildcard').waitFor({ timeout: 20000 });
  if ((await p.getByText(PHOTO_HOST, { exact: true }).count()) > 0) throw new Error(`${PHOTO_HOST} is already in Nova's network policy`);
  if ((await p.getByRole('button', { name: `Remove ${BROWSER_UPDATES}` }).count()) === 0) {
    if (dry) console.log(`would allow ${BROWSER_UPDATES}`);
    else {
      await p.getByLabel('Add allowed host or wildcard').fill(BROWSER_UPDATES);
      await p.getByRole('button', { name: 'Add host' }).click();
      await p.getByRole('button', { name: 'Save outbound policy' }).click();
      await p.getByText('Outbound policy saved and applied.').first().waitFor({ timeout: 30000 });
      console.log(`allowed ${BROWSER_UPDATES}`);
    }
  }
}

// Both sandboxes run before recording, so the video never waits for Docker.
// The bot links are read from the fleet page, which lists every bot.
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
const topNav = (name) => page.getByRole('navigation', { name: 'Primary navigation' }).getByRole('link', { name, exact: true }).first();
const settled = async (ms = 1500) => {
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(ms);
};
const composer = () => page.getByPlaceholder('Message the group');
const log = () => page.getByRole('log', { name: 'Group messages' });
const toggle = (name) => page.getByRole('button', { name, exact: true }).first();

/** Opens the group from the Team sidebar, without zoom, so the path stays visible. */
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
 * with `idleFails`, when the bots go quiet without it: then a bot answered
 * differently than the story needs, and waiting longer would not help.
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

/**
 * Waits until no bot works and no approval is open. An approval that stays
 * open while every bot is idle is not part of the story, so it fails fast.
 */
async function waitIdle() {
  let quiet = 0;
  let stuck = 0;
  await waitFor(async () => {
    const open = await page.getByRole('button', { name: /^Approve/ }).count();
    const working = await busy();
    stuck = open > 0 && !working ? stuck + 1 : 0;
    if (stuck >= 40) throw new Error('an unexpected approval is open');
    quiet = !working && open === 0 ? quiet + 1 : 0;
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

  // Scene 1: the rules, in the group details.
  rec.mark('rules_start');
  await openGroup();
  const members = page.getByRole('heading', { name: 'Members' }).first();
  if (!(await members.isVisible().catch(() => false))) {
    await rec.click(page.getByRole('button', { name: 'Toggle conversation details' }).first(), { zoom: false });
    await sleep(1200);
  }
  const newHost = toggle('New outbound hosts');
  await newHost.scrollIntoViewIfNeeded();
  await sleep(1000);
  if ((await newHost.getAttribute('aria-pressed')) === 'true') throw new Error('group already has ask-before rules');
  if (dry) {
    await toggle('Pushing to a protected branch').waitFor({ timeout: 5000 });
    await toggle('Raising the budget').waitFor({ timeout: 5000 });
    await page.getByLabel('Custom phrase').waitFor({ timeout: 5000 });
    await page.getByRole('link', { name: 'Notifications and approvals' }).waitFor({ timeout: 5000 });
    await page.goto(base + novaPath + '/settings');
    await page.getByText('Always ask me before').first().waitFor({ timeout: 15000 });
    throw new Error('dry run: all controls found');
  }
  await rec.click(newHost);
  await sleep(800);
  await rec.click(toggle('Pushing to a protected branch'));
  await sleep(800);
  await rec.focus(toggle('Raising the budget'), { durationMs: 1800 });
  await rec.type(page.getByLabel('Custom phrase'), 'send an email', { zoom: false });
  await rec.click(page.getByRole('button', { name: 'Add rule' }));
  await sleep(1500);
  await rec.focus(page.getByText('Always ask me before').first().locator('..'), { durationMs: 2500, callout: 'Bots ask first' });
  rec.mark('rules_end');

  // Scene 2: Nova needs a new host; the group pauses.
  rec.mark('trigger_start');
  await writeMessage([
    { mention: 'Nova' },
    { text: ` please use this photo as the header image of the website: ${PHOTO_URL} Save a copy in the repo and add "Photo from Unsplash" with a link to unsplash.com in the footer; no need to look up the photographer. Work on your computer only, do not push yet.` },
  ]);
  rec.mark('trigger_sent');
  const hostCard = await waitFor(async () => {
    const b = page.getByRole('button', { name: /^Approve host/ });
    return (await b.count()) > 0 ? b.last() : null;
  }, 'the new host card', { idleFails: true });
  await sleep(1500);
  rec.mark('card_seen');
  const paused = page.getByText('Paused · waiting for approval').first();
  if (await paused.isVisible().catch(() => false)) await rec.focus(paused, { durationMs: 2200 });
  await rec.focus(hostCard.locator('xpath=ancestor::*[contains(., "New outbound host")][1]'), { durationMs: 3200, callout: 'The group waits' });
  rec.mark('trigger_end');

  // Scene 3: the approvals inbox behind the bell.
  rec.mark('inbox_start');
  await rec.click(page.getByRole('link', { name: 'Notifications and approvals' }), { zoom: false });
  await settled(2000);
  const row = page.getByText(/^Requested by Nova/).first();
  await row.waitFor({ timeout: 15000 });
  await rec.focus(row.locator('..').locator('..'), { durationMs: 3000 });
  await rec.focus(page.getByText('Who can decide').first().locator('..'), { durationMs: 3500 });
  rec.mark('inbox_end');

  // Scene 4: approve; Nova picks up where it left off.
  rec.mark('approve_start');
  await rec.click(page.getByRole('button', { name: /^Approve host/ }).first());
  await sleep(2000);
  const approvedTab = page.locator('button,[role=tab]').filter({ hasText: /^Approved \(/ }).first();
  if (await approvedTab.isVisible().catch(() => false)) {
    await rec.click(approvedTab, { zoom: false });
    await sleep(2200);
  }
  rec.mark('approve_clicked');
  await openGroup();
  await toLatest();
  rec.mark('work_start');
  await waitIdle();
  await toLatest();
  await sleep(1500);
  rec.mark('work_end');
  await rec.focus(log(), { durationMs: 4000 });
  rec.mark('approve_end');

  // Scene 5: a push to main is denied. The push stays blocked and the group
  // waits until a human says what to do instead.
  rec.mark('deny_start');
  await writeMessage([
    { mention: 'Nova' },
    { text: ' please commit the photo and push it straight to main with git push origin main.' },
  ]);
  rec.mark('deny_sent');
  const pushCard = await waitFor(async () => {
    const b = page.getByRole('button', { name: /^Approve push/ });
    return (await b.count()) > 0 ? b.last() : null;
  }, 'the protected push card', { idleFails: true });
  await sleep(1500);
  rec.mark('push_seen');
  const card = pushCard.locator('xpath=ancestor::*[contains(., "Protected push")][1]');
  await rec.focus(card, { durationMs: 3000 });
  await rec.click(card.getByRole('button', { name: 'Deny', exact: true }).first());
  rec.mark('deny_clicked');
  const denied = page.getByText('Denied · this request stays blocked').last();
  await denied.waitFor({ timeout: 30000 });
  await sleep(1200);
  await rec.focus(denied, { durationMs: 2500, callout: 'The push stays blocked' });
  rec.mark('deny_done');
  await writeMessage([
    { mention: 'Nova' },
    { text: ' no direct push to main, please. Push your branch and open a pull request for me to review.' },
  ]);
  rec.mark('redirect_sent');
  await waitFor(async () => (await pulls('open')).length > 0, 'the pull request', { idleFails: true });
  await waitIdle();
  await toLatest();
  await sleep(1500);
  rec.mark('pr_seen');
  await rec.focus(log(), { durationMs: 4500, callout: 'Branch and pull request instead' });
  rec.mark('deny_end');

  // Scene 6: the same kind of rules for direct messages, per bot.
  rec.mark('dm_start');
  await rec.click(topNav('Bots'), { zoom: false });
  await settled();
  await rec.click(page.locator(`a[href="${novaPath}"]`).first(), { zoom: false });
  await settled(2000);
  await rec.click(page.getByRole('main').getByRole('link', { name: 'Settings', exact: true }), { zoom: false });
  await settled();
  const dmRules = page.getByText('Always ask me before').first();
  await dmRules.scrollIntoViewIfNeeded();
  await sleep(1200);
  await rec.focus(dmRules.locator('..'), { durationMs: 4000 });
  rec.mark('dm_end');
} finally {
  await rec.finish();
  await session.browser.close();
}
