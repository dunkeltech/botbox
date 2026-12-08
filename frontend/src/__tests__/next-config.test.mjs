// SPDX-License-Identifier: AGPL-3.0-only

import fs from 'node:fs';
import path from 'node:path';
import { expect, it } from 'vitest';
import {
  PHASE_DEVELOPMENT_SERVER,
  PHASE_PRODUCTION_BUILD,
  PHASE_PRODUCTION_SERVER,
} from 'next/constants.js';
import configureNext from '../../next.config.mjs';

it('sets turbopack.root to the repository root so sibling design tokens resolve', () => {
  const build = configureNext(PHASE_PRODUCTION_BUILD);
  expect(build.turbopack?.root).toBe(
    path.resolve(import.meta.dirname, '../../..'),
  );
  expect(
    fs.existsSync(path.join(build.turbopack.root, 'design', 'tokens.json')),
  ).toBe(true);
});

it('keeps dev output separate while production build and start share output', () => {
  const development = configureNext(PHASE_DEVELOPMENT_SERVER);
  const build = configureNext(PHASE_PRODUCTION_BUILD);
  const serve = configureNext(PHASE_PRODUCTION_SERVER);
  expect(development.distDir).not.toBe(build.distDir);
  expect(serve.distDir).toBe(build.distDir);
});

it('proxies desktop websocket paths to the API', async () => {
  const development = configureNext(PHASE_DEVELOPMENT_SERVER);
  const rewrites = await development.rewrites();
  const list = Array.isArray(rewrites)
    ? rewrites
    : [
        ...(rewrites.beforeFiles ?? []),
        ...(rewrites.afterFiles ?? []),
        ...(rewrites.fallback ?? []),
      ];
  const ws = list.find((rule) => rule.source === '/ws/:path*');
  expect(ws?.destination).toMatch(/^https?:\/\/.+\/ws\/:path\*$/);
});

it('emits strict CSP and security headers in production without unsafe-eval', async () => {
  const prod = configureNext(PHASE_PRODUCTION_BUILD);
  const dev = configureNext(PHASE_DEVELOPMENT_SERVER);

  const prodHeaders = await prod.headers();
  const devHeaders = await dev.headers();

  const prodMap = Object.fromEntries(
    prodHeaders[0].headers.map((h) => [h.key, h.value]),
  );
  const devMap = Object.fromEntries(
    devHeaders[0].headers.map((h) => [h.key, h.value]),
  );

  expect(prodMap['Content-Security-Policy']).toContain(
    "frame-ancestors 'none'",
  );
  expect(prodMap['Content-Security-Policy']).toContain("object-src 'none'");
  expect(prodMap['Content-Security-Policy']).not.toContain("'unsafe-eval'");
  expect(devMap['Content-Security-Policy']).toContain("'unsafe-eval'");
  expect(prodMap['X-Frame-Options']).toBe('DENY');
  expect(prodMap['X-Content-Type-Options']).toBe('nosniff');
});

it('clears the dev distDir in devenv.nix before starting the frontend dev server', () => {
  const development = configureNext(PHASE_DEVELOPMENT_SERVER);
  const devenvPath = path.join(development.turbopack.root, 'devenv.nix');
  const devenvSource = fs.readFileSync(devenvPath, 'utf8');
  const match = devenvSource.match(/frontend\.exec\s*=\s*''([\s\S]*?)''\s*;/);
  const block = match?.[1] ?? '';
  const lines = block
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line.length > 0);

  const cleanLine = `rm -rf frontend/${development.distDir}`;
  const startLine = 'exec npm --prefix frontend run dev';

  expect(lines).toContain(cleanLine);
  expect(lines).toContain(startLine);
  expect(lines.indexOf(cleanLine)).toBeLessThan(lines.indexOf(startLine));
});
