// Episode 2 "Create your first bot": creates Nova in an empty workspace, starts
// its computer, takes over the desktop and allows a first outbound host.
// Needs a workspace without bots and a model price for the chosen model.
// Usage inside devenv: BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode2
//
// BOTBOX_RESUME=tour records only the tour (scene 8 onwards) of an existing Nova
// into public/episode2/take2; `node record/merge-takes.mjs episode2 take2 desktop_end`
// then appends it to the first take. This saves a workspace reset when only the
// end of a recording went wrong.
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { login, handOver, startRecording, pause, sleep } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const outDir = process.env.BOTBOX_OUT_DIR ?? path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'public', 'episode2');

// This seed draws the same robot as public/brand/nova.svg, so the new Nova
// matches the Nova of the intro, the end card and episode 1.
const NOVA_SEED = 'nova-04be';
const ROLE = 'You are a frontend developer for small websites.';
const MODEL = process.env.BOTBOX_DEMO_MODEL ?? 'claude-sonnet-5-5';
// Not on the allowlist of a new bot, so the request needs a decision first.
const SITE = 'botbox.dunkel.tech';
// With https, Chromium sends CONNECT and shows its own error page for the blocked
// tunnel. A plain http request would only get the proxy's terse 404.
const SITE_URL = `https://${SITE}`;

const tab = (page, name) => page.locator('button,[role=tab]').filter({ hasText: new RegExp('^' + name) }).first();

/** Scenes 1–7: the empty fleet, the bot builder and the first start. */
async function recordCreate(rec, page) {
  // Scene 1: the empty fleet.
  await page.goto(base + '/');
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1200);
  rec.mark('fleet_start');
  await rec.focus(page.getByText('Sandboxes up', { exact: true }).locator('..'), { durationMs: 2200, zoom: false });
  await rec.focus(page.getByRole('heading', { name: 'No bots in this workspace yet' }), { durationMs: 3200 });
  await pause(600, 900);
  rec.mark('fleet_end');

  // Scene 2: identity.
  rec.mark('identity_start');
  await rec.click(page.getByRole('main').getByRole('link', { name: 'New bot' }).last(), { zoom: false });
  await page.waitForURL(base + '/bots/new');
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1500);
  await rec.type(page.getByLabel('Bot name'), 'Nova');
  const reroll = page.getByRole('button', { name: 'Reroll' });
  await rec.click(reroll);
  await sleep(700);
  await rec.click(reroll);
  await sleep(700);
  // Replace the random seed with Nova's series seed, typed so viewers see it.
  const seed = page.getByLabel('Seed');
  await rec.moveTo(seed);
  await seed.click({ clickCount: 3 });
  await seed.pressSequentially(NOVA_SEED, { delay: 45 });
  await rec.focus(seed.locator('..').locator('..'), { durationMs: 1800, callout: 'Same seed, same robot' });
  for (const mood of ['Thinking', 'Action', 'Offline', 'Idle']) {
    await rec.click(page.getByRole('button', { name: mood, exact: true }));
    await sleep(900);
  }
  rec.mark('identity_end');

  // Scene 3: the role.
  rec.mark('role_start');
  await rec.type(page.getByLabel('Global role & responsibilities'), ROLE);
  await sleep(1200);
  rec.mark('role_end');

  // Scene 4: the brain. Native select popups are not part of the page video,
  // so the camera rests on the fields instead of opening the lists.
  rec.mark('brain_start');
  await rec.focus(page.getByRole('heading', { name: 'Brain' }).locator('..').locator('..'), { durationMs: 1500, zoom: false });
  await rec.focus(page.getByLabel('CLI agent'), { durationMs: 3200 });
  const model = page.getByLabel('Model identifier');
  await rec.click(model);
  await model.selectOption(MODEL);
  await rec.focus(model, { durationMs: 2600 });
  rec.mark('brain_end');

  // Scene 5: the computer.
  rec.mark('computer_start');
  await rec.click(page.getByRole('radio', { name: 'Docker' }));
  await rec.focus(page.getByLabel('Reply language'), { durationMs: 1600 });
  const turn = page.getByLabel('Maximum turn duration (minutes)');
  await rec.moveTo(turn);
  await turn.click({ clickCount: 3 });
  await turn.pressSequentially('15', { delay: 120 });
  await pause();
  await rec.focus(page.getByRole('heading', { name: 'What gets created' }).locator('..'), { durationMs: 4200 });
  rec.mark('computer_end');

  // BOTBOX_DRY_RUN=1 stops before anything is saved, to check the selectors.
  if (process.env.BOTBOX_DRY_RUN) throw new Error('dry run: stopped before Create bot');

  // Scene 6: create.
  rec.mark('create_start');
  await rec.focus(page.getByRole('group', { name: 'Always ask me before' }), { durationMs: 1500, zoom: false });
  await rec.click(page.getByRole('button', { name: 'Create bot' }));
  await page.waitForURL((u) => /^\/bots\/[0-9a-f-]{36}$/.test(u.pathname), { timeout: 30000 });
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(2500);
  rec.mark('create_end');

  // Scene 7: start the computer. The wait for Docker is cut out in the composition.
  const start = page.getByRole('button', { name: 'Start sandbox' });
  if (await start.isVisible().catch(() => false)) {
    rec.mark('start_click');
    await rec.click(start);
  } else {
    rec.mark('start_click');
    await sleep(1500);
  }
  rec.mark('start_wait');
  await page.getByRole('button', { name: 'Stop sandbox' }).waitFor({ timeout: 240000 });
  await page.getByText('View only', { exact: true }).first().waitFor({ timeout: 120000 }).catch(() => {});
  // The XFCE desktop needs a moment after noVNC connects.
  await sleep(12000);
  rec.mark('desktop_ready');
  const canvas = page.locator('canvas').first();
  await rec.focus(page.getByText('View only', { exact: true }).first(), { durationMs: 2200 });
  await rec.focus(canvas, { durationMs: 2500, zoom: false });
  rec.mark('desktop_end');

}

/** Scenes 8–11 on Nova's page: takeover, a blocked website, terminal, files, allowlist. */
async function recordTour(rec, page) {
  const canvas = page.locator('canvas').first();
  // Scene 8: take control and try to open a website in Nova's browser. The
  // egress proxy blocks every host that is not on the allowlist yet.
  // The takeover banner moves the desktop down, so its box is read after each takeover.
  let desktop = await canvas.boundingBox();
  const region = (x, y, w, h) => ({ x: desktop.x + desktop.width * x, y: desktop.y + desktop.height * y, width: desktop.width * w, height: desktop.height * h });
  const takeControl = async (opts = {}) => {
    await rec.click(page.getByRole('button', { name: 'Take control' }).first(), opts);
    await page.getByText('You have control', { exact: true }).first().waitFor({ timeout: 15000 }).catch(() => {});
    await sleep(1000);
    desktop = await canvas.boundingBox();
  };
  // Keys reach the desktop only while the canvas has focus; a click into the
  // empty browser page gives it focus without changing anything.
  const focusDesktop = async () => {
    const r = region(0.4, 0.45, 0.2, 0.2);
    await page.mouse.move(r.x + r.width / 2, r.y + r.height / 2, { steps: 25 });
    await page.mouse.click(r.x + r.width / 2, r.y + r.height / 2);
    await sleep(400);
  };
  rec.mark('control_start');
  await takeControl({ callout: 'Take control anytime' });
  await focusDesktop();
  rec.mark('browse_start');
  await page.keyboard.press('Control+l');
  await sleep(500);
  const addressBar = region(0, 0, 0.6, 0.12);
  const typing = rec.focusRect(addressBar, { durationMs: 2600 });
  await page.keyboard.type(SITE_URL, { delay: 70 });
  await typing;
  await page.keyboard.press('Enter');
  await sleep(4000);
  await rec.focusRect(region(0.15, 0.15, 0.7, 0.5), { durationMs: 3500, callout: 'Unknown hosts are blocked' });
  rec.mark('browse_end');

  // Scene 9: terminal and files, still in control.
  rec.mark('tools_start');
  await rec.click(tab(page, 'Terminal'));
  await rec.type(page.getByPlaceholder('echo hello'), 'ls -la ~');
  await rec.click(page.getByRole('button', { name: 'Run command' }));
  await sleep(3500);
  await rec.click(tab(page, 'Files'));
  await sleep(3000);
  await rec.click(tab(page, 'Desktop'), { zoom: false });
  await sleep(1500);
  await rec.click(page.getByRole('button', { name: /^Hand back/ }).first());
  await sleep(2000);
  rec.mark('tools_end');

  // Scene 10: allow the host in the egress log, then reload the page.
  rec.mark('allow_start');
  await rec.click(page.getByRole('banner').getByRole('link', { name: 'Secrets' }), { zoom: false });
  await page.waitForURL(/\/secrets$/);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1200);
  const egress = page.locator('#egress-activity-heading');
  await egress.evaluate((e) => e.scrollIntoView({ behavior: 'smooth', block: 'start' }));
  await sleep(1500);
  const refresh = page.getByRole('button', { name: 'Refresh' }).first();
  if (await refresh.isVisible().catch(() => false)) {
    await rec.click(refresh, { zoom: false });
    await sleep(1500);
  }
  // The log also lists the browser's search suggestions; the search box
  // narrows it to the host we just tried.
  const search = page.getByPlaceholder(/^Search host/).first();
  if (await search.isVisible().catch(() => false)) await rec.type(search, 'botbox', { zoom: false });
  await sleep(1200);
  const row = page.locator('tr').filter({ hasText: `${SITE}:443` }).first();
  const allow = row.getByRole('button', { name: /^Allow/ });
  await allow.waitFor({ timeout: 30000 });
  await rec.focus(row, { durationMs: 2600 });
  await rec.click(allow);
  await sleep(2500);
  rec.mark('allow_end');
  // The proxy picks up the new allowlist within a few seconds; this wait is cut.
  await page.goBack();
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(8000);
  rec.mark('reload_start');
  await takeControl();
  await focusDesktop();
  await page.keyboard.press('F5');
  await sleep(5000);
  await rec.focusRect(region(0, 0, 1, 1), { durationMs: 3500, zoom: false });
  rec.mark('reload_end');

  // Scene 11: hand back.
  rec.mark('handback_start');
  await rec.click(page.getByRole('button', { name: /^Hand back/ }).first());
  await sleep(2500);
  rec.mark('handback_end');
}

const resume = process.env.BOTBOX_RESUME === 'tour';
const session = await login({ base, email: process.env.BOTBOX_DEMO_EMAIL, password: process.env.BOTBOX_DEMO_PASSWORD });
// The fleet links every bot as /bots/<id>; the empty workspace has none.
// The list renders on the client, so wait until it shows bots or the empty state.
await session.page
  .locator('a[href^="/bots/"]:not([href="/bots/new"])')
  .or(session.page.getByRole('heading', { name: 'No bots in this workspace yet' }))
  .first()
  .waitFor({ timeout: 30000 });
const nova = await session.page.$$eval('a[href^="/bots/"]', (as) =>
  as.map((a) => a.getAttribute('href')).find((h) => /^\/bots\/[0-9a-f-]{36}$/.test(h ?? '')),
);
if (resume && !nova) throw new Error('BOTBOX_RESUME=tour needs an existing Nova');
if (!resume && nova) throw new Error('the workspace already has a bot: reset the demo workspace first');

const rec = await startRecording({
  browser: session.browser,
  storageState: await handOver(session),
  outDir: resume ? path.join(outDir, 'take2') : outDir,
});
const { page } = rec;
try {
  if (resume) {
    await page.goto(base + nova);
    await page.waitForLoadState('networkidle').catch(() => {});
    await page.getByText('View only', { exact: true }).first().waitFor({ timeout: 60000 });
    await sleep(4000);
  } else {
    await recordCreate(rec, page);
  }
  await recordTour(rec, page);
} finally {
  await rec.finish();
  await session.browser.close();
}
