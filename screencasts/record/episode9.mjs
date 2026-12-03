// Episode 9 "Budgets", the last episode: a workspace monthly cap, a tiny daily
// cap for Nova, a task that runs into it, the raise request in the inbox, a
// failed approval while the cap is unchanged, the raise, and Nova finishing.
// Starts from the end state of episode 8 with no budgets set, no open
// approvals and no spend by Nova on the current UTC day.
// BOTBOX_DRY_RUN=1 walks all menus and changes nothing.
// Usage inside devenv: BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode9
import { execFileSync } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { login, handOver, startRecording, sleep, quietChromium } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const outDir = process.env.BOTBOX_OUT_DIR ?? path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'public', 'episode9');
const dry = !!process.env.BOTBOX_DRY_RUN;
const WORKSPACE_CAP = '50';
// Small enough that the first requests of a website task use it up, big
// enough that Nova visibly starts working before the stop. A 30 cent cap was
// too high: with a warm cache Nova finished the whole task for $0.298.
const NOVA_CAP = '0.15';
const NOVA_RAISED_CAP = '2';
const TASK = ' please add an "Opening hours" section to the Speichenwerk website on your computer (Mon–Fri 9–18, Sat 10–14), check it in your browser at desktop and phone width, and commit it on a new branch. Do not push.';
const WORK_TIMEOUT_MS = 20 * 60000;

/** Runs one read-only query in the local Postgres container. */
function sql(query) {
  return execFileSync('docker', ['exec', 'botbox-postgres-1', 'sh', '-c', `psql -U \${POSTGRES_USER:-postgres} -d \${POSTGRES_DB:-botbox} -At -c "${query}"`]).toString().trim();
}

// The demo needs predictable numbers: no caps yet, nothing pending, and no
// spend by Nova today, so the 30 cent cap is reached a few requests in.
if (sql('select count(*) from budgets') !== '0') throw new Error('a budget is already set');
if (sql("select count(*) from approvals where status = 'pending'") !== '0') throw new Error('an approval is still open');
const spentToday = Number(sql("select coalesce(sum(u.internal_charge_micros), 0) from usage_records u join bots b on b.id = u.bot_id where b.name = 'Nova' and u.created_at >= date_trunc('day', now())"));
if (spentToday > 20000) throw new Error(`Nova already spent $${(spentToday / 1e6).toFixed(2)} today`);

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

// Nova's sandbox runs before recording, so the video never waits for Docker.
await session.page.goto(base + novaPath);
await session.page.waitForLoadState('networkidle').catch(() => {});
await sleep(1500);
{
  const start = session.page.getByRole('button', { name: 'Start sandbox' });
  if (await start.isVisible().catch(() => false)) {
    await start.click();
    await session.page.getByRole('button', { name: 'Stop sandbox' }).waitFor({ timeout: 240000 });
    await sleep(15000);
  }
}
if (!dry) {
  quietChromium(novaPath.split('/').pop());
  console.log('chromium quiet');
}

const rec = await startRecording({ browser: session.browser, storageState: await handOver(session), outDir });
const { page } = rec;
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
const toTop = async () => {
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'smooth' }));
  await sleep(900);
};
const composer = () => page.getByPlaceholder('Message Nova…');
const busy = () => page.getByRole('button', { name: /^Stop response/ });
const exhausted = () => page.getByText('Budget exhausted. An administrator must raise the limit.');
const approveRaise = () => page.getByRole('button', { name: /^Approve budget raise/ });

/** Bots → Nova, without zoom, so the path stays visible. */
async function openNova() {
  await toTop();
  await rec.click(topNav('Bots'), { zoom: false });
  await settled();
  await rec.click(page.locator(`a[href="${novaPath}"]`).first(), { zoom: false });
  await settled(2000);
}

/** Bots → Nova → Settings → Budgets & usage. */
async function openNovaBudgets() {
  await openNova();
  await rec.click(page.getByRole('main').getByRole('link', { name: 'Settings', exact: true }), { zoom: false });
  await settled();
  await rec.click(sideLink('Budgets & usage'), { zoom: false });
  await settled();
}

/** Types a message to Nova and sends it, without zoom. */
async function tellNova(text) {
  await rec.type(composer(), text, { zoom: false });
  await sleep(600);
  await rec.click(page.getByRole('button', { name: /^send/i }).last(), { zoom: false });
}

/** Waits until Nova's turn has started and ended, or `done` holds. */
async function waitForTurn(done, what) {
  await busy().first().waitFor({ timeout: 60000 }).catch(() => {});
  const t = Date.now();
  let quiet = 0;
  while (Date.now() - t < WORK_TIMEOUT_MS) {
    await sleep(1500);
    if ((await page.getByRole('button', { name: 'Provide secret securely' }).count()) > 0) throw new Error('Nova asks for a secret');
    if (await done()) return;
    quiet = (await busy().count()) > 0 ? 0 : quiet + 1;
    if (quiet >= 6) throw new Error(`Nova stopped without ${what}`);
  }
  throw new Error(`timed out waiting for ${what}`);
}

/** Scrolls the direct message to its newest entry. */
async function toLatest() {
  const log = page.getByRole('log', { name: 'Direct message history' });
  await log.hover();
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

  // Scene 1: model prices, subscription usage and the workspace cap.
  rec.mark('ws_start');
  await rec.click(topNav('Settings'), { zoom: false });
  await settled();
  await rec.click(sideLink('Budgets & model prices'), { zoom: false });
  await settled();
  const limit = page.getByLabel('Limit (USD)');
  if (dry) {
    await limit.waitFor({ timeout: 10000 });
    await page.getByRole('button', { name: 'Save budget' }).waitFor({ timeout: 5000 });
    await page.getByText('Count subscription usage toward budgets').first().waitFor({ timeout: 5000 });
    await page.getByText('claude-opus-5-5').first().waitFor({ timeout: 5000 });
    await page.goto(base + novaPath + '/settings/budgets');
    await page.getByLabel('Daily limit (USD)').waitFor({ timeout: 15000 });
    await page.getByRole('button', { name: 'Save bot limits' }).waitFor({ timeout: 5000 });
    await page.goto(base + novaPath);
    await composer().waitFor({ timeout: 15000 });
    await page.getByRole('link', { name: 'Notifications and approvals' }).waitFor({ timeout: 5000 });
    throw new Error('dry run: all menu paths found');
  }
  const prices = page.getByText('claude-opus-5-5').first();
  await scrollTo(prices, 260);
  await rec.focus(prices.locator('xpath=ancestor::*[self::tr or self::li or self::div][1]'), { durationMs: 2600, callout: 'Price per million tokens' });
  const policy = page.getByText('Count subscription usage toward budgets').first();
  await scrollTo(policy, 260);
  await rec.focus(policy.locator('..'), { durationMs: 2600 });
  await scrollTo(limit, 260);
  await rec.type(limit, WORKSPACE_CAP);
  await rec.click(page.getByRole('button', { name: 'Save budget' }));
  const monthly = page.getByText(/^Monthly spend:/).first();
  await monthly.waitFor({ timeout: 20000 });
  await sleep(1000);
  await rec.focus(monthly.locator('..'), { durationMs: 2600, callout: 'Cap for the whole workspace' });
  rec.mark('ws_end');

  // Scene 2: Nova's own caps.
  rec.mark('bot_start');
  await openNovaBudgets();
  const daily = page.getByLabel('Daily limit (USD)');
  await scrollTo(daily, 300);
  await rec.type(daily, NOVA_CAP);
  await rec.click(page.getByRole('button', { name: 'Save bot limits' }));
  const dailySpend = page.getByText(/^Daily spend:/).first();
  await dailySpend.waitFor({ timeout: 20000 });
  await sleep(800);
  await scrollTo(dailySpend, 300);
  await rec.focus(dailySpend.locator('..').locator('..'), { durationMs: 3200, callout: '80% warn · 100% stop' });
  rec.mark('bot_end');

  // Scene 3: a task that runs into the cap.
  await toTop();
  rec.mark('task_start');
  await rec.click(page.getByRole('link', { name: 'Back to workspace' }).first(), { zoom: false });
  await settled(2000);
  await tellNova('Hi Nova,' + TASK);
  rec.mark('task_sent');
  await waitForTurn(async () => (await exhausted().count()) > 0 && (await busy().count()) === 0, 'the budget stop');
  await toLatest();
  await sleep(1500);
  rec.mark('stop_seen');
  await rec.focus(exhausted().last(), { durationMs: 3500, callout: 'Stopped at the cap' });
  rec.mark('task_end');

  // Scene 4: the raise request in the inbox; approving alone is refused.
  rec.mark('inbox_start');
  await toTop();
  await rec.click(page.getByRole('link', { name: 'Notifications and approvals' }), { zoom: false });
  await settled(2000);
  const raise = approveRaise().first();
  await raise.waitFor({ timeout: 20000 });
  const card = raise.locator('xpath=ancestor::*[contains(., "Raise the budget")][1]');
  await rec.focus(card, { durationMs: 3000 });
  await rec.focus(page.getByText('Who can decide').first().locator('..'), { durationMs: 2600 });
  await rec.click(raise);
  const refused = page.getByText('The budget cap was not raised.').first();
  const shown = await refused.waitFor({ timeout: 10000 }).then(() => true, () => false);
  if (shown) await rec.focus(refused, { durationMs: 2800, callout: 'Raise the cap first' });
  else console.log('WARNING: no "cap not raised" message after the early approval');
  rec.mark('inbox_end');

  // Scene 5: raise Nova's daily cap, then approve.
  rec.mark('raise_start');
  await openNovaBudgets();
  const daily2 = page.getByLabel('Daily limit (USD)');
  await scrollTo(daily2, 300);
  await daily2.fill('');
  await rec.type(daily2, NOVA_RAISED_CAP);
  await rec.click(page.getByRole('button', { name: 'Save bot limits' }));
  await page.getByText(/\$2\.00/).first().waitFor({ timeout: 20000 });
  await sleep(800);
  await toTop();
  await rec.click(page.getByRole('link', { name: 'Notifications and approvals' }), { zoom: false });
  await settled(2000);
  await rec.click(approveRaise().first());
  await page.getByRole('button', { name: /^Approve budget raise/ }).first().waitFor({ state: 'detached', timeout: 20000 }).catch(() => {});
  await sleep(1500);
  const approvedTab = page.locator('button,[role=tab]').filter({ hasText: /^Approved \(/ }).first();
  if (await approvedTab.isVisible().catch(() => false)) {
    await rec.click(approvedTab, { zoom: false });
    await sleep(2000);
  }
  rec.mark('raise_end');

  // Scene 6: Nova continues within the new cap.
  rec.mark('cont_start');
  await openNova();
  await toLatest();
  await tellNova('The budget is raised. Please continue where you stopped.');
  rec.mark('cont_sent');
  // The turn is done once its stop button is gone again.
  await waitForTurn(async () => (await busy().count()) === 0, 'the finished task');
  if ((await exhausted().count()) > 2) console.log('WARNING: Nova hit a budget limit again');
  await toLatest();
  await sleep(1500);
  rec.mark('cont_done');
  await rec.focus(page.getByRole('log', { name: 'Direct message history' }), { durationMs: 4000, callout: 'Done within the new cap' });
  rec.mark('cont_end');
} finally {
  await rec.finish();
  await session.browser.close();
}
