import React from 'react';
import { AbsoluteFill, useCurrentFrame } from 'remotion';

/** Size of the framed window: 82 % of the frame width, 16:9 content plus a title bar. */
export const WINDOW = { width: 1574, contentHeight: 885, barHeight: 38 };
export const WINDOW_LEFT = (1920 - WINDOW.width) / 2;
export const WINDOW_TOP = Math.round((1080 - WINDOW.contentHeight - WINDOW.barHeight) / 2);

export const FONT = 'Inter, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif';
export const MONO = 'ui-monospace, SFMono-Regular, Menlo, monospace';

/** Dark mesh gradient with two slowly drifting glows. */
export const Background: React.FC = () => {
  const f = useCurrentFrame();
  const drift = Math.sin(f / 240) * 4;
  return (
    <AbsoluteFill
      style={{
        background: [
          `radial-gradient(900px 620px at ${18 + drift}% ${12 - drift / 2}%, rgba(94,171,96,0.16), transparent 70%)`,
          `radial-gradient(1000px 700px at ${88 - drift}% ${92 + drift / 2}%, rgba(86,110,190,0.22), transparent 70%)`,
          'radial-gradient(1400px 900px at 50% 50%, rgba(255,255,255,0.03), transparent 70%)',
          'linear-gradient(135deg, #090D16 0%, #0E1424 55%, #131B2E 100%)',
        ].join(', '),
      }}
    />
  );
};

/** A macOS-style window: rounded, hairline border, deep soft shadow, minimal title bar. */
export const Window: React.FC<{ title: string; children: React.ReactNode }> = ({ title, children }) => (
  <div
    style={{
      position: 'absolute',
      left: WINDOW_LEFT,
      top: WINDOW_TOP,
      width: WINDOW.width,
      height: WINDOW.contentHeight + WINDOW.barHeight,
      borderRadius: 16,
      overflow: 'hidden',
      border: '1px solid rgba(255,255,255,0.12)',
      boxShadow: '0 50px 120px rgba(0,0,0,0.55), 0 18px 40px rgba(0,0,0,0.35)',
      background: '#0f1522',
    }}
  >
    <div
      style={{
        height: WINDOW.barHeight,
        display: 'flex',
        alignItems: 'center',
        padding: '0 16px',
        background: 'rgba(20,27,42,0.98)',
        borderBottom: '1px solid rgba(255,255,255,0.06)',
        position: 'relative',
      }}
    >
      {['#ff5f57', '#febc2e', '#28c840'].map((c) => (
        <span key={c} style={{ width: 12, height: 12, borderRadius: 6, background: c, marginRight: 8, opacity: 0.9 }} />
      ))}
      <span
        style={{
          position: 'absolute',
          left: 0,
          right: 0,
          textAlign: 'center',
          fontFamily: FONT,
          fontSize: 14,
          color: 'rgba(255,255,255,0.5)',
          letterSpacing: 0.2,
        }}
      >
        {title}
      </span>
    </div>
    <div style={{ position: 'relative', width: WINDOW.width, height: WINDOW.contentHeight, overflow: 'hidden' }}>{children}</div>
  </div>
);
