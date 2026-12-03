import React from 'react';
import { Img, interpolate, spring, staticFile, useCurrentFrame, useVideoConfig } from 'remotion';
import { FONT, MONO } from './Stage';

const clamp = { extrapolateLeft: 'clamp', extrapolateRight: 'clamp' } as const;

/**
 * The bot.Box logo from frontend/src/components/ui/primitives.tsx (BrandLogo,
 * dark variant), assembled piece by piece from `start`.
 */
export const Logo: React.FC<{ size: number; start?: number }> = ({ size, start = 0 }) => {
  const frame = useCurrentFrame() - start;
  const { fps } = useVideoConfig();
  const draw = interpolate(frame, [0, 0.9 * fps], [1, 0], clamp);
  const eyes = spring({ frame: frame - 0.55 * fps, fps, config: { damping: 12, stiffness: 180 } });
  const antenna = spring({ frame: frame - 0.8 * fps, fps, config: { damping: 10, stiffness: 160 } });
  const hexes = [0, 1, 2].map((i) => spring({ frame: frame - (0.95 + i * 0.09) * fps, fps, config: { damping: 12, stiffness: 200 } }));
  // A blink every few seconds keeps the logo alive.
  const blinkPhase = (frame % (3.4 * fps)) / fps;
  const blink = blinkPhase > 3.2 ? 0.15 : 1;
  const hex = (cx: number) => `${cx},91 ${cx + 6.1},94.5 ${cx + 6.1},101.5 ${cx},105 ${cx - 6.1},101.5 ${cx - 6.1},94.5`;
  return (
    <svg width={size} height={size} viewBox="0 0 160 160" fill="none" style={{ overflow: 'visible' }}>
      <defs>
        <filter id="glow" x="-50%" y="-50%" width="200%" height="200%">
          <feGaussianBlur stdDeviation="4" result="b" />
          <feMerge>
            <feMergeNode in="b" />
            <feMergeNode in="SourceGraphic" />
          </feMerge>
        </filter>
      </defs>
      <g style={{ transform: `translateY(${(1 - antenna) * -14}px)`, opacity: antenna }}>
        <line x1="80" y1="20" x2="80" y2="10" stroke="#c9d8c9" strokeWidth="6" strokeLinecap="round" />
        <circle cx="80" cy="8" r="7" fill="#5eab60" filter="url(#glow)" />
      </g>
      <path
        d="M49 20.3 111 20.3 142 74 111 127.7 49 127.7 18 74Z"
        stroke="#c9d8c9"
        strokeWidth="6"
        strokeLinejoin="round"
        pathLength={1}
        strokeDasharray={1}
        strokeDashoffset={draw}
      />
      {[60, 100].map((cx) => (
        <ellipse key={cx} cx={cx} cy="64" rx={12 * eyes} ry={12 * eyes * blink} fill="#5eab60" filter="url(#glow)" />
      ))}
      {['#8aa8db', '#6d8fce', '#3f5f9c'].map((c, i) => (
        <polygon
          key={c}
          points={hex(62 + i * 18)}
          fill={c}
          style={{ transformOrigin: `${62 + i * 18}px 98px`, transform: `scale(${hexes[i]})` }}
        />
      ))}
    </svg>
  );
};

/** "bot.Box" wordmark revealed from the left. */
export const Wordmark: React.FC<{ size: number; start?: number }> = ({ size, start = 0 }) => {
  const frame = useCurrentFrame() - start;
  const { fps } = useVideoConfig();
  const reveal = spring({ frame, fps, config: { damping: 20, stiffness: 120 } });
  return (
    <div
      style={{
        fontFamily: FONT,
        fontWeight: 900,
        fontSize: size,
        letterSpacing: -size * 0.02,
        color: '#ffffff',
        clipPath: `inset(0 ${(1 - reveal) * 100}% 0 0)`,
        transform: `translateX(${(1 - reveal) * -20}px)`,
        lineHeight: 1,
      }}
    >
      bot<span style={{ color: '#5eab60' }}>.</span>Box
    </div>
  );
};

/** A bot avatar that bobs and glows while it "speaks". */
export const TalkingBot: React.FC<{ name: 'nova' | 'rex'; size: number; speaking: number; label: string }> = ({ name, size, speaking, label }) => {
  const frame = useCurrentFrame();
  const bob = Math.sin(frame / 6) * 5 * speaking + Math.sin(frame / 40) * 3;
  const tilt = Math.sin(frame / 9) * 3 * speaking;
  return (
    <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', gap: 14 }}>
      <div style={{ position: 'relative', width: size, height: size }}>
        <div
          style={{
            position: 'absolute',
            inset: -18,
            borderRadius: size * 0.3,
            boxShadow: `0 0 ${40 + 30 * speaking}px rgba(94,171,96,${0.15 + 0.45 * speaking})`,
            border: `2px solid rgba(94,171,96,${0.15 + 0.6 * speaking})`,
          }}
        />
        <Img
          src={staticFile(`brand/${name}.svg`)}
          style={{ width: size, height: size, transform: `translateY(${bob}px) rotate(${tilt}deg)`, borderRadius: size * 0.22 }}
        />
      </div>
      <div style={{ fontFamily: MONO, fontSize: 22, color: '#c9d8c9', display: 'flex', alignItems: 'center', gap: 10 }}>
        <span style={{ width: 9, height: 9, borderRadius: 5, background: speaking > 0.5 ? '#5eab60' : '#8ea68e', boxShadow: speaking > 0.5 ? '0 0 10px #5eab60' : 'none' }} />
        {label}
      </div>
    </div>
  );
};

/** Three bouncing dots, as in a chat "is typing" indicator. */
export const TypingDots: React.FC = () => {
  const frame = useCurrentFrame();
  return (
    <span style={{ display: 'inline-flex', gap: 7, padding: '4px 2px' }}>
      {[0, 1, 2].map((i) => (
        <span
          key={i}
          style={{
            width: 10,
            height: 10,
            borderRadius: 5,
            background: '#c9d8c9',
            opacity: 0.5 + 0.5 * Math.max(0, Math.sin(frame / 5 - i * 0.9)),
            transform: `translateY(${-4 * Math.max(0, Math.sin(frame / 5 - i * 0.9))}px)`,
          }}
        />
      ))}
    </span>
  );
};

/** Faint perspective grid that slowly scrolls, for the technical look. */
export const Grid: React.FC<{ opacity?: number }> = ({ opacity = 1 }) => {
  const frame = useCurrentFrame();
  return (
    <div style={{ position: 'absolute', inset: 0, overflow: 'hidden', opacity, perspective: 900 }}>
      <div
        style={{
          position: 'absolute',
          left: '-50%',
          right: '-50%',
          top: '45%',
          height: '120%',
          transform: 'rotateX(68deg)',
          transformOrigin: '50% 0%',
          backgroundImage:
            'linear-gradient(rgba(140,170,220,0.16) 1px, transparent 1px), linear-gradient(90deg, rgba(140,170,220,0.16) 1px, transparent 1px)',
          backgroundSize: '80px 80px',
          backgroundPosition: `0 ${(frame * 1.2) % 80}px`,
          maskImage: 'linear-gradient(to bottom, rgba(0,0,0,0.9), transparent 80%)',
          WebkitMaskImage: 'linear-gradient(to bottom, rgba(0,0,0,0.9), transparent 80%)',
        }}
      />
    </div>
  );
};
