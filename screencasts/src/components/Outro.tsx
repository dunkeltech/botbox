import React from 'react';
import { AbsoluteFill, interpolate, spring, useCurrentFrame, useVideoConfig } from 'remotion';
import type { EpisodeDef } from '../types';
import { FONT, MONO } from './Stage';

const COLOR = { done: '#5eab60', next: '#f0b46a', queued: '#8ea68e' } as const;
const MARK = { done: '[✓]', next: '[›]', queued: '[ ]' } as const;

/** "Coming up next" as a terminal session inside the window. */
export const Outro: React.FC<{ number: number; outro: EpisodeDef['outro'] }> = ({ number, outro }) => {
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  const typeStart = Math.round(0.6 * fps);
  const typed = Math.max(0, Math.min(outro.command.length, Math.floor((frame - typeStart) / 2.4)));
  const rowsStart = typeStart + Math.round(outro.command.length * 2.4) + Math.round(0.35 * fps);
  const cursorOn = Math.floor(frame / (fps / 2)) % 2 === 0;
  const title = spring({ frame, fps, config: { damping: 18, stiffness: 120 } });
  const done = outro.rows.filter((r) => r.status === 'done').length;
  const bar = interpolate(frame, [rowsStart + outro.rows.length * 9, rowsStart + outro.rows.length * 9 + fps], [0, done / outro.rows.length], {
    extrapolateLeft: 'clamp',
    extrapolateRight: 'clamp',
  });
  return (
    <AbsoluteFill
      style={{
        background: 'radial-gradient(900px 500px at 20% 0%, rgba(94,171,96,0.12), transparent 70%), #0d131f',
        padding: '70px 90px',
        fontFamily: FONT,
        color: '#e6edf7',
      }}
    >
      <div style={{ opacity: title, transform: `translateY(${(1 - title) * 16}px)` }}>
        <div style={{ fontFamily: MONO, fontSize: 22, color: '#5eab60' }}>// episode {String(number).padStart(2, '0')} · complete</div>
        <div style={{ fontSize: 76, fontWeight: 800, letterSpacing: -2, marginTop: 10 }}>
          {outro.heading ?? 'Coming up next'}<span style={{ color: '#5eab60' }}>.</span>
        </div>
      </div>
      <div style={{ fontFamily: MONO, fontSize: 27, lineHeight: 1.75, marginTop: 34 }}>
        <div>
          <span style={{ color: '#5eab60' }}>$</span> {outro.command.slice(0, typed)}
          {frame < rowsStart && (
            <span style={{ display: 'inline-block', width: 14, height: 30, marginLeft: 4, verticalAlign: -5, background: cursorOn ? '#5eab60' : 'transparent' }} />
          )}
        </div>
        {outro.rows.map((r, i) => {
          const s = spring({ frame: frame - rowsStart - i * 9, fps, config: { damping: 20, stiffness: 160 } });
          return (
            <div
              key={r.slug}
              style={{ display: 'grid', gridTemplateColumns: '70px 330px 1fr 130px', opacity: s, transform: `translateX(${(1 - s) * -14}px)` }}
            >
              <span style={{ color: COLOR[r.status] }}>{MARK[r.status]}</span>
              <span style={{ color: '#5eab60' }}>{r.slug}</span>
              <span
                style={{
                  fontFamily: FONT,
                  color: r.status === 'done' ? '#8ea68e' : '#ffffff',
                  textDecoration: r.status === 'done' ? 'line-through' : 'none',
                }}
              >
                {r.title}
              </span>
              <span style={{ color: COLOR[r.status], textAlign: 'right' }}>{r.status}</span>
            </div>
          );
        })}
      </div>
      <div style={{ position: 'absolute', left: 90, right: 90, bottom: 60 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', fontFamily: MONO, fontSize: 18, color: '#8ea68e' }}>
          <span>
            <span style={{ color: '#5eab60' }}>//</span> series progress
          </span>
          <span>
            {done} / {outro.rows.length}
          </span>
        </div>
        <div style={{ marginTop: 12, height: 6, borderRadius: 3, background: 'rgba(255,255,255,0.08)', overflow: 'hidden' }}>
          <div style={{ height: '100%', width: `${bar * 100}%`, background: '#5eab60', boxShadow: '0 0 14px #5eab60' }} />
        </div>
      </div>
    </AbsoluteFill>
  );
};
