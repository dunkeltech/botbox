import React from 'react';
import { spring, useCurrentFrame, useVideoConfig } from 'remotion';
import type { ZoomSegment } from '../types';
import { WINDOW } from './Stage';

const SPRING = { damping: 18, stiffness: 120 };
/** How long a zoom-out keeps influencing the camera after a segment ends. */
const OUT_FRAMES_SEC = 1.2;

/** Camera state for one frame: scale and focus point (0..1 of the content). */
export function cameraAt(frame: number, fps: number, zooms: ZoomSegment[]) {
  let active: ZoomSegment | undefined;
  for (const z of zooms) {
    if (z.start <= frame && frame < z.end + OUT_FRAMES_SEC * fps) active = z;
  }
  if (!active) return { scale: 1, x: 0.5, y: 0.5 };
  const zin = spring({ frame: frame - active.start, fps, config: SPRING });
  const zout = frame > active.end ? spring({ frame: frame - active.end, fps, config: SPRING }) : 0;
  const progress = Math.min(1, Math.max(0, zin - zout));
  // Glide between the points of a segment with the same spring.
  let x = active.points[0].x;
  let y = active.points[0].y;
  for (const p of active.points.slice(1)) {
    if (p.frame > frame) break;
    const k = spring({ frame: frame - p.frame, fps, config: SPRING });
    x += (p.x - x) * k;
    y += (p.y - y) * k;
  }
  return { scale: 1 + (active.scale - 1) * progress, x, y };
}

/** Zooms its children towards the active focus point, never past the content edges. */
export const Camera: React.FC<{ zooms: ZoomSegment[]; children: React.ReactNode }> = ({ zooms, children }) => {
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  const { scale, x, y } = cameraAt(frame, fps, zooms);
  const W = WINDOW.width;
  const H = WINDOW.contentHeight;
  const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v));
  // Bring the focus point to the centre, but keep the visible area inside the recording.
  const qx = clamp(x * W, W / (2 * scale), W - W / (2 * scale));
  const qy = clamp(y * H, H / (2 * scale), H - H / (2 * scale));
  return (
    <div
      style={{
        position: 'absolute',
        inset: 0,
        transformOrigin: '50% 50%',
        transform: `scale(${scale}) translate(${W / 2 - qx}px, ${H / 2 - qy}px)`,
      }}
    >
      {children}
    </div>
  );
};
