import React from 'react';
import { CalculateMetadataFunction, Composition, staticFile } from 'remotion';
import { getAudioDurationInSeconds } from '@remotion/media-utils';
import { Episode, type EpisodeProps } from './Episode';
import { Thumbnail } from './Thumbnail';
import { episode1 } from './episodes/episode1';
import { episode2 } from './episodes/episode2';
import { episode3 } from './episodes/episode3';
import { episode4 } from './episodes/episode4';
import { episode5 } from './episodes/episode5';
import { episode6 } from './episodes/episode6';
import { episode7 } from './episodes/episode7';
import { episode8 } from './episodes/episode8';
import { episode9 } from './episodes/episode9';
import { buildPlan } from './plan';
import type { EventsFile } from './types';

const FPS = 60;

/** Reads events.json and the voiceover lengths, then plans every frame of the episode. */
const calculateMetadata: CalculateMetadataFunction<EpisodeProps> = async ({ props }) => {
  const { def } = props;
  const file: EventsFile = await fetch(staticFile(`${def.id}/events.json`)).then((r) => r.json());
  const audioSec: Record<string, number> = {};
  for (const s of def.scenes) {
    audioSec[s.id] = await getAudioDurationInSeconds(staticFile(`${def.id}/audio/${s.id}.mp3`));
  }
  const plan = buildPlan(def, file, audioSec, FPS);
  return { durationInFrames: plan.durationInFrames, props: { ...props, plan } };
};

const EPISODES = [
  { id: 'Episode1', def: episode1 },
  { id: 'Episode2', def: episode2 },
  { id: 'Episode3', def: episode3 },
  { id: 'Episode4', def: episode4 },
  { id: 'Episode5', def: episode5 },
  { id: 'Episode6', def: episode6 },
  { id: 'Episode7', def: episode7 },
  { id: 'Episode8', def: episode8 },
  { id: 'Episode9', def: episode9 },
];

export const RemotionRoot: React.FC = () => (
  <>
    {EPISODES.map(({ id, def }) => (
      <Composition
        key={id}
        id={id}
        component={Episode}
        width={1920}
        height={1080}
        fps={FPS}
        durationInFrames={FPS}
        defaultProps={{ def, plan: null }}
        calculateMetadata={calculateMetadata}
      />
    ))}
    {/* Render the last frame: the logo and wordmark animate in. */}
    <Composition
      id="Thumbnail1"
      component={Thumbnail}
      width={1920}
      height={1080}
      fps={FPS}
      durationInFrames={2 * FPS}
      defaultProps={{
        episode: 1,
        lines: ['AI agents', 'with their', 'own computer'],
        accent: 'own computer',
        desktop: 'episode1/thumb-desktop.png',
        bubble: 'Done! The page is ready.',
        windowTitle: 'nova@sandbox · desktop',
      }}
    />
    <Composition
      id="Thumbnail2"
      component={Thumbnail}
      width={1920}
      height={1080}
      fps={FPS}
      durationInFrames={2 * FPS}
      defaultProps={{
        episode: 2,
        lines: ['Your first', 'AI agent', 'in 3 minutes'],
        accent: 'AI agent',
        desktop: 'episode2/thumb-builder.png',
        bubble: 'Hi! I just got my own computer.',
        windowTitle: 'bot.Box · Build a bot',
        fontSize: 112,
      }}
    />
    <Composition
      id="Thumbnail3"
      component={Thumbnail}
      width={1920}
      height={1080}
      fps={FPS}
      durationInFrames={2 * FPS}
      defaultProps={{
        episode: 3,
        lines: ['Give your bot', 'a brain.', 'Keep the key.'],
        accent: 'Keep the key.',
        desktop: 'episode3/thumb-secrets.png',
        bubble: 'I never see your token.',
        windowTitle: 'bot.Box · Secrets & network',
        fontSize: 112,
      }}
    />
    <Composition
      id="Thumbnail4"
      component={Thumbnail}
      width={1920}
      height={1080}
      fps={FPS}
      durationInFrames={2 * FPS}
      defaultProps={{
        episode: 4,
        lines: ['One message.', 'One website.', 'Built by AI.'],
        accent: 'Built by AI.',
        desktop: 'episode4/thumb-site.png',
        bubble: 'Three quick questions first!',
        windowTitle: 'bot.Box · Nova’s computer',
        fontSize: 116,
      }}
    />
    <Composition
      id="Thumbnail5"
      component={Thumbnail}
      width={1920}
      height={1080}
      fps={FPS}
      durationInFrames={2 * FPS}
      defaultProps={{
        episode: 5,
        lines: ['Your AI agent', 'pushes to Git.', 'Never sees', 'the token.'],
        accent: 'the token.',
        desktop: 'episode5/thumb-gitea.png',
        bubble: 'Pushed to Gitea!',
        windowTitle: 'gitea.dunkel.tech · nova/speichenwerk',
        fontSize: 104,
      }}
    />
    <Composition
      id="Thumbnail6"
      component={Thumbnail}
      width={1920}
      height={1080}
      fps={FPS}
      durationInFrames={2 * FPS}
      defaultProps={{
        episode: 6,
        lines: ['Two AI agents.', 'One pull request.', 'You decide.'],
        accent: 'You decide.',
        desktop: 'episode6/thumb-chat.png',
        bubble: '@Jan, PR #3 is ready for review.',
        windowTitle: 'bot.Box · #speichenwerk',
        fontSize: 108,
      }}
    />
    <Composition
      id="Thumbnail7"
      component={Thumbnail}
      width={1920}
      height={1080}
      fps={FPS}
      durationInFrames={2 * FPS}
      defaultProps={{
        episode: 7,
        lines: ['Push to main?', 'Your AI agent', 'asks first.'],
        accent: 'asks first.',
        desktop: 'episode7/thumb-push.png',
        bubble: 'Can I push to main?',
        windowTitle: 'bot.Box · #speichenwerk',
        fontSize: 112,
      }}
    />
    <Composition
      id="Thumbnail8"
      component={Thumbnail}
      width={1920}
      height={1080}
      fps={FPS}
      durationInFrames={2 * FPS}
      defaultProps={{
        episode: 8,
        lines: ['MCP tools:', 'one command,', 'one approval.'],
        accent: 'one approval.',
        desktop: 'episode8/thumb-mcp.png',
        bubble: 'Can I merge PR #4?',
        windowTitle: 'bot.Box · #speichenwerk',
        fontSize: 108,
      }}
    />
    <Composition
      id="Thumbnail9"
      component={Thumbnail}
      width={1920}
      height={1080}
      fps={FPS}
      durationInFrames={2 * FPS}
      defaultProps={{
        episode: 9,
        lines: ['15 cents a day.', 'Your AI agent', 'stops at 100%.'],
        accent: 'stops at 100%.',
        desktop: 'episode9/thumb-budget.png',
        bubble: 'Can I get a higher cap?',
        windowTitle: 'bot.Box · Nova',
        fontSize: 108,
      }}
    />
  </>
);
