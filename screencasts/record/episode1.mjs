// Episode 1 "What is bot.Box?": records the demo workspace (Nova, Rex) end to end.
// Usage inside devenv: BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode1
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { login, handOver, startRecording, pause, sleep, VIEWPORT } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const outDir = path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'public', 'episode1');

const TASK =
  'Hi Nova! Please build a one-page landing page for a small café called "Bohne & Blatt": hero, menu, opening hours and contact. ' +
  'Save it as /home/bot/cafe/index.html and open it in Chromium on your desktop.';

/** Reads the bot ids from the fleet page; a reset demo may get new ids. */
async function botIds(page) {
  await page.goto(base + '/');
  await page.waitForLoadState('networkidle').catch(() => {});
  return page.$$eval('a[href^="/bots/"]', (as) => {
    const out = {};
    for (const a of as) {
      const m = a.getAttribute('href').match(/^\/bots\/([0-9a-f-]{36})$/);
      if (!m) continue;
      let el = a;
      for (let i = 0; i < 8 && el; i++) {
        el = el.parentElement;
        const t = el?.innerText ?? '';
        if (/\bNova\b/.test(t) && !/\bRex\b/.test(t)) { out.nova = m[1]; break; }
        if (/\bRex\b/.test(t) && !/\bNova\b/.test(t)) { out.rex = m[1]; break; }
      }
    }
    return out;
  });
}

/** Starts the sandboxes before recording, so the video never waits for Docker. */
async function startSandboxes(page, ids) {
  for (const id of Object.values(ids)) {
    await page.goto(`${base}/bots/${id}`);
    await page.waitForLoadState('networkidle').catch(() => {});
    await sleep(1500);
    const start = page.getByRole('button', { name: 'Start sandbox' });
    if (await start.isVisible().catch(() => false)) {
      await start.click();
      await page.getByRole('button', { name: 'Stop sandbox' }).waitFor({ timeout: 180000 });
    }
  }
  // The XFCE desktop and Chromium need a moment after the container is up.
  await sleep(15000);
}

/** Waits until a bot turn has started and ended, judged by the "Stop response" control. */
async function waitForTurn(page, { startTimeout = 90000, endTimeout = 15 * 60000 } = {}) {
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

/** Secret previews show parts of real values; keep them out of the video. */
async function blurSecretPreviews(page) {
  await page.evaluate(() => {
    for (const table of document.querySelectorAll('table')) {
      const i = [...table.querySelectorAll('th')].findIndex((th) => th.textContent.trim().toLowerCase() === 'preview');
      if (i < 0) continue;
      for (const tr of table.querySelectorAll('tbody tr')) {
        if (tr.children[i]) tr.children[i].style.filter = 'blur(7px)';
      }
    }
  });
}

const tab = (page, name) => page.locator('button,[role=tab]').filter({ hasText: new RegExp('^' + name) }).first();

const session = await login({ base, email: process.env.BOTBOX_DEMO_EMAIL, password: process.env.BOTBOX_DEMO_PASSWORD });
const ids = await botIds(session.page);
if (!ids.nova || !ids.rex) throw new Error(`bots Nova and Rex not found: ${JSON.stringify(ids)}`);
await startSandboxes(session.page, ids);
const nova = `${base}/bots/${ids.nova}`;

const rec = await startRecording({ browser: session.browser, storageState: await handOver(session), outDir });
const { page } = rec;
try {
  // Scene 2: the fleet page.
  await page.goto(base + '/');
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1200);
  rec.mark('fleet_start');
  await rec.focus(page.getByText('Sandboxes up', { exact: true }).locator('..'), { durationMs: 2600, zoom: false });
  await rec.focus(page.getByText('Spend', { exact: true }).locator('..'), { durationMs: 3200 });
  await rec.focus(page.getByText('Pending approvals', { exact: true }).locator('..'), { durationMs: 3000 });
  await rec.focus(page.getByText('Configured drivers', { exact: true }).locator('..'), { durationMs: 2200, zoom: false });
  await rec.focus(page.getByText('Nova', { exact: true }).first(), { durationMs: 3600 });
  await rec.focus(page.getByText('Rex', { exact: true }).first(), { durationMs: 3200 });
  await rec.focus(page.getByText('Compute drivers').first(), { durationMs: 2600, zoom: false });
  await pause(800, 1200);
  rec.mark('fleet_end');

  // Scenes 1 and 3: the task in the direct message.
  await rec.click(page.getByRole('link', { name: /open/i }).first(), { zoom: false });
  await page.waitForURL(nova);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(3500);
  const box = page.getByPlaceholder('Message Nova…');
  rec.mark('dm_type');
  await rec.type(box, TASK);
  await rec.click(page.getByRole('button', { name: /send/i }).last());
  rec.mark('dm_sent');
  await waitForTurn(page);
  rec.mark('work_done');
  await sleep(2000);
  // Let the viewer read the reply: scroll the chat up slowly, then back down.
  const chat = page.getByText('Session', { exact: true }).locator('..').locator('..');
  rec.mark('reply_start');
  await rec.focus(chat, { durationMs: 400 });
  for (let i = 0; i < 9; i++) {
    await page.mouse.wheel(0, -100);
    await sleep(900);
  }
  await sleep(1200);
  rec.mark('reply_end');
  await page.mouse.wheel(0, 4000);
  await pause();

  // Scene 5: tabs, terminal, files, takeover.
  rec.mark('tabs_start');
  await rec.click(tab(page, 'Actions'));
  await sleep(2200);
  await rec.click(tab(page, 'Terminal'));
  await rec.type(page.getByPlaceholder('echo hello'), 'ls -la ~/cafe');
  await rec.click(page.getByRole('button', { name: 'Run command' }));
  await sleep(2800);
  await rec.click(tab(page, 'Files'));
  await rec.click(page.getByText('cafe', { exact: true }).first());
  await rec.click(page.getByText('index.html', { exact: true }).first());
  await sleep(2600);
  await rec.click(tab(page, 'Desktop'), { zoom: false });
  await sleep(1200);
  await rec.click(page.getByRole('button', { name: 'Take control' }), { callout: 'Take control anytime' });
  await page.mouse.move(VIEWPORT.width * 0.72, VIEWPORT.height * 0.72, { steps: 30 });
  for (let i = 0; i < 3; i++) {
    await page.mouse.wheel(0, 320);
    await sleep(1100);
  }
  await page.mouse.wheel(0, -960);
  await sleep(1200);
  await rec.click(page.getByRole('button', { name: /^Hand back/ }).first());
  await sleep(1500);
  rec.mark('tabs_end');

  // Scene 4: a group chat with both bots.
  await page.goto(base + '/team');
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1200);
  rec.mark('group_start');
  await rec.click(page.getByText('New group chat').first());
  const dialog = page.getByRole('dialog');
  await rec.type(dialog.getByPlaceholder('docs-sprint'), 'cafe-website');
  await rec.type(dialog.getByPlaceholder('What should they get done together?'), 'Get the Bohne & Blatt landing page ready for launch.');
  await rec.click(dialog.getByRole('button', { name: /^Nova/ }));
  await rec.click(dialog.getByRole('button', { name: /^Rex/ }));
  const turns = dialog.locator('select').first();
  await rec.moveTo(turns);
  await turns.selectOption({ label: '10 turns' });
  await pause();
  await rec.click(dialog.getByRole('button', { name: 'Create group' }), { callout: 'Bots work as a team' });
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(2500);
  const groupBox = page.getByPlaceholder('Message the group');
  await rec.click(groupBox, { zoom: false });
  await groupBox.pressSequentially('@Nova', { delay: 45 });
  await page.keyboard.press('Escape');
  await groupBox.pressSequentially(' please describe the café landing page you just built in two sentences. ', { delay: 45 });
  await groupBox.pressSequentially('@Rex', { delay: 45 });
  await page.keyboard.press('Escape');
  await groupBox.pressSequentially(' then list three things you would test before launch.', { delay: 45 });
  await pause();
  await rec.click(page.getByRole('button', { name: /send/i }).last());
  await waitForTurn(page, { endTimeout: 8 * 60000 });
  await sleep(2500);
  rec.mark('group_end');

  // Scene 6: approvals, budgets and the egress proxy.
  await page.goto(nova);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(2000);
  await rec.type(page.getByPlaceholder('Message Nova…'), 'Please run exactly this command in your terminal and show me the output: curl -sI https://fonts.googleapis.com', { zoom: false });
  await rec.click(page.getByRole('button', { name: /send/i }).last(), { zoom: false });
  const approve = page.getByRole('button', { name: /^Approve host/ }).first();
  if (await approve.waitFor({ timeout: 120000 }).then(() => true, () => false)) {
    await sleep(800);
    rec.mark('appr_card');
    await rec.focus(page.getByText('New outbound host').first().locator('..').locator('..'), { durationMs: 3200 });
    rec.mark('appr_card_end');
  } else {
    console.log('no approval card appeared');
  }
  await page.goto(base + '/team');
  await page.waitForLoadState('networkidle').catch(() => {});
  await page.locator('aside, nav').getByText('Nova', { exact: true }).first().click();
  await sleep(2000);
  rec.mark('askbefore');
  await rec.focus(page.getByText('Always ask me before').first().locator('..'), { durationMs: 3500 });
  rec.mark('askbefore_end');
  await page.goto(base + '/team/approvals');
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1000);
  rec.mark('approvals');
  const card = page.getByText('New outbound host').first();
  if (await card.isVisible().catch(() => false)) await rec.focus(card.locator('..').locator('..'), { durationMs: 2800 });
  await rec.focus(page.getByText(/who can decide/i).first().locator('..'), { durationMs: 2800 });
  rec.mark('approvals_end');
  await page.goto(base + '/settings/budgets');
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1000);
  rec.mark('budgets');
  await rec.focus(page.getByText(/model prices/i).first(), { durationMs: 2500 });
  await page.mouse.wheel(0, 300);
  await sleep(1800);
  rec.mark('budgets_end');
  await page.goto(nova + '/secrets');
  await page.waitForLoadState('networkidle').catch(() => {});
  await blurSecretPreviews(page);
  const how = page.getByText('How a secret leaves the sandbox').first();
  const y = await how.evaluate((e) => e.getBoundingClientRect().top + window.scrollY);
  await page.evaluate((top) => window.scrollTo({ top: top - 120, behavior: 'smooth' }), y);
  await sleep(1500);
  rec.mark('secrets');
  await rec.focus(page.getByText('Sandbox sees placeholder').first(), { durationMs: 2600, callout: 'Secrets stay outside' });
  await rec.focus(page.getByText('Proxy matches destination').first(), { durationMs: 2400 });
  await rec.focus(page.getByText('Real token added at edge').first(), { durationMs: 2600 });
  rec.mark('secrets_end');
} finally {
  await rec.finish();
  await session.browser.close();
}
