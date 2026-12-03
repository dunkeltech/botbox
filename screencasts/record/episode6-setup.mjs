// Prepares Rex for episode 6, outside the video: Gitea access, the Gitea host
// on Rex's allowlist, the web server knowledge entry, and a saved Gitea API
// token for the Gitea user "rex". A person pastes the token into a blurred
// field; the script never reads, prints or stores it.
// Usage inside devenv: BOTBOX_HEADED=1 BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… node record/episode6-setup.mjs
import { login, sleep } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const GITEA_HOST = 'gitea.dunkel.tech';
const KB_TITLE = 'Local web servers';
const KB_CONTENT =
  'When you need a local web server for your browser, start it fully detached, for example: ' +
  'setsid nohup python3 -m http.server 8080 --directory ~/speichenwerk >/dev/null 2>&1 & ' +
  'Never run a server in the foreground or as a background job of your shell, or your turn cannot finish.';
const CHECK = process.env.BOTBOX_REX_MESSAGE ??
  'Please check your access to Gitea on gitea.dunkel.tech: run gt api user with GITEA_CLI_HOST set to https://gitea.dunkel.tech. ' +
  'Ask me for the Gitea API credential you need. Save it for future turns.';

const { browser, page } = await login({ base, email: process.env.BOTBOX_DEMO_EMAIL, password: process.env.BOTBOX_DEMO_PASSWORD });
const settled = async () => {
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(1500);
};
try {
  await page.locator('a[href^="/bots/"]:not([href="/bots/new"])').first().waitFor({ timeout: 30000 });
  const rexPath = await page.$$eval('a[href^="/bots/"]', (as) => {
    for (const a of as) {
      const href = a.getAttribute('href') ?? '';
      if (!/^\/bots\/[0-9a-f-]{36}$/.test(href)) continue;
      let el = a;
      for (let i = 0; i < 8 && el; i++) {
        el = el.parentElement;
        const t = el?.innerText ?? '';
        if (/\bRex\b/.test(t) && !/\bNova\b/.test(t)) return href;
      }
    }
    return null;
  });
  if (!rexPath) throw new Error('Rex not found');
  const rex = base + rexPath;

  // Gitea access.
  await page.goto(rex + '/settings/integrations');
  await settled();
  const access = page.getByRole('heading', { name: 'Gitea access' }).locator('..');
  const box = access.getByRole('checkbox', { name: /Dunkel Gitea/ });
  if (!(await box.isChecked())) {
    await box.check();
    await access.getByRole('button', { name: 'Save Gitea access' }).click();
    await access.getByText('Gitea access saved.').waitFor({ timeout: 20000 });
  }
  console.log('gitea access ok');

  // Allowlist.
  await page.goto(rex + '/secrets');
  await settled();
  if ((await page.getByRole('button', { name: `Remove ${GITEA_HOST}` }).count()) === 0) {
    await page.getByLabel('Add allowed host or wildcard').fill(GITEA_HOST);
    await page.getByRole('button', { name: 'Add host' }).click();
    await page.getByRole('button', { name: 'Save outbound policy' }).click();
    await page.getByText('Outbound policy saved and applied.').first().waitFor({ timeout: 30000 });
  }
  console.log('allowlist ok');

  // Knowledge entry.
  await page.goto(rex + '/settings/knowledge');
  await settled();
  if ((await page.getByText(KB_TITLE, { exact: true }).count()) === 0) {
    await page.getByRole('button', { name: 'Add memory' }).first().click();
    await page.getByLabel('Title').fill(KB_TITLE);
    await page.getByLabel('Knowledge content').fill(KB_CONTENT);
    await page.getByText('Always in context', { exact: true }).first().click();
    await page.getByRole('button', { name: 'Save memory' }).click();
    await page.getByText(KB_TITLE, { exact: true }).first().waitFor({ timeout: 15000 });
  }
  console.log('knowledge ok');

  // Sandbox, then a direct message that makes Rex ask for the token.
  await page.goto(rex);
  await settled();
  const start = page.getByRole('button', { name: 'Start sandbox' });
  if (await start.isVisible().catch(() => false)) {
    await start.click();
    await page.getByRole('button', { name: 'Stop sandbox' }).waitFor({ timeout: 240000 });
    await sleep(15000);
  }
  await page.getByPlaceholder('Message Rex…').fill(CHECK);
  await page.getByRole('button', { name: /^send/i }).last().click();

  const provide = page.getByRole('button', { name: 'Provide secret securely' });
  const busy = page.getByRole('button', { name: /^Stop response/ });
  const waiting = page.getByText('Waiting for secret', { exact: true });
  let answered = 0;
  let quiet = 0;
  await busy.first().waitFor({ timeout: 120000 }).catch(() => {});
  const t = Date.now();
  while (Date.now() - t < 20 * 60000) {
    await sleep(1000);
    if ((await provide.count()) > 0) {
      await provide.last().click();
      const dialog = page.getByRole('dialog');
      await dialog.getByText(/^Provide secret for/).first().waitFor({ timeout: 15000 });
      const secret = dialog.getByLabel('Secret or API token value');
      await secret.evaluate((e) => {
        e.style.filter = 'blur(9px)';
      });
      await dialog.getByLabel('Username (optional)').fill('rex');
      await secret.click();
      console.log('\n>>> Paste the Gitea token of "rex" into the blurred field now. Do not click save.\n');
      await page.waitForFunction((el) => el.value.trim().length >= 20, await secret.elementHandle(), { timeout: 15 * 60000, polling: 500 });
      await dialog.getByRole('radio', { name: /^Save as bot secret for/ }).check();
      await dialog.getByRole('button', { name: 'Save to egress proxy' }).click();
      await dialog.waitFor({ state: 'hidden', timeout: 30000 });
      answered += 1;
      console.log(`secret request ${answered} answered`);
      quiet = 0;
      continue;
    }
    const working = (await busy.count()) > 0 || (await waiting.count()) > 0;
    quiet = working ? 0 : quiet + 1;
    if (quiet >= 5) break;
  }
  const reply = await page.getByRole('log', { name: 'Direct message history' }).innerText();
  console.log('--- last reply ---\n' + reply.slice(-600));
} finally {
  await browser.close();
}
