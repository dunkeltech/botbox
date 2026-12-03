import React from 'react';
import { Sequence, spring, useCurrentFrame, useVideoConfig } from 'remotion';
import type { CalloutPlan } from '../types';
import { FONT, WINDOW, WINDOW_LEFT, WINDOW_TOP } from './Stage';

const Pill: React.FC<{ text: string; durationFrames: number }> = ({ text, durationFrames }) => {
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  const enter = spring({ frame, fps, config: { damping: 16, stiffness: 140 } });
  const exit = spring({ frame: frame - (durationFrames - Math.round(0.45 * fps)), fps, config: { damping: 20, stiffness: 160 } });
  const shown = Math.max(0, enter - exit);
  const words = text.split(' ');
  return (
    <div
      style={{
        position: 'absolute',
        left: WINDOW_LEFT + 36,
        top: WINDOW_TOP + WINDOW.barHeight + WINDOW.contentHeight - 108,
        display: 'flex',
        alignItems: 'center',
        gap: 14,
        padding: '16px 26px 16px 20px',
        borderRadius: 999,
        background: 'rgba(12,17,28,0.58)',
        border: '1px solid rgba(255,255,255,0.18)',
        backdropFilter: 'blur(12px)',
        WebkitBackdropFilter: 'blur(12px)',
        boxShadow: '0 18px 50px rgba(0,0,0,0.35)',
        opacity: shown,
        transform: `translateY(${(1 - shown) * 24}px) scale(${0.94 + 0.06 * shown})`,
        fontFamily: FONT,
        fontWeight: 700,
        fontSize: 30,
        letterSpacing: -0.3,
        color: '#fff',
      }}
    >
      <span style={{ width: 10, height: 10, borderRadius: 5, background: '#5eab60', boxShadow: '0 0 14px #5eab60' }} />
      {words.map((w, i) => {
        // Kinetic typography: each word springs in slightly after the previous one.
        const s = spring({ frame: frame - 4 - i * 3, fps, config: { damping: 14, stiffness: 160 } });
        return (
          <span key={i} style={{ display: 'inline-block', opacity: s, transform: `translateY(${(1 - s) * 12}px)` }}>
            {w}
          </span>
        );
      })}
    </div>
  );
};

/** Short feature labels at the key moments of the recording. */
export const Callouts: React.FC<{ callouts: CalloutPlan[] }> = ({ callouts }) => (
  <>
    {callouts.map((c, i) => (
      <Sequence key={i} from={c.frame} durationInFrames={c.durationFrames} layout="none">
        <Pill text={c.text} durationFrames={c.durationFrames} />
      </Sequence>
    ))}
  </>
);
