import React from 'react';
import { AbsoluteFill, interpolate, spring, useCurrentFrame, useVideoConfig } from 'remotion';
import { Grid, Logo, TalkingBot, TypingDots, Wordmark } from './Brand';
import type { ChatLine, EpisodeDef } from '../types';
import { Background, FONT, MONO } from './Stage';

const clamp = { extrapolateLeft: 'clamp', extrapolateRight: 'clamp' } as const;

export type { ChatLine };

const TYPING_SEC = 0.6;
const SPEAK_SEC = 0.9;

/** 0..1: how much a bot is "speaking" at this frame (typing or just sent). */
export function speakingLevel(lines: ChatLine[], who: ChatLine['who'], frame: number, fps: number): number {
  let level = 0;
  for (const l of lines) {
    if (l.who !== who) continue;
    const t = frame / fps;
    const v = interpolate(t, [l.atSec - TYPING_SEC, l.atSec - TYPING_SEC + 0.15, l.atSec + SPEAK_SEC, l.atSec + SPEAK_SEC + 0.3], [0, 1, 1, 0], clamp);
    level = Math.max(level, v);
  }
  return level;
}

/** A chat bubble that springs in at its time, after a typing indicator. */
export const Bubble: React.FC<{ line: ChatLine; align: 'left' | 'right' }> = ({ line, align }) => {
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  const at = line.atSec * fps;
  const typing = frame >= at - TYPING_SEC * fps && frame < at;
  const s = spring({ frame: frame - at, fps, config: { damping: 15, stiffness: 170 } });
  if (frame < at - TYPING_SEC * fps) return null;
  const nova = line.who === 'nova';
  return (
    <div style={{ display: 'flex', justifyContent: align === 'left' ? 'flex-start' : 'flex-end' }}>
      <div
        style={{
          maxWidth: 520,
          padding: '14px 22px',
          borderRadius: 22,
          borderBottomLeftRadius: align === 'left' ? 6 : 22,
          borderBottomRightRadius: align === 'right' ? 6 : 22,
          background: nova ? 'rgba(63,145,71,0.22)' : 'rgba(74,94,146,0.30)',
          border: `1px solid ${nova ? 'rgba(94,171,96,0.45)' : 'rgba(138,168,219,0.45)'}`,
          backdropFilter: 'blur(12px)',
          boxShadow: '0 14px 40px rgba(0,0,0,0.3)',
          color: '#fff',
          fontFamily: FONT,
          fontSize: 28,
          fontWeight: 600,
          letterSpacing: -0.2,
          transformOrigin: align === 'left' ? '0% 100%' : '100% 100%',
          transform: typing ? 'none' : `scale(${0.85 + 0.15 * s}) translateY(${(1 - s) * 14}px)`,
          opacity: typing ? 1 : s,
        }}
      >
        {typing ? <TypingDots /> : line.text}
      </div>
    </div>
  );
};

/** Opening: the logo assembles, then Nova and Rex talk in a group chat. */
export const Intro: React.FC<{ durationFrames: number; number: number; intro: EpisodeDef['intro'] }> = ({ durationFrames, number, intro }) => {
  const LINES = intro.lines;
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  const lift = spring({ frame: frame - 1.7 * fps, fps, config: { damping: 18, stiffness: 120 } });
  const botsIn = spring({ frame: frame - 1.9 * fps, fps, config: { damping: 16, stiffness: 110 } });
  const tagline = spring({ frame: frame - 0.9 * fps, fps, config: { damping: 20, stiffness: 120 } });
  // Exit: push through towards the camera, then the episode window takes over.
  const exitStart = durationFrames - Math.round(0.6 * fps);
  const exit = interpolate(frame, [exitStart, durationFrames], [0, 1], clamp);
  const novaSpeak = speakingLevel(LINES, 'nova', frame, fps);
  const rexSpeak = speakingLevel(LINES, 'rex', frame, fps);
  // Data packets run along the link towards whoever is listening.
  const toRex = novaSpeak >= rexSpeak;
  const packets = [0, 1, 2, 3].map((i) => (((frame / fps) * 0.9 + i / 4) % 1));
  const linkOn = interpolate(frame, [2.1 * fps, 2.5 * fps], [0, 1], clamp);
  return (
    <AbsoluteFill style={{ opacity: 1 - exit, transform: `scale(${1 + exit * 0.12})`, filter: `blur(${exit * 6}px)` }}>
      <Background />
      <Grid opacity={0.7} />
      <AbsoluteFill style={{ alignItems: 'center', justifyContent: 'center' }}>
        <div
          style={{
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            transform: `translateY(${-lift * 330}px) scale(${1 - lift * 0.45})`,
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: 34 }}>
            <Logo size={230} />
            <Wordmark size={130} start={Math.round(0.5 * fps)} />
          </div>
          <div
            style={{
              marginTop: 26,
              fontFamily: MONO,
              fontSize: 28,
              color: '#a8bda8',
              opacity: tagline * (1 - lift),
              transform: `translateY(${(1 - tagline) * 10}px)`,
            }}
          >
            <span style={{ color: '#5eab60' }}>//</span> AI agents with their own computer
          </div>
        </div>
      </AbsoluteFill>
      {intro.title && (
        <div style={{ position: 'absolute', left: 0, right: 0, top: 318, display: 'flex', justifyContent: 'center', opacity: lift }}>
          <div
            style={{
              padding: '8px 20px',
              borderRadius: 999,
              border: '1px solid rgba(255,255,255,0.14)',
              background: 'rgba(12,17,28,0.55)',
              backdropFilter: 'blur(12px)',
              fontFamily: MONO,
              fontSize: 22,
              color: '#c9d8c9',
              transform: `translateY(${(1 - lift) * 12}px)`,
            }}
          >
            <span style={{ color: '#5eab60' }}>episode {String(number).padStart(2, '0')}</span> · {intro.title}
          </div>
        </div>
      )}
      <div style={{ position: 'absolute', left: 250, top: 420, transform: `translateX(${(1 - botsIn) * -420}px)`, opacity: botsIn }}>
        <TalkingBot name="nova" size={210} speaking={novaSpeak} label={intro.labels.nova} />
      </div>
      <div style={{ position: 'absolute', right: 250, top: 420, transform: `translateX(${(1 - botsIn) * 420}px)`, opacity: botsIn }}>
        <TalkingBot name="rex" size={210} speaking={rexSpeak} label={intro.labels.rex} />
      </div>
      <div style={{ position: 'absolute', left: 560, right: 560, top: 400, display: 'flex', flexDirection: 'column', gap: 18 }}>
        {LINES.map((l, i) => (
          <Bubble key={i} line={l} align={l.who === 'nova' ? 'left' : 'right'} />
        ))}
      </div>
      <svg style={{ position: 'absolute', left: 0, top: 0, opacity: linkOn }} width={1920} height={1080}>
        <line x1={480} y1={830} x2={1440} y2={830} stroke="rgba(140,170,220,0.35)" strokeWidth={2} strokeDasharray="6 10" strokeDashoffset={-frame} />
        {packets.map((p, i) => {
          const x = toRex ? 480 + p * 960 : 1440 - p * 960;
          return <circle key={i} cx={x} cy={830} r={5} fill="#5eab60" opacity={Math.sin(p * Math.PI)} style={{ filter: 'drop-shadow(0 0 6px #5eab60)' }} />;
        })}
      </svg>
      <div style={{ position: 'absolute', left: 0, right: 0, top: 856, textAlign: 'center', fontFamily: MONO, fontSize: 20, color: '#8ea68e', opacity: linkOn }}>
        <span style={{ color: '#5eab60' }}>#</span> {intro.channel}
      </div>
    </AbsoluteFill>
  );
};
