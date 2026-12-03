import type { EpisodeDef } from '../types';

/**
 * Episode 6 "Team work in a group chat". Scene ids match the voiceover files
 * (public/episode6/audio/<id>.mp3); marks come from record/episode6.mjs.
 * The bots' work in scene 6 runs as a time-lapse; the wait for the merge is cut.
 */
export const episode6: EpisodeDef = {
  id: 'episode6',
  number: 6,
  windowTitle: '127.0.0.1:8000',
  introSec: 6.6,
  intro: {
    title: 'Team work in a group chat',
    labels: { nova: 'Nova · lead', rex: 'Rex · QA' },
    channel: '#speichenwerk',
    lines: [
      { who: 'rex', atSec: 2.6, text: '@Nova I found a broken link.' },
      { who: 'nova', atSec: 3.7, text: 'Pull request is open.' },
      { who: 'rex', atSec: 4.8, text: 'Now Jan decides.' },
    ],
  },
  endCard: {
    sec: 6.5,
    url: 'botbox.dunkel.tech',
    lines: [
      { who: 'nova', atSec: 1.5, text: 'Merged!' },
      { who: 'rex', atSec: 2.5, text: 'All links work now.' },
    ],
  },
  music: { intro: 'episode1/music/intro.mp3', outro: 'episode1/music/outro.mp3', volume: 0.5 },
  scenes: [
    { id: 's0', clips: [{ from: 'plan_start', to: 'plan_end' }] },
    { id: 's1', clips: [{ from: 'team_start', to: 'team_end' }] },
    { id: 's2', clips: [{ from: 'create_start', to: 'create_end' }] },
    { id: 's3', clips: [{ from: 'rules_start', to: 'rules_end' }] },
    { id: 's4', clips: [{ from: 'roles_start', to: 'roles_end' }] },
    { id: 's5', clips: [{ from: 'task_start', to: 'task_sent', toOffsetMs: 800 }] },
    // A time-lapse of the bots' work, then a calm look at the hand-over.
    { id: 's6', clips: [{ from: 'work_start', to: 'work_end' }, { from: 'work_end', to: 'handoff_end' }] },
    { id: 's7', clips: [{ from: 'gitea_start', to: 'gitea_end' }] },
    { id: 's8', clips: [{ from: 'merge_start', to: 'merge_sent', toOffsetMs: 800 }, { from: 'merge_done', to: 'merge_end' }] },
    { id: 's9', clips: [], outro: true },
  ],
  outro: {
    command: 'botbox episodes --upcoming',
    rows: [
      { status: 'done', slug: 'what-is-botbox', title: 'What is bot.Box?' },
      { status: 'done', slug: 'first-bot', title: 'Create your first bot' },
      { status: 'done', slug: 'connect-provider', title: 'Connect a model provider' },
      { status: 'done', slug: 'first-task', title: 'Your first task in a direct message' },
      { status: 'done', slug: 'connect-gitea', title: 'Connect Gitea' },
      { status: 'done', slug: 'team-work', title: 'Team work in a group chat' },
      { status: 'next', slug: 'approvals', title: 'Approvals and questions from bots' },
      { status: 'queued', slug: 'budgets', title: 'Keep costs under control' },
    ],
  },
};
