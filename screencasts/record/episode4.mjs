// Episode 4 "Your first task in a direct message": Nova asks first, builds the
// Speichenwerk website, takes changes, queues a message and has a turn stopped.
// Needs Nova with a working Claude credential, an empty direct message and no
// ~/speichenwerk yet. Runs five real turns.
// Usage inside devenv: BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode4
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { login, handOver, startRecording, pause, sleep } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const outDir = process.env.BOTBOX_OUT_DIR ?? path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'public', 'episode4');

// The task invites a question, so the episode can show that Nova asks
// instead of guessing. The answer covers what a bot usually asks for.
const TASK =
  'Hi Nova! Please build a one-page website for Speichenwerk, a small bike repair shop. ' +
  'Save it in ~/speichenwerk and open it in the browser on your desktop. Before you start, ask me up to three short questions.';
const ANSWER =
  'Speichenwerk is in Leipzig, Lindenstraße 12. Open Tue–Fri 10–18 and Sat 10–14. ' +
  'Services: repairs, yearly inspection and e-bike service. Phone 0341 123456. ' +
  'Write it in English, with a calm green and black look. No external fonts or images, please.';
const CHANGE = 'Looks good! Please make the headline bigger and add a price list, then reload the page in your browser.';
const QUEUED = "Also add a big 'Book a repair' button.";
const CONTINUE = "Please add the 'Book a repair' button below the headline, in green, and reload the page in your browser.";

const busy = (page) => page.getByRole('button', { name: /^Stop response/ });

/** Waits until a turn has started and then stayed finished for a few seconds. */
async function waitForTurn(page, { startTimeout = 120000, endTimeout = 15 * 60000 } = {}) {
  await busy(page).first().waitFor({ timeout: startTimeout }).catch(() => {});
  const t = Date.now();
  let quiet = 0;
  while (Date.now() - t < endTimeout) {
    await sleep(1000);
    // A pending approval pauses the turn until a person decides; stop early
    // with the host instead of waiting for the timeout.
    const card = page.getByRole('button', { name: /^Approve host/ });
    if ((await card.count()) > 0) {
      const host = await page.getByText('New outbound host').first().locator('..').locator('..').innerText().catch(() => '');
      throw new Error(`turn waits for an approval: ${host.replace(/\s+/g, ' ').slice(0, 160)}`);
    }
    quiet = (await busy(page).count()) === 0 ? quiet + 1 : 0;
    if (quiet >= 4) return;
  }
  throw new Error('bot turn did not finish in time');
}

const tab = (page, name) => page.locator('button,[role=tab]').filter({ hasText: new RegExp('^' + name) }).first();

const session = await login({ base, email: process.env.BOTBOX_DEMO_EMAIL, password: process.env.BOTBOX_DEMO_PASSWORD });
await session.page.locator('a[href^="/bots/"]:not([href="/bots/new"])').first().waitFor({ timeout: 30000 });
const nova = await session.page.$$eval('a[href^="/bots/"]', (as) => {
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
if (!nova) throw new Error('Nova not found');
const novaUrl = base + nova;

// Claude Code waits for its background shells, so a web server Nova starts
// for its browser would keep the turn open forever. A detached server avoids
// that until the agent ends turns on its own. Added before recording, so it is
// not part of the video.
const KB_TITLE = 'Local web servers';
const KB_CONTENT =
  'When you need a local web server for your browser, start it fully detached, for example: ' +
  'setsid nohup python3 -m http.server 8080 --directory ~/speichenwerk >/dev/null 2>&1 & ' +
  'Never run a server in the foreground or as a background job of your shell, or your turn cannot finish.';
await session.page.goto(novaUrl + '/settings/knowledge');
await session.page.waitForLoadState('networkidle').catch(() => {});
await sleep(1500);
if ((await session.page.getByText(KB_TITLE, { exact: true }).count()) === 0) {
  await session.page.getByRole('button', { name: 'Add memory' }).first().click();
  await session.page.getByLabel('Title').fill(KB_TITLE);
  await session.page.getByLabel('Knowledge content').fill(KB_CONTENT);
  await session.page.getByText('Always in context', { exact: true }).first().click();
  await session.page.getByRole('button', { name: 'Save memory' }).click();
  await session.page.getByText(KB_TITLE, { exact: true }).first().waitFor({ timeout: 15000 });
}

// The sandbox runs before recording, so the video never waits for Docker.
await session.page.goto(novaUrl);
await session.page.waitForLoadState('networkidle').catch(() => {});
await sleep(1500);
const start = session.page.getByRole('button', { name: 'Start sandbox' });
if (await start.isVisible().catch(() => false)) {
  await start.click();
  await session.page.getByRole('button', { name: 'Stop sandbox' }).waitFor({ timeout: 240000 });
  await sleep(15000);
}

const rec = await startRecording({ browser: session.browser, storageState: await handOver(session), outDir });
const { page } = rec;
const box = () => page.getByPlaceholder('Message Nova…');
const send = () => rec.click(page.getByRole('button', { name: /^send/i }).last(), { zoom: false });
const log = () => page.getByRole('log', { name: 'Direct message history' });
// The page polls the chat history, which lists the turns with their status.
// Reading it tells which turn runs, which the DOM does not show for queued ones.
let turns = [];
page.on('response', async (res) => {
  const url = res.url();
  if (!url.includes('/conversations/') || url.includes('before=') || res.request().method() !== 'GET') return;
  const body = await res.json().catch(() => null);
  if (Array.isArray(body?.turns)) turns = body.turns;
});
const runningTurnId = () => turns.find((t) => t.status === 'running')?.id ?? null;
try {
  await page.goto(novaUrl);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(2500);

  // Scene 1: the task.
  rec.mark('task_start');
  await rec.focus(page.getByText('This direct message is private', { exact: false }).first(), { durationMs: 2200 });
  await rec.type(box(), TASK);
  await send();
  rec.mark('task_sent');

  // Scene 2: Nova asks first.
  await waitForTurn(page);
  await sleep(1500);
  rec.mark('question_start');
  await rec.focus(log(), { durationMs: 5500, callout: 'Nova asks first' });
  rec.mark('question_end');

  // Scene 3: our answer. Scene 4: Nova builds, watched on the desktop.
  rec.mark('answer_start');
  await rec.type(box(), ANSWER, { zoom: false });
  await send();
  rec.mark('build_start');
  await waitForTurn(page);
  await sleep(2000);
  rec.mark('build_end');

  // Scene 5: the tool calls.
  rec.mark('tools_start');
  await rec.click(tab(page, 'Tool calls'));
  await sleep(1500);
  const step = page.getByRole('button', { name: 'Show step details' });
  if ((await step.count()) === 0) {
    const group = page.locator('button[aria-expanded="false"]').first();
    if (await group.isVisible().catch(() => false)) await rec.click(group, { zoom: false });
    await sleep(800);
  }
  const target = (await step.count()) > 2 ? step.nth(2) : step.first();
  await rec.click(target);
  await sleep(800);
  await rec.focus(page.getByText('Parameters', { exact: true }).first().locator('..').locator('..'), { durationMs: 4200, callout: 'Every step is logged' });
  rec.mark('tools_end');

  // Scene 6: the result in the chat and in the files.
  rec.mark('result_start');
  await rec.focus(log(), { durationMs: 3500 });
  await rec.click(tab(page, 'Files'));
  await sleep(1500);
  await rec.click(page.getByText('speichenwerk', { exact: true }).first());
  await sleep(1200);
  await rec.click(page.getByText('index.html', { exact: true }).first());
  await sleep(2500);
  await rec.click(tab(page, 'Desktop'), { zoom: false });
  await sleep(1500);
  rec.mark('result_end');

  // Scene 7: a change, and a second message while Nova works.
  rec.mark('change_start');
  await rec.type(box(), CHANGE, { zoom: false });
  await send();
  await busy(page).first().waitFor({ timeout: 120000 });
  await sleep(5000);
  const changeTurn = runningTurnId();
  await rec.type(box(), QUEUED, { zoom: false });
  await send();
  // The status bar always shows the running turn, so a queued second message
  // has no badge of its own; point at the message itself.
  const queuedMsg = log().getByText(QUEUED, { exact: true }).last();
  await queuedMsg.waitFor({ timeout: 30000 });
  await sleep(600);
  await rec.focus(queuedMsg, { durationMs: 3500, callout: 'Messages queue up' });
  rec.mark('change_end');

  // Scene 8: stop the queued turn once it runs, then continue.
  const t0 = Date.now();
  while (!(runningTurnId() && runningTurnId() !== changeTurn)) {
    if (Date.now() - t0 > 15 * 60000) throw new Error('queued turn did not start');
    await sleep(1000);
  }
  await busy(page).first().waitFor({ timeout: 120000 });
  await sleep(6000);
  rec.mark('stop_start');
  await rec.click(busy(page).first());
  const stopped = page.getByText('This bot’s turn was stopped. Send another message to continue.').first();
  await stopped.waitFor({ timeout: 60000 });
  await sleep(800);
  await rec.focus(stopped, { durationMs: 2800 });
  await rec.type(box(), CONTINUE, { zoom: false });
  await send();
  rec.mark('stop_sent');
  await waitForTurn(page);
  await sleep(2500);
  rec.mark('stop_end');

  // Scene 9: the final page on Nova's desktop.
  rec.mark('final_start');
  await rec.focus(page.locator('canvas').first(), { durationMs: 4500 });
  await pause();
  rec.mark('final_end');
} finally {
  await rec.finish();
  await session.browser.close();
}
