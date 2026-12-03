// Episode 6 "Team work in a group chat": Nova leads, Rex tests the Speichenwerk
// website, reports the broken Prices link as a Gitea issue, Nova fixes it in a
// pull request, and Jan decides that it gets merged.
// Starts from the prepared state: both bots have Gitea access and saved Gitea
// tokens, the repository nova/speichenwerk has the broken link and no issues
// or pull requests yet, and there is no group chat.
// BOTBOX_DRY_RUN=1 walks to the group dialog and changes nothing.
// Usage inside devenv: BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode6
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { login, handOver, startRecording, sleep } from './recorder.mjs';

const base = process.env.BOTBOX_BASE_URL ?? 'http://127.0.0.1:8000';
const outDir = process.env.BOTBOX_OUT_DIR ?? path.join(path.dirname(fileURLToPath(import.meta.url)), '..', 'public', 'episode6');
const dry = !!process.env.BOTBOX_DRY_RUN;

const GITEA = 'https://gitea.dunkel.tech';
const REPO = 'nova/speichenwerk';
const GROUP = 'speichenwerk';
const GOAL = 'Find and fix bugs on the Speichenwerk website. Every change is tested and reviewed.';
const WORK_TIMEOUT_MS = 40 * 60000;

/** Reads the public Gitea API; the repository is public, so no token is needed. */
async function gitea(pathname) {
  const res = await fetch(`${GITEA}/api/v1/repos/${REPO}${pathname}`);
  if (!res.ok) throw new Error(`Gitea ${pathname}: ${res.status}`);
  return res.json();
}
const issuesBy = async (user) => (await gitea('/issues?state=all&type=issues')).filter((i) => i.user?.login === user);
const pulls = (state) => gitea(`/pulls?state=${state}`);

// Stop early instead of recording a story that has already happened.
if ((await gitea('/issues?state=all&type=issues')).length > 0) throw new Error(`${REPO} already has issues`);
if ((await pulls('all')).length > 0) throw new Error(`${REPO} already has pull requests`);

const session = await login({ base, email: process.env.BOTBOX_DEMO_EMAIL, password: process.env.BOTBOX_DEMO_PASSWORD });
await session.page.locator('a[href^="/bots/"]:not([href="/bots/new"])').first().waitFor({ timeout: 30000 });
const botPaths = await session.page.$$eval('a[href^="/bots/"]', (as) => {
  const found = {};
  for (const a of as) {
    const href = a.getAttribute('href') ?? '';
    if (!/^\/bots\/[0-9a-f-]{36}$/.test(href)) continue;
    let el = a;
    for (let i = 0; i < 8 && el; i++) {
      el = el.parentElement;
      const t = el?.innerText ?? '';
      const nova = /\bNova\b/.test(t);
      const rex = /\bRex\b/.test(t);
      if (nova !== rex) {
        found[nova ? 'nova' : 'rex'] ??= href;
        break;
      }
    }
  }
  return found;
});
if (!botPaths.nova || !botPaths.rex) throw new Error('Nova or Rex not found');

// Both sandboxes run before recording, so the video never waits for Docker.
for (const p of [botPaths.nova, botPaths.rex]) {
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
await session.page.goto(base + '/team');
await session.page.waitForLoadState('networkidle').catch(() => {});
await sleep(1500);
if ((await session.page.getByRole('link', { name: new RegExp(`^#?${GROUP}`) }).count()) > 0) throw new Error(`group ${GROUP} already exists`);

const rec = await startRecording({ browser: session.browser, storageState: await handOver(session), outDir });
const { page } = rec;
const topNav = (name) => page.getByRole('navigation', { name: 'Primary navigation' }).getByRole('link', { name, exact: true }).first();
const settled = async (ms = 1500) => {
  await page.waitForLoadState('networkidle').catch(() => {});
  await sleep(ms);
};
const composer = () => page.getByPlaceholder('Message the group');
const log = () => page.getByRole('log', { name: 'Group messages' });

/** Types a message with @mentions picked from the mention list, as a person would. */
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

/** True while a bot in the group works or a turn can still be stopped. */
async function busy() {
  const stop = await page.getByRole('button', { name: /^Stop response/ }).count();
  const working = await page.getByText(/^(Working|Thinking)$/).count();
  return stop + working > 0;
}

/**
 * Waits until the bots are idle and `done` is true. A turn limit pause gets a
 * short human message, because that is how a person keeps the group going.
 */
async function waitForBots(done, { onPause } = {}) {
  const t = Date.now();
  let quiet = 0;
  while (Date.now() - t < WORK_TIMEOUT_MS) {
    await sleep(2000);
    if ((await page.getByRole('button', { name: 'Provide secret securely' }).count()) > 0) throw new Error('a bot asks for a secret');
    if ((await page.getByRole('button', { name: /^Approve/ }).count()) > 0) throw new Error('a bot waits for an approval');
    if (onPause && (await page.getByText('Paused · the turn limit was reached').count()) > 0) {
      await onPause();
      quiet = 0;
      continue;
    }
    quiet = (await busy()) ? 0 : quiet + 1;
    if (quiet >= 4 && (await done())) return;
  }
  throw new Error('the bots did not finish in time');
}

try {
  await page.goto(base + '/');
  await settled(2500);

  // Scene 0: a calm hold while the voice says what we do.
  rec.mark('plan_start');
  await sleep(4000);
  rec.mark('plan_end');

  // Scene 1: the Team area, still without group chats.
  rec.mark('team_start');
  await rec.click(topNav('Team'), { zoom: false });
  await settled(2000);
  await rec.focus(page.getByText(/^No group chats yet/).first(), { durationMs: 2600 });
  rec.mark('team_end');

  // Scene 2: put the team together.
  rec.mark('create_start');
  await rec.click(page.getByRole('button', { name: 'New group chat' }).first());
  const dialog = page.getByRole('dialog');
  await dialog.getByText('Put a team together').first().waitFor({ timeout: 10000 });
  await sleep(800);
  await rec.type(dialog.getByLabel('Name', { exact: true }), GROUP, { zoom: false });
  await rec.type(dialog.getByLabel('Goal', { exact: true }), GOAL, { zoom: false });
  const member = (name) => dialog.getByRole('button', { name: new RegExp(`^${name}\\b`) }).first();
  if (dry) {
    // Everything in the dialog is local state until "Create group".
    await member('Nova').click();
    await member('Rex').click();
    await dialog.getByRole('group', { name: 'Lead' }).getByRole('button', { name: 'Nova', exact: true }).click();
    console.log('talk switch', await dialog.getByRole('switch', { name: 'Bots talk to each other' }).getAttribute('aria-checked'));
    await dialog.getByLabel('Check in after').selectOption('10');
    await dialog.getByRole('button', { name: 'Create group' }).waitFor({ timeout: 5000 });
    await dialog.getByRole('button', { name: 'Cancel' }).click();
    throw new Error('dry run: group dialog works');
  }
  await rec.click(member('Nova'));
  await rec.click(member('Rex'));
  const lead = dialog.getByRole('group', { name: 'Lead' });
  await lead.waitFor({ timeout: 5000 });
  await rec.click(lead.getByRole('button', { name: 'Nova', exact: true }), { label: 'Lead' });
  rec.mark('create_end');

  // Scene 3: how the bots talk, and when they check in.
  rec.mark('rules_start');
  const talk = dialog.getByRole('switch', { name: 'Bots talk to each other' });
  if ((await talk.getAttribute('aria-checked')) !== 'true') await rec.click(talk);
  else await rec.focus(talk, { durationMs: 2200 });
  const checkIn = dialog.getByLabel('Check in after');
  await rec.focus(checkIn, { durationMs: 1200 });
  await checkIn.selectOption('10');
  await sleep(1200);
  await rec.click(dialog.getByRole('button', { name: 'Create group' }));
  await dialog.waitFor({ state: 'hidden', timeout: 30000 });
  await settled(2500);
  const groupUrl = page.url();
  rec.mark('rules_end');

  // Scene 4: people have roles too.
  rec.mark('roles_start');
  const members = page.getByRole('heading', { name: 'Members' }).first();
  if (!(await members.isVisible().catch(() => false))) {
    await rec.click(page.getByRole('button', { name: 'Toggle conversation details' }).first(), { zoom: false });
    await sleep(1200);
  }
  await rec.focus(members.locator('..'), { durationMs: 4200, callout: 'Humans have roles too' });
  rec.mark('roles_end');

  // Scene 5: the task, with @mentions.
  rec.mark('task_start');
  await writeMessage([
    { mention: 'Rex' },
    { text: ` please test every link and the Book a repair button of ${REPO} on gitea.dunkel.tech, and open a Gitea issue for each bug you find. Then hand over to ` },
    { mention: 'Nova' },
    { text: ' to fix them in a pull request.' },
  ]);
  rec.mark('task_sent');

  // Scene 6: the bots hand work to each other. Cut to a time-lapse in the edit.
  rec.mark('work_start');
  await waitForBots(async () => (await issuesBy('rex')).length > 0 && (await pulls('open')).length > 0, {
    onPause: async () => {
      rec.mark('pause_seen');
      await writeMessage([{ text: 'Looks good so far, keep going.' }]);
    },
  });
  await sleep(1500);
  rec.mark('work_end');
  await rec.focus(log(), { durationMs: 3500, callout: 'Bots hand over with mentions' });
  rec.mark('handoff_end');

  // Scene 7: the issue from Rex and the pull request from Nova, in Gitea.
  const [issue] = await issuesBy('rex');
  const [pr] = await pulls('open');
  await page.goto(`${GITEA}/${REPO}/issues/${issue.number}`);
  await settled(2000);
  rec.mark('gitea_start');
  await sleep(4500);
  await page.goto(`${GITEA}/${REPO}/pulls/${pr.number}`);
  await settled(2000);
  await sleep(4500);
  rec.mark('gitea_end');

  // Scene 8: the human decides; Nova merges.
  await page.goto(groupUrl);
  await settled(2500);
  rec.mark('merge_start');
  await writeMessage([{ mention: 'Nova' }, { text: ' looks good, please merge the pull request.' }]);
  rec.mark('merge_sent');
  await waitForBots(async () => (await gitea(`/pulls/${pr.number}`)).merged === true);
  await sleep(1500);
  rec.mark('merge_done');
  await rec.focus(log(), { durationMs: 4000 });
  rec.mark('merge_end');
} finally {
  await rec.finish();
  await session.browser.close();
}
