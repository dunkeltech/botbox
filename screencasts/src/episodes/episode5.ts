import type { EpisodeDef } from '../types';

/**
 * Episode 5 "Connect Gitea". Scene ids match the voiceover files
 * (public/episode5/audio/<id>.mp3); marks come from record/episode5.mjs.
 * The waits for Nova's turn and for the pasted tokens are cut.
 */
export const episode5: EpisodeDef = {
  id: 'episode5',
  number: 5,
  windowTitle: '127.0.0.1:8000',
  introSec: 6.6,
  intro: {
    title: 'Connect Gitea',
    labels: { nova: 'Nova · frontend', rex: 'Rex · QA' },
    channel: 'dm · you + nova',
    lines: [
      { who: 'rex', atSec: 2.6, text: '@Nova where is the code?' },
      { who: 'nova', atSec: 3.7, text: 'Only on my computer.' },
      { who: 'rex', atSec: 4.8, text: 'Time for a Git server.' },
    ],
  },
  endCard: {
    sec: 6.5,
    url: 'botbox.dunkel.tech',
    lines: [
      { who: 'nova', atSec: 1.5, text: 'Pushed to Gitea!' },
      { who: 'rex', atSec: 2.5, text: 'Then I can clone it.' },
    ],
  },
  music: { intro: 'episode1/music/intro.mp3', outro: 'episode1/music/outro.mp3', volume: 0.5 },
  scenes: [
    { id: 's0', clips: [{ from: 'plan_start', to: 'plan_end' }] },
    { id: 's1', clips: [{ from: 'why_start', to: 'why_end' }] },
    { id: 's2', clips: [{ from: 'reg_start', to: 'reg_end' }] },
    { id: 's3', clips: [{ from: 'assign_start', to: 'assign_end' }] },
    { id: 's4', clips: [{ from: 'task_start', to: 'task_sent', toOffsetMs: 800 }] },
    { id: 's5', clips: [{ from: 'secret1_start', to: 'secret1_end' }] },
    { id: 's6', clips: [{ from: 'secret2_start', to: 'secret2_end' }] },
    { id: 's7', clips: [{ from: 'push_start', to: 'push_end' }] },
    { id: 's8', clips: [{ from: 'gitea_start', to: 'gitea_end' }] },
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
      { status: 'next', slug: 'team-work', title: 'Team work in a group chat' },
      { status: 'queued', slug: 'approvals', title: 'Approvals and questions from bots' },
      { status: 'queued', slug: 'budgets', title: 'Keep costs under control' },
    ],
  },
};
