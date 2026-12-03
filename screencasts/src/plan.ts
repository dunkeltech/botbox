// Turns the recording timeline and the voiceover lengths into a frame-exact plan.
// Pure functions only, so the plan is the same in the studio and in the renderer.
import type { CalloutPlan, ClipPlan, EpisodeDef, EpisodePlan, EventsFile, RecordedEvent, ScenePlan, ZoomPoint, ZoomSegment } from './types';

/** The voice starts this long after a cut. */
export const VOICE_LEAD_SEC = 0.5;
/** Breathing room after the voice ends. */
export const VOICE_TAIL_SEC = 1.5;
/** The outro holds longer so the list can finish and the video can fade out. */
export const OUTRO_TAIL_SEC = 4;
/** Slower than this looks like slow motion; the clip then holds its last frame instead. */
const MIN_RATE = 0.6;
/** Above this the recording is a time-lapse: zooming on clicks would only flicker. */
const MAX_ZOOM_RATE = 2.2;
const ZOOM_LEAD_SEC = 0.3;
const ZOOM_MIN_HOLD_SEC = 1.4;
/** Segments closer than this merge into one, so the camera never jumps from a half-finished zoom-out. */
const ZOOM_MERGE_GAP_SEC = 1.0;
/** Zoom-out must be done before a cut. */
const ZOOM_OUT_BEFORE_CUT_SEC = 0.9;
const CALLOUT_SEC = 2.8;
const MAX_CALLOUTS = 3;

type Interactive = Exclude<RecordedEvent, { type: 'mark' }>;

function markTime(events: RecordedEvent[], name: string): number | undefined {
  const e = events.find((ev) => ev.type === 'mark' && ev.name === name);
  return e?.t;
}

/** Builds the episode plan. audioSec maps scene id to voiceover length in seconds. */
export function buildPlan(def: EpisodeDef, file: EventsFile, audioSec: Record<string, number>, fps: number): EpisodePlan {
  const scenes: ScenePlan[] = [];
  const introFrames = Math.round(def.introSec * fps);
  const endCardFrames = Math.round(def.endCard.sec * fps);
  let cursor = introFrames;
  for (const scene of def.scenes) {
    const voice = audioSec[scene.id] ?? 0;
    const sec = VOICE_LEAD_SEC + voice + (scene.outro ? OUTRO_TAIL_SEC : VOICE_TAIL_SEC);
    const durationFrames = Math.round(sec * fps);
    scenes.push({
      id: scene.id,
      startFrame: cursor,
      durationFrames,
      audioFrame: cursor + Math.round(VOICE_LEAD_SEC * fps),
      audio: `${scene.id}.mp3`,
      outro: !!scene.outro,
      ...(scene.terminal ? { terminal: scene.terminal } : {}),
      clips: scene.outro ? [] : planClips(scene.clips, file.events, cursor, durationFrames, fps),
    });
    cursor += durationFrames;
  }
  const allClips = scenes.flatMap((s) => s.clips);
  return {
    durationInFrames: cursor + endCardFrames,
    introFrames,
    endCardStart: cursor,
    endCardFrames,
    video: file.video,
    scenes,
    zooms: planZooms(allClips, file.events, fps),
    callouts: planCallouts(allClips, file.events, fps),
    redactions: file.redactions ?? [],
  };
}

/** Splits a scene between its clips: fixed-rate clips first, the rest by source length. */
export function planClips(defs: EpisodeDef['scenes'][number]['clips'], events: RecordedEvent[], start: number, total: number, fps: number): ClipPlan[] {
  const resolved = defs
    .map((c) => {
      const a = markTime(events, c.from);
      const b = markTime(events, c.to);
      if (a === undefined || b === undefined) {
        if (c.optional) return null;
        throw new Error(`missing mark ${a === undefined ? c.from : c.to}`);
      }
      const srcStartSec = (a + (c.fromOffsetMs ?? 0)) / 1000;
      const srcEndSec = (b + (c.toOffsetMs ?? 0)) / 1000;
      return { def: c, srcStartSec, srcEndSec, len: Math.max(0.1, srcEndSec - srcStartSec) };
    })
    .filter((c): c is NonNullable<typeof c> => c !== null);
  if (resolved.length === 0) throw new Error('scene has no clips');

  const fixedFrames = resolved.filter((c) => c.def.rate).map((c) => Math.round((c.len / c.def.rate!) * fps));
  const fixedTotal = fixedFrames.reduce((a, b) => a + b, 0);
  const flexLen = resolved.filter((c) => !c.def.rate).reduce((a, c) => a + c.len, 0);
  const free = Math.max(0, total - fixedTotal);

  const out: ClipPlan[] = [];
  let at = start;
  let fixedIdx = 0;
  resolved.forEach((c, i) => {
    let frames = c.def.rate ? fixedFrames[fixedIdx++] : Math.round((free * c.len) / (flexLen || 1));
    // The last clip absorbs rounding, so scenes stay frame-exact.
    if (i === resolved.length - 1) frames = start + total - at;
    frames = Math.max(1, frames);
    let rate = c.def.rate ?? c.len / (frames / fps);
    let playFrames = frames;
    if (rate < MIN_RATE) {
      rate = MIN_RATE;
      playFrames = Math.min(frames, Math.round((c.len / rate) * fps));
    }
    out.push({ startFrame: at, durationFrames: frames, playFrames, srcStartSec: c.srcStartSec, srcEndSec: c.srcEndSec, rate });
    at += frames;
  });
  return out;
}

/** Maps a recording timestamp to a composition frame, if a clip shows it. */
function frameOf(clips: ClipPlan[], tMs: number, fps: number): { clip: ClipPlan; frame: number } | null {
  const t = tMs / 1000;
  for (const clip of clips) {
    if (t < clip.srcStartSec || t >= clip.srcEndSec) continue;
    const frame = clip.startFrame + Math.round(((t - clip.srcStartSec) / clip.rate) * fps);
    if (frame < clip.startFrame + clip.playFrames) return { clip, frame };
  }
  return null;
}

/** Groups zoomable clicks and focus areas into camera moves. */
export function planZooms(clips: ClipPlan[], events: RecordedEvent[], fps: number): ZoomSegment[] {
  const candidates: { clip: ClipPlan; start: number; end: number; point: ZoomPoint; small: boolean }[] = [];
  for (const ev of events) {
    if (ev.type === 'mark' || !ev.zoom) continue;
    const hit = frameOf(clips, ev.t, fps);
    if (!hit || hit.clip.rate > MAX_ZOOM_RATE) continue;
    const holdSec = Math.max((ev.durationMs ?? 0) / 1000 / hit.clip.rate, ZOOM_MIN_HOLD_SEC);
    const cutLimit = hit.clip.startFrame + hit.clip.durationFrames - Math.round(ZOOM_OUT_BEFORE_CUT_SEC * fps);
    const start = Math.max(hit.clip.startFrame, hit.frame - Math.round(ZOOM_LEAD_SEC * fps));
    const end = Math.min(cutLimit, hit.frame + Math.round(holdSec * fps));
    if (end - start < Math.round(0.6 * fps)) continue;
    candidates.push({ clip: hit.clip, start, end, point: { frame: hit.frame, x: ev.x, y: ev.y }, small: isSmall(ev) });
  }
  candidates.sort((a, b) => a.start - b.start);

  const segments: (ZoomSegment & { clip: ClipPlan; small: boolean })[] = [];
  for (const c of candidates) {
    const last = segments[segments.length - 1];
    if (last && last.clip === c.clip && c.start - last.end < Math.round(ZOOM_MERGE_GAP_SEC * fps)) {
      last.end = Math.max(last.end, c.end);
      last.points.push(c.point);
      last.small = last.small && c.small;
      continue;
    }
    segments.push({ start: c.start, end: c.end, scale: 0, points: [c.point], clip: c.clip, small: c.small });
  }
  return segments.map(({ clip: _clip, small, ...s }) => ({ ...s, scale: small ? 1.5 : 1.35 }));
}

/**
 * Clicks on small targets and tiny focus areas (a field) get the closer zoom.
 * Larger focus areas stay at 1.35 so their headings remain in view.
 */
function isSmall(ev: Interactive): boolean {
  if (ev.type === 'click') return ev.w < 0.3 && ev.h < 0.3;
  return ev.w < 0.2 && ev.h < 0.12;
}

/** The first few events that carry a callout text. */
export function planCallouts(clips: ClipPlan[], events: RecordedEvent[], fps: number): CalloutPlan[] {
  const out: CalloutPlan[] = [];
  for (const ev of events) {
    if (ev.type === 'mark' || !ev.callout) continue;
    const hit = frameOf(clips, ev.t, fps);
    if (!hit) continue;
    const end = hit.clip.startFrame + hit.clip.durationFrames;
    out.push({ frame: hit.frame, durationFrames: Math.min(Math.round(CALLOUT_SEC * fps), end - hit.frame), text: ev.callout });
    if (out.length === MAX_CALLOUTS) break;
  }
  return out;
}
