// Recording helpers: one Playwright session, a visible cursor, human pacing and
// an events.json timeline that the Remotion composition uses for zooms and callouts.
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const here = path.dirname(fileURLToPath(import.meta.url));

// devenv provides Playwright and its browsers; see BOTBOX_PLAYWRIGHT_MODULE in devenv.nix.
function loadPlaywright() {
  const mod = process.env.BOTBOX_PLAYWRIGHT_MODULE;
  if (!mod) throw new Error('BOTBOX_PLAYWRIGHT_MODULE is not set: run this inside `devenv shell`.');
  return require(mod);
}

/** CSS viewport of the recording. Small enough that UI text stays legible inside the framed window. */
export const VIEWPORT = { width: 1600, height: 900 };
/** Device pixels per CSS pixel. Extra resolution keeps text sharp when Remotion zooms to 1.5x. */
export const SCALE = 1.5;

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
/** A natural pause between actions (400–800 ms unless stated otherwise). */
export const pause = (min = 400, max = 800) => sleep(min + Math.random() * (max - min));

// Chromium on the bot's desktop and in the bot's own headless checks calls
// Google update and sign-in hosts in the background. With "New outbound hosts"
// on, the proxy can turn such a call into a card that pauses the group, even
// for an allowed host. Until the sandbox image ships this policy itself, the
// recorder installs it outside the video and restarts the desktop browser.
const QUIET_POLICY = JSON.stringify({
  ComponentUpdatesEnabled: false,
  BrowserSignin: 0,
  SyncDisabled: true,
  MetricsReportingEnabled: false,
  SearchSuggestEnabled: false,
  NetworkPredictionOptions: 2,
  BackgroundModeEnabled: false,
});
const QUIET_FLAGS = 'export CHROMIUM_FLAGS="$CHROMIUM_FLAGS --disable-component-update --disable-background-networking --disable-sync --no-first-run"\n';

/** Installs the quiet Chromium policy and flags in one bot sandbox. */
export function quietChromium(botId) {
  const box = `botbox-bot-${botId}`;
  const asRoot = (script, input) => execFileSync('docker', ['exec', '-i', '-u', 'root', box, 'sh', '-c', script], { input });
  asRoot('mkdir -p /etc/chromium/policies/managed && cat > /etc/chromium/policies/managed/screencast.json && chmod 755 /etc/chromium/policies /etc/chromium/policies/managed && chmod 644 /etc/chromium/policies/managed/screencast.json', QUIET_POLICY);
  asRoot('cat > /etc/chromium.d/screencast-quiet && chmod 644 /etc/chromium.d/screencast-quiet', QUIET_FLAGS);
  // The running desktop browser keeps its update timers, so it is stopped.
  try {
    execFileSync('docker', ['exec', '-u', 'bot', box, 'pkill', '-f', '/usr/lib/chromium/chromium']);
  } catch {
    // pkill exits 1 when no browser runs, which is fine.
  }
}

/** Logs in once, without recording. Use the returned page for setup steps. */
export async function login({ base, email, password }) {
  const { chromium } = loadPlaywright();
  // Playwright records CSS pixels even with an emulated deviceScaleFactor. A
  // forced scale factor at launch makes the screencast use device pixels.
  // BOTBOX_HEADED=1 shows the window, for steps a person does by hand
  // (pasting a real token). The video is recorded the same way.
  const browser = await chromium.launch({
    headless: !process.env.BOTBOX_HEADED,
    args: [`--force-device-scale-factor=${SCALE}`, `--window-size=${VIEWPORT.width},${VIEWPORT.height}`],
  });
  const ctx = await browser.newContext({ viewport: null });
  const page = await ctx.newPage();
  await page.goto(base + '/');
  await page.waitForLoadState('networkidle').catch(() => {});
  if (new URL(page.url()).pathname.startsWith('/login')) {
    if (!email || !password) throw new Error('Set BOTBOX_DEMO_EMAIL and BOTBOX_DEMO_PASSWORD.');
    await page.getByLabel(/email/i).fill(email);
    await page.getByLabel(/password/i).fill(password);
    await page.getByRole('button', { name: /sign in|log in/i }).click();
    await page.waitForURL((u) => !u.pathname.startsWith('/login'), { timeout: 30000 });
  }
  return { browser, ctx, page };
}

/**
 * Ends the setup context and returns its cookies. Call it right before
 * recording: refresh tokens rotate, so an older snapshot would be revoked.
 */
export async function handOver(session) {
  const storageState = await session.ctx.storageState();
  await session.ctx.close();
  return storageState;
}

/**
 * A visible window spends part of --window-size on tabs and the address bar,
 * so the page would be shorter than the video and leave a grey band at the
 * bottom. Grow the window by exactly that browser chrome.
 */
async function fitWindowToViewport(ctx, page) {
  const cdp = await ctx.newCDPSession(page);
  const { windowId } = await cdp.send('Browser.getWindowForTarget');
  const [iw, ih, ow, oh] = await page.evaluate(() => [innerWidth, innerHeight, outerWidth, outerHeight]);
  await cdp.send('Browser.setWindowBounds', {
    windowId,
    bounds: { left: 0, top: 0, width: VIEWPORT.width + (ow - iw), height: VIEWPORT.height + (oh - ih) },
  });
  await sleep(500);
  const [w, h] = await page.evaluate(() => [innerWidth, innerHeight]);
  if (w !== VIEWPORT.width || h !== VIEWPORT.height) {
    throw new Error(`browser window gives a ${w}x${h} page, need ${VIEWPORT.width}x${VIEWPORT.height}: use a larger screen`);
  }
}

/**
 * Starts a recorded session. Event times are milliseconds since the page (and
 * so the video) was created; coordinates are normalised to the viewport.
 */
export async function startRecording({ browser, storageState, outDir }) {
  fs.mkdirSync(outDir, { recursive: true });
  const rawDir = path.join(outDir, '.raw');
  const ctx = await browser.newContext({
    viewport: null,
    colorScheme: 'light',
    storageState,
    recordVideo: { dir: rawDir, size: { width: VIEWPORT.width * SCALE, height: VIEWPORT.height * SCALE } },
  });
  await ctx.addInitScript({ path: path.join(here, 'cursor-overlay.js') });
  const page = await ctx.newPage();
  if (process.env.BOTBOX_HEADED) await fitWindowToViewport(ctx, page);
  const t0 = Date.now();
  const events = [];
  let mouse = { x: VIEWPORT.width / 2, y: VIEWPORT.height / 2 };

  const now = () => Date.now() - t0;
  const norm = (box) => ({
    x: +((box.x + box.width / 2) / VIEWPORT.width).toFixed(4),
    y: +((box.y + box.height / 2) / VIEWPORT.height).toFixed(4),
    w: +(box.width / VIEWPORT.width).toFixed(4),
    h: +(box.height / VIEWPORT.height).toFixed(4),
  });
  const box = async (loc) => {
    await loc.scrollIntoViewIfNeeded().catch(() => {});
    const b = await loc.boundingBox();
    if (!b) throw new Error(`no bounding box for ${loc}`);
    return b;
  };

  const rec = {
    page,
    /** Named point in time; scenes in the composition are cut between marks. */
    mark(name) {
      events.push({ t: now(), type: 'mark', name });
      console.log('mark', name, now());
    },
    /** Glides the cursor to an element, with more steps for longer distances. */
    async moveTo(loc) {
      const b = await box(loc);
      const x = b.x + b.width / 2;
      const y = b.y + b.height / 2;
      const dist = Math.hypot(x - mouse.x, y - mouse.y);
      await page.mouse.move(x, y, { steps: Math.max(12, Math.min(45, Math.round(dist / 18))) });
      mouse = { x, y };
      return b;
    },
    /** Clicks like a person: glide, short hover, click, pause. */
    async click(loc, { zoom = true, callout, label } = {}) {
      const b = await rec.moveTo(loc);
      await pause(180, 320);
      events.push({ t: now(), type: 'click', ...norm(b), zoom, ...(callout ? { callout } : {}), ...(label ? { label } : {}) });
      await loc.click();
      await pause();
    },
    /** Rests on an area so the camera can zoom there. */
    async focus(loc, { durationMs = 2500, zoom = true, callout, label } = {}) {
      const b = await rec.moveTo(loc);
      events.push({ t: now(), type: 'focus', ...norm(b), durationMs, zoom, ...(callout ? { callout } : {}), ...(label ? { label } : {}) });
      await sleep(durationMs);
    },
    /** Like focus, for an area without its own element, e.g. part of the desktop canvas. */
    async focusRect(b, { durationMs = 2500, zoom = true, callout, label } = {}) {
      const x = b.x + b.width / 2;
      const y = b.y + b.height / 2;
      await page.mouse.move(x, y, { steps: 20 });
      mouse = { x, y };
      events.push({ t: now(), type: 'focus', ...norm(b), durationMs, zoom, ...(callout ? { callout } : {}), ...(label ? { label } : {}) });
      await sleep(durationMs);
    },
    /** Types at a realistic speed into a field. */
    async type(loc, text, { zoom = true, callout } = {}) {
      await rec.click(loc, { zoom: false });
      const b = await box(loc);
      events.push({ t: now(), type: 'focus', ...norm(b), durationMs: text.length * 55 + 600, zoom, ...(callout ? { callout } : {}) });
      await loc.pressSequentially(text, { delay: 45 });
      await pause();
    },
    /** Saves events.json and the video, even after a failed step. */
    async finish() {
      const video = page.video();
      await ctx.close();
      const raw = await video.path();
      fs.renameSync(raw, path.join(outDir, 'recording.webm'));
      fs.rmSync(rawDir, { recursive: true, force: true });
      fs.writeFileSync(
        path.join(outDir, 'events.json'),
        JSON.stringify({ viewport: VIEWPORT, scale: SCALE, video: 'recording.webm', events }, null, 1),
      );
      console.log(`saved ${events.length} events and the video to ${outDir}`);
    },
  };
  return rec;
}
