import React from 'react';
import { AbsoluteFill, interpolate, spring, useCurrentFrame, useVideoConfig } from 'remotion';
import { Grid, Logo, TalkingBot, Wordmark } from './Brand';
import { Bubble, speakingLevel } from './Intro';
import type { ChatLine } from '../types';
import { Background, FONT, MONO } from './Stage';

const clamp = { extrapolateLeft: 'clamp', extrapolateRight: 'clamp' } as const;

/** Closing card: logo, both bots say goodbye, project link, fade to black. */
export const EndCard: React.FC<{ durationFrames: number; url: string; lines: ChatLine[] }> = ({ durationFrames, url, lines: LINES }) => {
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  const fadeIn = interpolate(frame, [0, 0.5 * fps], [0, 1], clamp);
  const fadeOut = interpolate(frame, [durationFrames - fps, durationFrames - 1], [1, 0], clamp);
  const botsIn = spring({ frame: frame - 0.6 * fps, fps, config: { damping: 15, stiffness: 110 } });
  const text = spring({ frame: frame - 1.0 * fps, fps, config: { damping: 20, stiffness: 120 } });
  const link = spring({ frame: frame - 1.4 * fps, fps, config: { damping: 18, stiffness: 140 } });
  // Both bots wave goodbye: a short rocking motion after their line.
  const wave = (atSec: number) => Math.sin(frame / 4) * 6 * interpolate(frame / fps, [atSec, atSec + 0.2, atSec + 1.6, atSec + 1.9], [0, 1, 1, 0], clamp);
  return (
    <AbsoluteFill style={{ opacity: Math.min(fadeIn, fadeOut), background: '#000' }}>
      <Background />
      <Grid opacity={0.6} />
      <AbsoluteFill style={{ alignItems: 'center', top: 170 }}>
        <Logo size={190} start={Math.round(0.1 * fps)} />
        <div style={{ marginTop: 26 }}>
          <Wordmark size={96} start={Math.round(0.6 * fps)} />
        </div>
        <div
          style={{
            marginTop: 22,
            fontFamily: FONT,
            fontSize: 34,
            fontWeight: 600,
            color: '#c9d8c9',
            opacity: text,
            transform: `translateY(${(1 - text) * 12}px)`,
          }}
        >
          Self-hosted AI agents for your team.
        </div>
        <div
          style={{
            marginTop: 30,
            padding: '12px 26px',
            borderRadius: 999,
            border: '1px solid rgba(255,255,255,0.16)',
            background: 'rgba(12,17,28,0.55)',
            backdropFilter: 'blur(12px)',
            fontFamily: MONO,
            fontSize: 26,
            color: '#fff',
            opacity: link,
            transform: `scale(${0.9 + 0.1 * link})`,
          }}
        >
          <span style={{ color: '#5eab60' }}>→</span> {url}
        </div>
      </AbsoluteFill>
      <div style={{ position: 'absolute', left: 170, top: 520, opacity: botsIn, transform: `translateX(${(1 - botsIn) * -300}px) rotate(${wave(LINES[0].atSec)}deg)` }}>
        <TalkingBot name="nova" size={190} speaking={speakingLevel(LINES, 'nova', frame, fps)} label="Nova" />
      </div>
      <div style={{ position: 'absolute', right: 170, top: 520, opacity: botsIn, transform: `translateX(${(1 - botsIn) * 300}px) rotate(${-wave(LINES[1].atSec)}deg)` }}>
        <TalkingBot name="rex" size={190} speaking={speakingLevel(LINES, 'rex', frame, fps)} label="Rex" />
      </div>
      <div style={{ position: 'absolute', left: 140, width: 460, top: 400 }}>
        <Bubble line={LINES[0]} align="left" />
      </div>
      <div style={{ position: 'absolute', right: 140, width: 460, top: 400 }}>
        <Bubble line={LINES[1]} align="right" />
      </div>
    </AbsoluteFill>
  );
};
