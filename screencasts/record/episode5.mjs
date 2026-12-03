// Episode 5 "Connect Gitea": the workspace gets gitea.dunkel.tech, Nova gets
// access, asks for a token and pushes the Speichenwerk website.
// Starts from the end state of episode 4. In Gitea the user "nova" exists, but
// no repository "speichenwerk" yet; botbox has no Gitea instance registered.
//
// A person pastes the real token: run with BOTBOX_HEADED=1. The script stops at
// each blurred token field until something is pasted. It never reads, prints or
// stores the token. BOTBOX_DRY_RUN=1 only checks the pages and changes nothing.
// Usage inside devenv: BOTBOX_HEADED=1 BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode5
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { login, handOver, startRecording, sleep } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const outDir = process.env.BOTBOX_OUT_DIR ?? path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'public', 'episode5');
const dry = !!process.env.BOTBOX_DRY_RUN;

const GITEA = 'https://gitea.dunkel.tech';
const GITEA_HOST = 'gitea.dunkel.tech';
// botbox shows registered origins with the port.
const SHOWN_ORIGIN = /https:\/\/gitea\.dunkel\.tech(:443)?$/;
const GITEA_USER = 'nova';
const TASK =
  'Please create a public repository called speichenwerk for your Gitea user on gitea.dunkel.tech with gt, ' +
  'then push the website from ~/speichenwerk to it. Ask me for the Gitea credentials you need.';
const PASTE_TIMEOUT_MS = 15 * 60000;
const KB_TITLE = 'Local web servers';
const KB_CONTENT =
  'When you need a local web server for your browser, start it fully detached, for example: ' +
  'setsid nohup python3 -m http.server 8080 --directory ~/speichenwerk >/dev/null 2>&1 & ' +
  'Never run a server in the foreground or as a background job of your shell, or your turn cannot finish.';

const busy = (page) => page.getByRole('button', { name: /^Stop response/ });
const provide = (page) => page.getByRole('button', { name: 'Provide secret securely' });
const waitingSecret = (page) => page.getByText('Waiting for secret', { exact: true });

const scrollTo = async (page, loc, offset = 110) => {
  const y = await loc.evaluate((e) => e.getBoundingClientRect().top + window.scrollY);
  await page.evaluate(([top, off]) => window.scrollTo({ top: top - off, behavior: 'smooth' }), [y, offset]);
  await sleep(1300);
};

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
const nova = base + novaPath;

// The video starts from a clean Gitea setup. Stop early instead of recording
// a scene that would fail half-way.
{
  const p = session.page;
  await p.goto(base + '/settings/integrations');
  await p.waitForLoadState('networkidle').catch(() => {});
  await p.getByRole('heading', { name: 'Self-hosted Gitea' }).waitFor({ timeout: 20000 });
  // A failed take leaves the instance behind; remove it so the video starts clean.
  const leftover = p.getByRole('button', { name: 'Remove Dunkel Gitea' });
  if ((await leftover.count()) > 0) {
    if (dry) throw new Error('dry run: Dunkel Gitea is still registered');
    await leftover.click();
    const confirm = p.getByRole('dialog').getByRole('button', { name: /^Remove/ });
    if (await confirm.isVisible({ timeout: 2000 }).catch(() => false)) await confirm.click();
    await leftover.waitFor({ state: 'detached', timeout: 20000 });
  }
  if ((await p.getByText(SHOWN_ORIGIN).count()) > 0) throw new Error(`${GITEA} is already registered under another name`);
  await p.goto(nova + '/secrets');
  await p.waitForLoadState('networkidle').catch(() => {});
  await p.getByLabel('Add allowed host or wildcard').waitFor({ timeout: 20000 });
  const leftoverHost = p.getByRole('button', { name: `Remove ${GITEA_HOST}` });
  if ((await leftoverHost.count()) > 0) {
    if (dry) throw new Error(`dry run: ${GITEA_HOST} is still on Nova's allowlist`);
    await leftoverHost.first().click();
    await p.getByRole('button', { name: 'Save outbound policy' }).click();
    await p.getByText('Outbound policy saved and applied.').first().waitFor({ timeout: 30000 });
  }

  // Claude Code waits for its background shells, so a web server Nova starts
  // would keep the turn open; see episode4.mjs. Not part of the video.
  await p.goto(nova + '/settings/knowledge');
  await p.waitForLoadState('networkidle').catch(() => {});
  await sleep(1500);
  if (!dry && (await p.getByText(KB_TITLE, { exact: true }).count()) === 0) {
    await p.getByRole('button', { name: 'Add memory' }).first().click();
    await p.getByLabel('Title').fill(KB_TITLE);
    await p.getByLabel('Knowledge content').fill(KB_CONTENT);
    await p.getByText('Always in context', { exact: true }).first().click();
    await p.getByRole('button', { name: 'Save memory' }).click();
    await p.getByText(KB_TITLE, { exact: true }).first().waitFor({ timeout: 15000 });
  }
}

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

// After a demo reset, put back the website Nova built in episode 4. Copied in
// from the host before recording, so it is not part of the video.
if (process.env.BOTBOX_RESTORE_DIR) {
  const { execFileSync } = await import('node:child_process');
  const container = `botbox-bot-${novaPath.split('/').pop()}`;
  // The hardened sandbox cannot chown, so write the file as the bot user.
  const file = '/home/bot/speichenwerk/index.html';
  const exists = execFileSync('docker', ['exec', '-u', 'bot', container, 'sh', '-c', `test -f ${file} && echo yes || true`]).toString().trim();
  if (!exists) {
    const { readFileSync } = await import('node:fs');
    execFileSync('docker', ['exec', '-u', 'bot', container, 'mkdir', '-p', '/home/bot/speichenwerk']);
    execFileSync('docker', ['exec', '-i', '-u', 'bot', container, 'sh', '-c', `umask 022 && cat > ${file}`], {
      input: readFileSync(`${process.env.BOTBOX_RESTORE_DIR}/index.html`),
    });
  }
}

/**
 * Fills one secret request: the username is typed in the video, the token is
 * pasted by a person into a blurred field. Returns once the card shows that the
 * token is stored outside the sandbox.
 */
async function answerSecretRequest(rec, page, n, { short }) {
  rec.mark(`secret${n}_start`);
  const card = provide(page).last();
  await card.scrollIntoViewIfNeeded();
  await sleep(800);
  if (!short) await rec.focus(card.locator('xpath=ancestor::*[contains(., "secret_request")][1]'), { durationMs: 3500, callout: 'Nova asks for a token' });
  await rec.click(card);
  const dialog = page.getByRole('dialog');
  await dialog.getByText(/^Provide secret for/).first().waitFor({ timeout: 15000 });
  await sleep(800);
  const secret = dialog.getByLabel('Secret or API token value');
  await secret.evaluate((e) => {
    e.style.filter = 'blur(9px)';
  });
  if (!short) await rec.focus(dialog.getByText(/^Destination:/).first(), { durationMs: 2600 });
  await rec.type(dialog.getByLabel('Username (optional)'), GITEA_USER, { zoom: !short });
  await rec.click(secret, { zoom: false });
  rec.mark(`secret${n}_paste`);
  console.log(`\n>>> Paste the Gitea token of "${GITEA_USER}" into the blurred field now (request ${n}). Do not click save.\n`);
  await page.waitForFunction((el) => el.value.trim().length >= 20, await secret.elementHandle(), { timeout: PASTE_TIMEOUT_MS, polling: 500 });
  await sleep(1500);
  rec.mark(`secret${n}_pasted`);
  if (!short) await rec.focus(secret, { durationMs: 2500, callout: 'Hidden from AI' });
  const scope = dialog.getByRole('radio', { name: /^Save as bot secret for/ });
  await rec.click(scope, { zoom: !short });
  await sleep(500);
  await rec.click(dialog.getByRole('button', { name: 'Save to egress proxy' }));
  await dialog.waitFor({ state: 'hidden', timeout: 30000 });
  const done = page.getByText('Provided · hidden from AI', { exact: true }).nth(n - 1);
  await done.waitFor({ timeout: 30000 });
  await sleep(800);
  await rec.focus(done.locator('..').locator('..'), { durationMs: short ? 2000 : 3200 });
  rec.mark(`secret${n}_end`);
}

/** Waits for Nova's turn and answers every secret request that comes up. */
async function runTurn(rec, page) {
  await busy(page).first().waitFor({ timeout: 120000 }).catch(() => {});
  let answered = 0;
  let quiet = 0;
  const t = Date.now();
  while (Date.now() - t < 20 * 60000) {
    await sleep(1000);
    // A fulfilled card loses its button, so any visible button is a new request.
    if ((await provide(page).count()) > 0) {
      answered += 1;
      await answerSecretRequest(rec, page, answered, { short: answered > 1 });
      quiet = 0;
      continue;
    }
    const working = (await busy(page).count()) > 0 || (await waitingSecret(page).count()) > 0;
    quiet = working ? 0 : quiet + 1;
    if (quiet >= 5) return answered;
  }
  throw new Error('bot turn did not finish in time');
}

const rec = await startRecording({ browser: session.browser, storageState: await handOver(session), outDir });
const { page } = rec;
try {
  // Every screen is reached through the menus in the picture, so viewers
  // learn where things are instead of watching the page jump.
  const topNav = (name) => page.getByRole('navigation', { name: 'Primary navigation' }).getByRole('link', { name, exact: true }).first();
  const sideLink = (name) => page.getByRole('link', { name, exact: true }).first();
  const settled = async (ms = 1500) => {
    await page.waitForLoadState('networkidle').catch(() => {});
    await sleep(ms);
  };
  const openNova = async () => {
    // No zoom on the way from workspace to bot settings: the whole page
    // stays visible, so viewers keep track of where they are.
    await rec.click(topNav('Bots'), { zoom: false });
    await settled();
    await rec.click(page.locator(`a[href="${novaPath}"]`).first(), { zoom: false });
    await settled(2000);
  };

  // Scene 1: the website lives only on Nova's computer.
  await page.goto(base + '/');
  await settled(2500);
  // Scene 0: a calm hold on the bot fleet while the voice says what we do.
  rec.mark('plan_start');
  await sleep(4000);
  rec.mark('plan_end');
  rec.mark('why_start');
  await rec.click(page.locator(`a[href="${novaPath}"]`).first());
  await settled(2000);
  // The Files tab shows the website without depending on what the desktop shows.
  await rec.click(page.locator('button,[role=tab]').filter({ hasText: /^Files/ }).first(), { zoom: false });
  await sleep(1500);
  await rec.click(page.getByText('speichenwerk', { exact: true }).first());
  await sleep(1200);
  await rec.focus(page.getByText('index.html', { exact: true }).first().locator('..').locator('..'), { durationMs: 3000 });
  rec.mark('why_end');

  // Scene 2: Settings → MCP servers & GitLab → Self-hosted Gitea.
  rec.mark('reg_start');
  await rec.click(topNav('Settings'));
  await settled();
  await rec.click(sideLink('MCP servers & GitLab'));
  await settled();
  const gitea = page.getByRole('heading', { name: 'Self-hosted Gitea' }).locator('..');
  await scrollTo(page, gitea, 90);
  await rec.focus(gitea.getByText(/^Register public Gitea/).first(), { durationMs: 2200 });
  // A dry run walks the menus but changes nothing.
  if (!dry) {
  await rec.type(gitea.getByLabel('Instance name'), 'Dunkel Gitea');
  await rec.type(gitea.getByLabel('HTTPS origin'), GITEA);
  await rec.click(gitea.getByRole('button', { name: 'Add instance' }));
  const listed = gitea.getByText(SHOWN_ORIGIN).first();
  await listed.waitFor({ timeout: 20000 });
  await sleep(800);
  await rec.focus(listed.locator('..').locator('..'), { durationMs: 2400 });
  }
  rec.mark('reg_end');

  // Scene 3: Bots → Nova → Settings → MCP & GitLab, then Secrets & egress.
  rec.mark('assign_start');
  await openNova();
  await rec.click(page.getByRole('main').getByRole('link', { name: 'Settings', exact: true }), { zoom: false });
  await settled();
  await rec.click(sideLink('MCP & GitLab'), { zoom: false });
  await settled();
  const access = page.getByRole('heading', { name: 'Gitea access' }).locator('..');
  await scrollTo(page, access, 90);
  if (dry) {
    await page.evaluate(() => window.scrollTo({ top: 0 }));
    await sideLink('Secrets & egress').click();
    await page.getByLabel('Add allowed host or wildcard').waitFor({ timeout: 20000 });
    await page.getByRole('link', { name: 'Back to workspace' }).first().waitFor({ timeout: 5000 });
    throw new Error('dry run: all menu paths found');
  }
  await rec.click(access.getByRole('checkbox', { name: /Dunkel Gitea/ }));
  await rec.click(access.getByRole('button', { name: 'Save Gitea access' }));
  await access.getByText('Gitea access saved.').waitFor({ timeout: 20000 });
  await sleep(1000);
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'smooth' }));
  await sleep(1000);
  await rec.click(sideLink('Secrets & egress'), { zoom: false });
  await settled();
  const hostInput = page.getByLabel('Add allowed host or wildcard');
  await scrollTo(page, hostInput, 260);
  await rec.type(hostInput, GITEA_HOST);
  await rec.click(page.getByRole('button', { name: 'Add host' }));
  await sleep(600);
  await rec.click(page.getByRole('button', { name: 'Save outbound policy' }));
  const applied = page.getByText('Outbound policy saved and applied.').first();
  await applied.waitFor({ timeout: 30000 });
  await sleep(600);
  await rec.focus(page.getByText(GITEA_HOST, { exact: true }).first().locator('..'), { durationMs: 2600, callout: 'Assigning opens nothing' });
  rec.mark('assign_end');

  // Scene 4: back to Nova's direct message, and the task.
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'smooth' }));
  await sleep(1000);
  rec.mark('task_start');
  await rec.click(page.getByRole('link', { name: 'Back to workspace' }).first(), { zoom: false });
  await settled(2000);
  await rec.type(page.getByPlaceholder('Message Nova…'), TASK, { zoom: false });
  await rec.click(page.getByRole('button', { name: /^send/i }).last(), { zoom: false });
  rec.mark('task_sent');

  // Scenes 5 and 6: the token requests, then the push.
  const requests = await runTurn(rec, page);
  if (requests === 0) throw new Error('Nova did not ask for a Gitea credential');
  await sleep(1500);
  rec.mark('push_start');
  await rec.click(page.locator('button,[role=tab]').filter({ hasText: /^Tool calls/ }).first(), { zoom: false });
  await sleep(1500);
  const pushStep = page.getByText(/git push/).first();
  if (await pushStep.isVisible().catch(() => false)) await rec.focus(pushStep.locator('..').locator('..'), { durationMs: 3200 });
  await rec.focus(page.getByRole('log', { name: 'Direct message history' }), { durationMs: 3500 });
  rec.mark('push_end');

  // Scene 7: the repository on Gitea, under Nova's own account.
  await page.goto(`${GITEA}/${GITEA_USER}/speichenwerk`);
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(2000);
  rec.mark('gitea_start');
  // Gitea's markup differs between versions; fall back to a plain hold.
  const files = page.locator('#repo-files-table').first();
  if (await files.isVisible().catch(() => false)) await rec.focus(files, { durationMs: 5000 });
  else await sleep(5000);
  rec.mark('gitea_end');
} finally {
  await rec.finish();
  await session.browser.close();
}
