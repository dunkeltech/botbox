import React from 'react';
import { AbsoluteFill, Img, staticFile } from 'remotion';
import { Grid, Logo, Wordmark } from './components/Brand';
import { Background, FONT, MONO } from './components/Stage';

export type ThumbnailProps = {
  episode: number;
  /** Headline lines; the words in `accent` are drawn in the brand green. */
  lines: string[];
  accent: string;
  /** A frame of the bot's desktop below public/, the proof that the bot really works. */
  desktop: string;
  bubble: string;
  /** Title bar of the screenshot window. */
  windowTitle: string;
  /** Headline size; longer headlines need a smaller one to stay in the left column. */
  fontSize?: number;
};

const GREEN = '#5eab60';

function accentuate(line: string, accent: string): React.ReactNode {
  const i = line.indexOf(accent);
  if (i < 0) return line;
  return (
    <>
      {line.slice(0, i)}
      <span style={{ color: GREEN }}>{accent}</span>
      {line.slice(i + accent.length)}
    </>
  );
}

/**
 * YouTube thumbnail, rendered as a still from the last frame so the animated
 * brand parts (logo strokes, wordmark reveal) are complete. Text stays large:
 * thumbnails are mostly seen at 320 px width.
 */
export const Thumbnail: React.FC<ThumbnailProps> = ({ episode, lines, accent, desktop, bubble, windowTitle, fontSize = 124 }) => (
  <AbsoluteFill style={{ background: '#000' }}>
    <Background />
    <Grid opacity={0.45} />

    {/* The bot's desktop, slightly turned towards the headline. */}
    <div style={{ position: 'absolute', left: 930, top: 170, width: 930, perspective: 1800 }}>
      <div
        style={{
          transform: 'rotateY(-9deg) rotateZ(1deg)',
          borderRadius: 18,
          overflow: 'hidden',
          border: '1px solid rgba(255,255,255,0.16)',
          boxShadow: '0 60px 140px rgba(0,0,0,0.6), 0 0 90px rgba(94,171,96,0.25)',
          background: '#0f1522',
        }}
      >
        <div style={{ height: 40, display: 'flex', alignItems: 'center', padding: '0 18px', background: 'rgba(20,27,42,0.98)' }}>
          {['#ff5f57', '#febc2e', '#28c840'].map((c) => (
            <span key={c} style={{ width: 13, height: 13, borderRadius: 7, background: c, marginRight: 9 }} />
          ))}
          <span style={{ marginLeft: 14, fontFamily: MONO, fontSize: 18, color: 'rgba(255,255,255,0.55)' }}>{windowTitle}</span>
        </div>
        <Img src={staticFile(desktop)} style={{ display: 'block', width: '100%' }} />
      </div>
    </div>

    {/* Nova with the result, overlapping the window corner. */}
    <div style={{ position: 'absolute', left: 800, top: 650, display: 'flex', alignItems: 'flex-end', gap: 22 }}>
      <div
        style={{
          width: 250,
          height: 250,
          borderRadius: 60,
          boxShadow: '0 0 0 3px rgba(94,171,96,0.85), 0 0 70px rgba(94,171,96,0.55), 0 30px 60px rgba(0,0,0,0.5)',
          overflow: 'hidden',
        }}
      >
        <Img src={staticFile('brand/nova.svg')} style={{ width: 250, height: 250 }} />
      </div>
      <div
        style={{
          marginBottom: 150,
          padding: '18px 28px',
          borderRadius: 26,
          borderBottomLeftRadius: 6,
          background: 'rgba(20,40,26,0.92)',
          border: '2px solid rgba(94,171,96,0.7)',
          boxShadow: '0 20px 50px rgba(0,0,0,0.45)',
          color: '#fff',
          fontFamily: FONT,
          fontSize: 40,
          fontWeight: 700,
          whiteSpace: 'nowrap',
        }}
      >
        {bubble}
      </div>
    </div>

    {/* Headline. */}
    <div style={{ position: 'absolute', left: 90, top: 120, width: 820 }}>
      <div
        style={{
          display: 'inline-block',
          padding: '10px 22px',
          borderRadius: 999,
          background: GREEN,
          color: '#06130a',
          fontFamily: MONO,
          fontWeight: 800,
          fontSize: 32,
          letterSpacing: 2,
        }}
      >
        EPISODE {String(episode).padStart(2, '0')}
      </div>
      <div
        style={{
          marginTop: 34,
          fontFamily: FONT,
          fontWeight: 900,
          fontSize,
          lineHeight: 1.0,
          letterSpacing: -4,
          color: '#fff',
          textShadow: '0 8px 30px rgba(0,0,0,0.5)',
        }}
      >
        {lines.map((l) => (
          <div key={l}>{accentuate(l, accent)}</div>
        ))}
      </div>
    </div>

    <div style={{ position: 'absolute', left: 90, bottom: 80, display: 'flex', alignItems: 'center', gap: 22 }}>
      <Logo size={96} />
      <Wordmark size={72} />
    </div>
  </AbsoluteFill>
);
