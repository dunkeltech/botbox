/** One entry of events.json, written by record/recorder.mjs. */
export type RecordedEvent =
  | { t: number; type: 'mark'; name: string }
  | {
      t: number;
      type: 'click' | 'focus';
      /** Centre and size, normalised to the recorded viewport (0..1). */
      x: number;
      y: number;
      w: number;
      h: number;
      durationMs?: number;
      zoom: boolean;
      callout?: string;
      label?: string;
    };

/**
 * An area of the recording to hide at one source time, for example a masked
 * token preview that the recorder could not blur in the page. Coordinates are
 * normalised to the recording (0..1).
 */
export type Redaction = { t: number; x: number; y: number; w: number; h: number };

export type EventsFile = {
  viewport: { width: number; height: number };
  scale: number;
  video: string;
  events: RecordedEvent[];
  redactions?: Redaction[];
};

/** A cut from the recording, bounded by two marks. */
export type ClipDef = {
  from: string;
  to: string;
  fromOffsetMs?: number;
  toOffsetMs?: number;
  /** Fixed playback rate, e.g. 1 for typing. Without it the clip shares the free scene time. */
  rate?: number;
  /** Skip the clip when its marks are missing (for example no approval card appeared). */
  optional?: boolean;
};

/** A terminal on the viewer's machine, shown over a scene from fromSec to its end. */
export type TerminalInsertDef = {
  fromSec: number;
  title: string;
  lines: { kind: 'cmd' | 'out' | 'ok' | 'secret'; text: string; atSec: number }[];
};

export type SceneDef = { id: string; clips: ClipDef[]; outro?: boolean; terminal?: TerminalInsertDef };

/** A chat bubble in the intro or on the end card. */
export type ChatLine = { who: 'nova' | 'rex'; atSec: number; text: string };

export type EpisodeDef = {
  id: string;
  /** Position in the series, shown in the intro and the outro. */
  number: number;
  /** Text in the window title bar. */
  windowTitle: string;
  scenes: SceneDef[];
  /** Length of the animated opening before the first scene. */
  introSec: number;
  /**
   * The opening chat between Nova and Rex. title, when set, names the episode
   * under the logo; channel is the caption below the bots.
   */
  intro: { title?: string; labels: { nova: string; rex: string }; channel: string; lines: ChatLine[] };
  /** Closing card after the last scene; url is shown as the call to action. */
  endCard: { sec: number; url: string; lines: ChatLine[] };
  /**
   * Music under the intro and the end card, as paths below public/, at this volume.
   * Episodes share the tracks, so the series sounds the same everywhere.
   */
  music?: { intro: string; outro: string; volume: number };
  /** The closing terminal. heading replaces "Coming up next", for example after the last episode. */
  outro: { command: string; heading?: string; rows: { status: 'done' | 'next' | 'queued'; slug: string; title: string }[] };
};

export type ClipPlan = {
  startFrame: number;
  durationFrames: number;
  /** Frames that actually play; the rest of the clip holds the last frame. */
  playFrames: number;
  srcStartSec: number;
  srcEndSec: number;
  rate: number;
};

export type ScenePlan = {
  id: string;
  startFrame: number;
  durationFrames: number;
  audioFrame: number;
  audio: string;
  outro: boolean;
  terminal?: TerminalInsertDef;
  clips: ClipPlan[];
};

export type ZoomPoint = { frame: number; x: number; y: number };
export type ZoomSegment = { start: number; end: number; scale: number; points: ZoomPoint[] };
export type CalloutPlan = { frame: number; durationFrames: number; text: string };

export type EpisodePlan = {
  durationInFrames: number;
  introFrames: number;
  endCardStart: number;
  endCardFrames: number;
  video: string;
  scenes: ScenePlan[];
  zooms: ZoomSegment[];
  callouts: CalloutPlan[];
  redactions: Redaction[];
};
