import React from 'react';
import { AbsoluteFill, interpolate, spring, useCurrentFrame, useVideoConfig } from 'remotion';
import type { TerminalInsertDef } from '../types';
import { MONO } from './Stage';

const clamp = { extrapolateLeft: 'clamp', extrapolateRight: 'clamp' } as const;
const COLOR = { cmd: '#ffffff', out: '#a8bda8', ok: '#5eab60', secret: '#f0b46a' } as const;
/** Frames per typed character of a command line. */
const TYPE_FRAMES = 2.4;

/**
 * A terminal on the viewer's own machine, laid over the recording. Used for
 * steps that happen outside botbox and must not be recorded for real, such as
 * creating a token: secret lines only ever show a masked placeholder.
 */
export const TerminalInsert: React.FC<{ def: TerminalInsertDef; durationFrames: number }> = ({ def, durationFrames }) => {
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  const enter = spring({ frame, fps, config: { damping: 18, stiffness: 140 } });
  const exit = interpolate(frame, [durationFrames - 0.4 * fps, durationFrames], [0, 1], clamp);
  const cursorOn = Math.floor(frame / (fps / 2)) % 2 === 0;
  return (
    <AbsoluteFill style={{ opacity: 1 - exit, background: `rgba(5,8,14,${0.55 * enter})`, alignItems: 'center', justifyContent: 'center' }}>
      <div
        style={{
          width: 1100,
          borderRadius: 16,
          overflow: 'hidden',
          border: '1px solid rgba(255,255,255,0.14)',
          boxShadow: '0 50px 120px rgba(0,0,0,0.6), 0 0 80px rgba(94,171,96,0.18)',
          background: 'rgba(13,19,31,0.97)',
          transform: `translateY(${(1 - enter) * 40}px) scale(${0.96 + 0.04 * enter})`,
          opacity: enter,
        }}
      >
        <div style={{ height: 44, display: 'flex', alignItems: 'center', padding: '0 18px', background: 'rgba(24,32,48,0.98)' }}>
          {['#ff5f57', '#febc2e', '#28c840'].map((c) => (
            <span key={c} style={{ width: 13, height: 13, borderRadius: 7, background: c, marginRight: 9 }} />
          ))}
          <span style={{ flex: 1, textAlign: 'center', fontFamily: MONO, fontSize: 18, color: 'rgba(255,255,255,0.6)', marginRight: 66 }}>{def.title}</span>
        </div>
        <div style={{ padding: '30px 38px 38px', fontFamily: MONO, fontSize: 30, lineHeight: 1.7, minHeight: 300 }}>
          {def.lines.map((line, i) => {
            const at = Math.round(line.atSec * fps);
            if (frame < at) return null;
            const isCmd = line.kind === 'cmd';
            const shown = isCmd ? line.text.slice(0, Math.floor((frame - at) / TYPE_FRAMES)) : line.text;
            const typing = isCmd && shown.length < line.text.length;
            const next = def.lines[i + 1];
            const last = !next || frame < Math.round(next.atSec * fps);
            return (
              <div key={i} style={{ color: COLOR[line.kind], whiteSpace: 'pre' }}>
                {isCmd && <span style={{ color: COLOR.ok }}>$ </span>}
                {shown}
                {(typing || (last && isCmd)) && (
                  <span style={{ display: 'inline-block', width: 15, height: 32, marginLeft: 3, verticalAlign: -6, background: cursorOn ? COLOR.ok : 'transparent' }} />
                )}
              </div>
            );
          })}
        </div>
      </div>
    </AbsoluteFill>
  );
};
