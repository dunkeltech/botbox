// Episode 3 "Connect a model provider": Nova gets a Claude Pro / Max token.
// Starts from the end state of episode 2: Nova exists, no secrets, a model price.
//
// A person pastes the real token: run with BOTBOX_HEADED=1, and the script waits
// at the blurred "Secret value" field until something is pasted. The script never
// reads, prints or stores the token, and the field stays blurred in the video.
// BOTBOX_RESUME=usage re-records only the last scene, see below.
// Usage inside devenv: BOTBOX_HEADED=1 BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode3
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { login, handOver, startRecording, pause, sleep } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const outDir = process.env.BOTBOX_OUT_DIR ?? path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'public', 'episode3');
const HELLO = 'Hi Nova, please introduce yourself in two sentences.';
const PASTE_TIMEOUT_MS = 15 * 60000;

/**
 * Secret previews show the start and end of the value; keep them out of the
 * video. An observer blurs them again whenever React re-renders the table.
 */
async function blurSecretPreviews(page) {
  await page.evaluate(() => {
    const blur = () => {
      for (const table of document.querySelectorAll('table')) {
        const i = [...table.querySelectorAll('th')].findIndex((th) => th.textContent.trim().toLowerCase() === 'preview');
        if (i < 0) continue;
        for (const tr of table.querySelectorAll('tbody tr')) {
          if (tr.children[i] && tr.children[i].style.filter !== 'blur(8px)') tr.children[i].style.filter = 'blur(8px)';
        }
      }
    };
    blur();
    if (!window.__previewBlur) {
      window.__previewBlur = new MutationObserver(blur);
      window.__previewBlur.observe(document.body, { subtree: true, childList: true, characterData: true });
    }
  });
}

/** Waits until a bot turn has started and ended, judged by the "Stop response" control. */
async function waitForTurn(page, { startTimeout = 90000, endTimeout = 6 * 60000 } = {}) {
  const busy = page.getByRole('button', { name: /stop response/i });
  await busy.first().waitFor({ timeout: startTimeout }).catch(() => {});
  const t = Date.now();
  let quiet = 0;
  while (Date.now() - t < endTimeout) {
    await sleep(1000);
    quiet = (await busy.count()) === 0 ? quiet + 1 : 0;
    if (quiet >= 4) return;
  }
  throw new Error('bot turn did not finish in time');
}

const scrollTo = async (page, loc, offset = 110) => {
  const y = await loc.evaluate((e) => e.getBoundingClientRect().top + window.scrollY);
  await page.evaluate(([top, off]) => window.scrollTo({ top: top - off, behavior: 'smooth' }), [y, offset]);
  await sleep(1300);
};

/**
 * Scene 8: what the answer used. A Claude subscription runs outside the
 * sandbox (ADR 0011), so the secret's Uses counter stays at "Never used";
 * the usage shows up as subscription tokens in the bot's budget instead.
 */
async function recordUsage(rec, page) {
  await page.goto(nova);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1500);
  rec.mark('uses_start');
  await rec.click(page.getByRole('main').getByRole('link', { name: 'Settings', exact: true }), { zoom: false });
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1200);
  await rec.click(page.getByRole('link', { name: 'Budgets & usage' }), { zoom: false });
  await page.waitForURL(/\/settings\/budgets$/);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1500);
  const usage = page.getByRole('heading', { name: 'Subscription token usage' }).locator('..');
  await rec.focus(usage, { durationMs: 4500 });
  await pause();
  rec.mark('uses_end');
}

const session = await login({ base, email: process.env.BOTBOX_DEMO_EMAIL, password: process.env.BOTBOX_DEMO_PASSWORD });
await session.page.locator('a[href^="/bots/"]:not([href="/bots/new"])').first().waitFor({ timeout: 30000 });
const novaPath = await session.page.$$eval('a[href^="/bots/"]', (as) =>
  as.map((a) => a.getAttribute('href')).find((h) => /^\/bots\/[0-9a-f-]{36}$/.test(h ?? '')),
);
if (!novaPath) throw new Error('Nova not found: start from the end state of episode 2');
const nova = base + novaPath;

// The sandbox runs before recording, so the video never waits for Docker.
await session.page.goto(nova);
await session.page.waitForLoadState('networkidle').catch(() => {});
await sleep(1500);
const start = session.page.getByRole('button', { name: 'Start sandbox' });
if (await start.isVisible().catch(() => false)) {
  await start.click();
  await session.page.getByRole('button', { name: 'Stop sandbox' }).waitFor({ timeout: 240000 });
  await sleep(15000);
}

// BOTBOX_RESUME=usage records only scene 8 into public/episode3/take2; append it
// with `node record/merge-takes.mjs episode3 take2 test_end`.
const resume = process.env.BOTBOX_RESUME === 'usage';
const rec = await startRecording({
  browser: session.browser,
  storageState: await handOver(session),
  outDir: resume ? path.join(outDir, 'take2') : outDir,
});
const { page } = rec;
if (resume) {
  try {
    await recordUsage(rec, page);
  } finally {
    await rec.finish();
    await session.browser.close();
  }
  process.exit(0);
}
try {
  // BOTBOX_DRY_RUN=1 skips the chat message and stops at the token field, to
  // check the selectors without changing the workspace.
  const dry = !!process.env.BOTBOX_DRY_RUN;
  // Scene 1: Nova cannot answer yet.
  await page.goto(dry ? nova + '/secrets' : nova);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(2500);
  rec.mark('problem_start');
  if (!dry) {
    await rec.type(page.getByPlaceholder('Message Nova…'), HELLO);
    await rec.click(page.getByRole('button', { name: /send/i }).last(), { zoom: false });
  }
  const openCredentials = page.getByRole('link', { name: 'Open provider credentials' });
  if (!dry) {
    await openCredentials.waitFor({ timeout: 180000 });
    await sleep(1000);
    await rec.focus(openCredentials.locator('..'), { durationMs: 3200 });
  }
  rec.mark('problem_end');

  // Scene 2: the Secrets page and how a secret leaves the sandbox.
  rec.mark('how_start');
  if (!dry) await rec.click(openCredentials, { zoom: false });
  await page.waitForURL(/\/secrets$/);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1500);
  await rec.focus(page.getByRole('heading', { name: 'Nova · Secrets & network' }), { durationMs: 1800, zoom: false });
  const how = page.getByRole('region', { name: 'How a secret leaves the sandbox' });
  await scrollTo(page, how);
  // The list items have no box of their own; their headings do.
  const step = (name) => page.getByRole('heading', { name }).first().locator('..');
  await rec.focus(step('Sandbox sees placeholder'), { durationMs: 3200, callout: 'The bot only sees a placeholder' });
  await rec.focus(step('Proxy matches destination'), { durationMs: 3000 });
  await rec.focus(step('Real token added at edge'), { durationMs: 3200 });
  rec.mark('how_end');

  // Scene 3: the command for the token, run on your own machine.
  const cli = page.getByRole('region', { name: 'CLI subscriptions & tool access' });
  await scrollTo(page, cli);
  rec.mark('cmd_start');
  await rec.focus(cli.getByRole('tab', { name: 'Claude Pro / Max' }), { durationMs: 1500, zoom: false });
  await rec.focus(cli.getByText('claude setup-token', { exact: true }).first(), { durationMs: 3500 });
  rec.mark('cmd_end');

  // Scene 4: save the token. A person pastes it; the wait is cut.
  rec.mark('save_start');
  await rec.click(page.getByRole('button', { name: 'Configure Claude Pro / Max' }));
  await sleep(1200);
  const form = page.getByRole('form', { name: 'Add a secret' });
  await scrollTo(page, form, 90);
  await rec.focus(form.getByLabel('Secret name'), { durationMs: 1800 });
  const value = form.getByLabel('Secret value (write-only)');
  await value.evaluate((e) => {
    e.style.filter = 'blur(9px)';
  });
  await rec.click(value, { zoom: false });
  rec.mark('paste_wait');
  if (dry) throw new Error('dry run: stopped at the token field');
  console.log('\n>>> Paste the Claude token into the blurred "Secret value" field now. Do not click save.\n');
  await page.waitForFunction((el) => el.value.trim().length >= 20, await value.elementHandle(), { timeout: PASTE_TIMEOUT_MS, polling: 500 });
  await sleep(1500);
  rec.mark('paste_done');
  await rec.focus(value, { durationMs: 3800, callout: 'Write-only' });
  await blurSecretPreviews(page);
  await rec.click(form.getByRole('button', { name: 'Encrypt & save secret' }));
  const saved = page.getByText('Secret encrypted and stored outside the sandbox.').first();
  await saved.waitFor({ timeout: 30000 });
  await blurSecretPreviews(page);
  await rec.focus(saved, { durationMs: 2600 });
  rec.mark('save_end');

  // Scene 5: the secret in the table.
  rec.mark('table_start');
  await blurSecretPreviews(page);
  const row = page.locator('tr').filter({ hasText: 'llm-anthropic-oauth' }).first();
  await scrollTo(page, row, 220);
  await blurSecretPreviews(page);
  await rec.focus(row, { durationMs: 3600 });
  rec.mark('table_end');

  // Scene 6: the host of the secret is allowed automatically.
  const auto = page.getByRole('heading', { name: 'Auto-allowed hosts from active secrets' });
  if (await page.getByText('api.anthropic.com').count() < 2) {
    // The network section may only pick up the new secret after a reload.
    await page.reload();
    await page.waitForLoadState('networkidle').catch(() => {});
    await blurSecretPreviews(page);
  }
  await scrollTo(page, page.getByRole('heading', { name: 'Outbound network policy' }));
  rec.mark('net_start');
  await rec.focus(page.getByRole('radio', { name: /^Allowlist/ }).locator('..'), { durationMs: 2000 });
  await rec.focus(auto.locator('..'), { durationMs: 3200 });
  await rec.focus(page.getByRole('heading', { name: 'Allowed passthrough hosts' }).locator('..'), { durationMs: 2400 });
  rec.mark('net_end');

  // Scene 7: Nova answers.
  await page.goto(nova);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(2000);
  rec.mark('test_start');
  await rec.type(page.getByPlaceholder('Message Nova…'), HELLO);
  await rec.click(page.getByRole('button', { name: /send/i }).last(), { zoom: false });
  rec.mark('test_sent');
  await waitForTurn(page);
  await sleep(1500);
  rec.mark('test_answer');
  const log = page.getByRole('log', { name: 'Direct message history' });
  await rec.focus(log, { durationMs: 5000 });
  rec.mark('test_end');

  await recordUsage(rec, page);
} finally {
  await rec.finish();
  await session.browser.close();
}
