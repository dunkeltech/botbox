// SPDX-License-Identifier: AGPL-3.0-only

import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

const appDir = path.resolve(import.meta.dirname, '../app');
const PNG_SIGNATURE = Buffer.from([
  0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
]);

function readPngDimensions(png: Buffer): { width: number; height: number } {
  expect(png.subarray(0, 8)).toEqual(PNG_SIGNATURE);
  expect(png.subarray(12, 16).toString('ascii')).toBe('IHDR');
  return {
    width: png.readUInt32BE(16),
    height: png.readUInt32BE(20),
  };
}

describe('bot.Box favicon assets', () => {
  it('provides a centered vector icon.svg matching the styleguide robot mark and light/dark palettes', () => {
    const svgPath = path.join(appDir, 'icon.svg');
    expect(fs.existsSync(svgPath)).toBe(true);

    const raw = fs.readFileSync(svgPath, 'utf8');
    const byteLength = Buffer.byteLength(raw, 'utf8');
    expect(byteLength).toBeGreaterThan(0);
    expect(byteLength).toBeLessThanOrEqual(4096);

    expect(raw).toContain('xmlns="http://www.w3.org/2000/svg"');
    expect(raw).toContain('viewBox="12 -2 136 136"');
    expect(raw).toContain(
      'd="M49 20.3 111 20.3 142 74 111 127.7 49 127.7 18 74Z"',
    );
    expect(raw).toContain('<line');
    expect(raw.match(/<circle\b/g)).toHaveLength(3);
    expect(raw.match(/<polygon\b/g)).toHaveLength(3);

    // Light and dark surface palette tokens from design/STYLEGUIDE.md
    expect(raw).toContain('#1a2a1a');
    expect(raw).toContain('#49b24d');
    expect(raw).toContain('#8aa8db');
    expect(raw).toContain('#6d8fce');
    expect(raw).toContain('#3f5f9c');
    expect(raw).toContain('@media (prefers-color-scheme: dark)');
    expect(raw).toContain('#c9d8c9');
    expect(raw).toContain('#5eab60');

    // Security invariants: static SVG with no scripts, handlers, foreignObject, or external URLs
    const withoutXmlns = raw.replace('xmlns="http://www.w3.org/2000/svg"', '');
    expect(raw).not.toMatch(/<script\b/i);
    expect(raw).not.toMatch(/<foreignObject\b/i);
    expect(raw).not.toMatch(/javascript:/i);
    expect(raw).not.toMatch(/\son[a-z]+\s*=/i);
    expect(withoutXmlns).not.toMatch(/https?:\/\//i);
  });

  it('provides a multi-size favicon.ico with valid 16x16 and 32x32 PNG entries', () => {
    const icoPath = path.join(appDir, 'favicon.ico');
    expect(fs.existsSync(icoPath)).toBe(true);

    const ico = fs.readFileSync(icoPath);
    expect(ico.length).toBeGreaterThan(22);
    expect(ico.length).toBeLessThanOrEqual(16384);

    // ICONDIR: reserved=0, type=1 (icon), count=2
    expect(ico.readUInt16LE(0)).toBe(0);
    expect(ico.readUInt16LE(2)).toBe(1);
    expect(ico.readUInt16LE(4)).toBe(2);

    const expectedSizes = [16, 32];
    const seenSizes: number[] = [];

    for (let i = 0; i < 2; i += 1) {
      const entryOffset = 6 + i * 16;
      const width = ico.readUInt8(entryOffset);
      const height = ico.readUInt8(entryOffset + 1);
      const bytesInRes = ico.readUInt32LE(entryOffset + 8);
      const imageOffset = ico.readUInt32LE(entryOffset + 12);

      expect(width).toBe(height);
      expect(expectedSizes).toContain(width);
      expect(imageOffset).toBeGreaterThanOrEqual(6 + 2 * 16);
      expect(imageOffset + bytesInRes).toBeLessThanOrEqual(ico.length);

      const pngSlice = ico.subarray(imageOffset, imageOffset + bytesInRes);
      const dims = readPngDimensions(pngSlice);
      expect(dims.width).toBe(width);
      expect(dims.height).toBe(height);
      seenSizes.push(width);
    }

    expect(seenSizes.sort((a, b) => a - b)).toEqual([16, 32]);
  });

  it('provides a 180x180 apple-icon.png', () => {
    const applePath = path.join(appDir, 'apple-icon.png');
    expect(fs.existsSync(applePath)).toBe(true);

    const png = fs.readFileSync(applePath);
    expect(png.length).toBeGreaterThan(24);
    expect(png.length).toBeLessThanOrEqual(32768);

    const dims = readPngDimensions(png);
    expect(dims).toEqual({ width: 180, height: 180 });
  });
});
