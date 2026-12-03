import assert from 'node:assert/strict';
import { test } from 'node:test';
import { buildPlan, planCallouts, planClips, planZooms } from './plan.ts';
import type { ClipPlan, EpisodeDef, RecordedEvent } from './types.ts';

const FPS = 60;
const mark = (name: string, t: number): RecordedEvent => ({ t, type: 'mark', name });
const click = (t: number, extra: Partial<RecordedEvent> = {}): RecordedEvent =>
  ({ t, type: 'click', x: 0.5, y: 0.5, w: 0.05, h: 0.04, zoom: true, ...extra }) as RecordedEvent;
const clip = (over: Partial<ClipPlan> = {}): ClipPlan => ({
  startFrame: 0,
  durationFrames: 600,
  playFrames: 600,
  srcStartSec: 0,
  srcEndSec: 10,
  rate: 1,
  ...over,
});

test('fixed-rate clips keep their speed and flexible clips fill the rest exactly', () => {
  const events = [mark('a', 0), mark('b', 5000), mark('c', 10000), mark('d', 30000)];
  const clips = planClips([{ from: 'a', to: 'b', rate: 1 }, { from: 'c', to: 'd' }], events, 100, 900, FPS);
  assert.equal(clips[0].durationFrames, 300);
  assert.equal(clips[0].rate, 1);
  assert.equal(clips[1].startFrame, 400);
  assert.equal(clips[0].durationFrames + clips[1].durationFrames, 900);
  assert.equal(clips[1].rate, 20 / 10);
});

test('a short recording holds its last frame instead of playing in slow motion', () => {
  const events = [mark('a', 0), mark('b', 2000)];
  const [c] = planClips([{ from: 'a', to: 'b' }], events, 0, 600, FPS);
  assert.equal(c.rate, 0.6);
  assert.equal(c.playFrames, 200);
  assert.equal(c.durationFrames, 600);
});

test('optional clips without marks are skipped, required ones fail loudly', () => {
  const events = [mark('a', 0), mark('b', 4000)];
  const clips = planClips([{ from: 'x', to: 'y', optional: true }, { from: 'a', to: 'b' }], events, 0, 300, FPS);
  assert.equal(clips.length, 1);
  assert.throws(() => planClips([{ from: 'x', to: 'b' }], events, 0, 300, FPS), /missing mark x/);
  assert.throws(() => planClips([{ from: 'x', to: 'y', optional: true }], events, 0, 300, FPS), /no clips/);
});

test('no zoom in time-lapses or on events marked zoom: false', () => {
  assert.equal(planZooms([clip({ rate: 3, srcEndSec: 30 })], [click(2000)], FPS).length, 0);
  assert.equal(planZooms([clip()], [click(2000, { zoom: false })], FPS).length, 0);
  assert.equal(planZooms([clip()], [click(2000)], FPS).length, 1);
});

test('close events merge into one camera move; distant ones do not', () => {
  const merged = planZooms([clip()], [click(1000), click(2500, { x: 0.2 })], FPS);
  assert.equal(merged.length, 1);
  assert.equal(merged[0].points.length, 2);
  const apart = planZooms([clip()], [click(1000), click(6000)], FPS);
  assert.equal(apart.length, 2);
});

test('zooms end before the cut and small targets zoom closer than areas', () => {
  const [z] = planZooms([clip({ durationFrames: 300, playFrames: 300, srcEndSec: 5 })], [click(3000)], FPS);
  assert.ok(z.end <= 300 - 0.9 * FPS);
  assert.equal(z.scale, 1.5);
  const area = { t: 1000, type: 'focus', x: 0.5, y: 0.5, w: 0.4, h: 0.3, zoom: true, durationMs: 2000 } as RecordedEvent;
  assert.equal(planZooms([clip()], [area], FPS)[0].scale, 1.35);
});

test('at most three callouts, and only for events the video shows', () => {
  const events = [1000, 2000, 3000, 4000, 20000].map((t) => click(t, { callout: `c${t}` }));
  const out = planCallouts([clip()], events, FPS);
  assert.deepEqual(
    out.map((c) => c.text),
    ['c1000', 'c2000', 'c3000'],
  );
});

test('scenes follow the intro, are sized from the voiceover, and the end card closes the video', () => {
  const def: EpisodeDef = {
    id: 'e',
    number: 1,
    windowTitle: '',
    scenes: [
      { id: 's1', clips: [{ from: 'a', to: 'b' }] },
      { id: 's2', clips: [], outro: true },
    ],
    introSec: 2,
    intro: { labels: { nova: '', rex: '' }, channel: '', lines: [] },
    endCard: { sec: 3, url: '', lines: [] },
    outro: { command: '', rows: [] },
  };
  const plan = buildPlan(def, { viewport: { width: 1600, height: 900 }, scale: 1.5, video: 'v.webm', events: [mark('a', 0), mark('b', 9000)] }, { s1: 10, s2: 5 }, FPS);
  assert.equal(plan.introFrames, 2 * FPS);
  assert.equal(plan.scenes[0].startFrame, 2 * FPS);
  assert.equal(plan.scenes[0].durationFrames, (0.5 + 10 + 1.5) * FPS);
  assert.equal(plan.scenes[1].startFrame, plan.scenes[0].startFrame + plan.scenes[0].durationFrames);
  assert.equal(plan.scenes[1].durationFrames, (0.5 + 5 + 4) * FPS);
  assert.equal(plan.endCardStart, plan.scenes[1].startFrame + plan.scenes[1].durationFrames);
  assert.equal(plan.durationInFrames, plan.endCardStart + 3 * FPS);
  assert.equal(plan.scenes[0].audioFrame, plan.scenes[0].startFrame + 0.5 * FPS);
});

test('offsets cut a part out of a single mark range', () => {
  const events: RecordedEvent[] = [mark('start', 1000), mark('end', 20000)];
  const [head, tail] = planClips(
    [
      { from: 'start', to: 'start', toOffsetMs: 4000 },
      { from: 'end', fromOffsetMs: -5000, to: 'end' },
    ],
    events,
    0,
    600,
    FPS,
  );
  assert.deepEqual([head.srcStartSec, head.srcEndSec], [1, 5]);
  assert.deepEqual([tail.srcStartSec, tail.srcEndSec], [15, 20]);
  assert.equal(head.durationFrames + tail.durationFrames, 600);
});
