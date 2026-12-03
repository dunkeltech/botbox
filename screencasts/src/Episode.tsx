import React from 'react';
import { AbsoluteFill, Audio, Freeze, interpolate, OffthreadVideo, Sequence, spring, staticFile, useCurrentFrame, useVideoConfig } from 'remotion';
import { Callouts } from './components/Callout';
import { Camera } from './components/Camera';
import { EndCard } from './components/EndCard';
import { Intro } from './components/Intro';
import { Outro } from './components/Outro';
import { TerminalInsert } from './components/TerminalInsert';
import { Background, Window } from './components/Stage';
import type { ClipPlan, EpisodeDef, EpisodePlan, Redaction } from './types';

export type EpisodeProps = { def: EpisodeDef; plan: EpisodePlan | null };

/** Linear fade-in and fade-out envelope for a sequence of `length` frames. */
function fade(f: number, length: number, inFrames: number, outFrames: number): number {
  const fadeIn = inFrames > 0 ? Math.min(1, f / inFrames) : 1;
  const fadeOut = Math.min(1, Math.max(0, (length - f) / outFrames));
  return Math.min(fadeIn, fadeOut);
}

// A recording frame lasts 40 ms at 25 fps. Redactions within this distance of
// the shown source time are drawn, so an off-by-one frame never shows the area.
const REDACT_WINDOW_SEC = 0.045;

/** Blurs the redacted areas of the source frame that a clip shows right now. */
const Redactions: React.FC<{ clip: ClipPlan; items: Redaction[]; frozen?: boolean }> = ({ clip, items, frozen }) => {
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  const f = frozen ? clip.playFrames - 1 : frame;
  const t = clip.srcStartSec + (f / fps) * clip.rate;
  const hits = items.filter((r) => Math.abs(r.t - t) <= REDACT_WINDOW_SEC);
  return (
    <>
      {hits.map((r, i) => (
        <div
          key={i}
          style={{
            position: 'absolute',
            left: `${r.x * 100}%`,
            top: `${r.y * 100}%`,
            width: `${r.w * 100}%`,
            height: `${r.h * 100}%`,
            borderRadius: 6,
            backdropFilter: 'blur(9px)',
            WebkitBackdropFilter: 'blur(9px)',
            background: 'rgba(246, 246, 243, 0.55)',
          }}
        />
      ))}
    </>
  );
};

const Clip: React.FC<{ src: string; clip: ClipPlan; redactions: Redaction[] }> = ({ src, clip, redactions }) => {
  const { fps } = useVideoConfig();
  const items = redactions.filter((r) => r.t >= clip.srcStartSec - 1 && r.t <= clip.srcEndSec + 1);
  const video = (
    <OffthreadVideo
      src={src}
      muted
      startFrom={Math.round(clip.srcStartSec * fps)}
      playbackRate={clip.rate}
      style={{ width: '100%', height: '100%', objectFit: 'cover' }}
    />
  );
  return (
    <>
      <Sequence from={clip.startFrame} durationInFrames={clip.playFrames}>
        {video}
        {items.length > 0 && <Redactions clip={clip} items={items} />}
      </Sequence>
      {clip.playFrames < clip.durationFrames && (
        // The recording ran out before the voice did: hold its last frame.
        <Sequence from={clip.startFrame + clip.playFrames} durationInFrames={clip.durationFrames - clip.playFrames}>
          <Freeze frame={clip.playFrames - 1}>{video}</Freeze>
          {items.length > 0 && <Redactions clip={clip} items={items} frozen />}
        </Sequence>
      )}
    </>
  );
};

/** The whole episode: framed recording, camera, callouts, voiceover, outro. */
export const Episode: React.FC<EpisodeProps> = ({ def, plan }) => {
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  if (!plan) return <Background />;
  const src = staticFile(`${def.id}/${plan.video}`);
  // The window springs in (0.5 s) while the intro pushes out, and hands over to
  // the end card with a short crossfade.
  const overlap = Math.round(0.5 * fps);
  const windowStart = plan.introFrames - overlap;
  const intro = spring({ frame: frame - windowStart, fps, config: { damping: 20, stiffness: 140 }, durationInFrames: overlap });
  const fadeOut = interpolate(frame, [plan.endCardStart - overlap, plan.endCardStart], [1, 0], {
    extrapolateLeft: 'clamp',
    extrapolateRight: 'clamp',
  });
  return (
    <AbsoluteFill style={{ background: '#000' }}>
      <Sequence durationInFrames={plan.introFrames}>
        <Intro durationFrames={plan.introFrames} number={def.number} intro={def.intro} />
      </Sequence>
      <AbsoluteFill style={{ opacity: frame < windowStart ? 0 : Math.min(intro, fadeOut) }}>
        <Background />
        <AbsoluteFill style={{ transform: `scale(${0.94 + 0.06 * intro})` }}>
          <Window title={def.windowTitle}>
            <Camera zooms={plan.zooms}>
              {plan.scenes.flatMap((s) => s.clips.map((c, i) => <Clip key={`${s.id}-${i}`} src={src} clip={c} redactions={plan.redactions} />))}
            </Camera>
            {plan.scenes
              .filter((s) => s.outro)
              .map((s) => (
                <Sequence key={s.id} from={s.startFrame} durationInFrames={s.durationFrames}>
                  <Outro number={def.number} outro={def.outro} />
                </Sequence>
              ))}
          </Window>
          <Callouts callouts={plan.callouts} />
          {plan.scenes
            .filter((s) => s.terminal)
            .map((s) => {
              const from = s.startFrame + Math.round(s.terminal!.fromSec * fps);
              const length = s.startFrame + s.durationFrames - from;
              return (
                <Sequence key={`${s.id}-terminal`} from={from} durationInFrames={length}>
                  <TerminalInsert def={s.terminal!} durationFrames={length} />
                </Sequence>
              );
            })}
        </AbsoluteFill>
      </AbsoluteFill>
      <Sequence from={plan.endCardStart - overlap} durationInFrames={plan.endCardFrames + overlap}>
        <EndCard durationFrames={plan.endCardFrames + overlap} url={def.endCard.url} lines={def.endCard.lines} />
      </Sequence>
      {def.music && (
        <>
          <Sequence durationInFrames={plan.introFrames + overlap}>
            <Audio
              src={staticFile(def.music.intro)}
              volume={(f) => def.music!.volume * fade(f, plan.introFrames + overlap, 0, Math.round(0.8 * fps))}
            />
          </Sequence>
          <Sequence from={plan.endCardStart - overlap} durationInFrames={plan.endCardFrames + overlap}>
            <Audio
              src={staticFile(def.music.outro)}
              volume={(f) => def.music!.volume * fade(f, plan.endCardFrames + overlap, Math.round(0.25 * fps), fps)}
            />
          </Sequence>
        </>
      )}
      {plan.scenes.map((s) => (
        <Sequence key={s.id} from={s.audioFrame}>
          <Audio src={staticFile(`${def.id}/audio/${s.audio}`)} />
        </Sequence>
      ))}
    </AbsoluteFill>
  );
};
