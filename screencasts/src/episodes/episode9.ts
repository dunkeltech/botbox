import type { EpisodeDef } from '../types';

/**
 * Episode 9 "Budgets", the last episode of the series. Scene ids match the
 * voiceover files (public/episode9/audio/<id>.mp3); marks come from
 * record/episode9.mjs. Nova's work before and after the budget stop runs as
 * a time-lapse between fixed-rate typing and the moments that matter.
 */
export const episode9: EpisodeDef = {
  id: 'episode9',
  number: 9,
  windowTitle: '127.0.0.1:8000',
  introSec: 6.6,
  intro: {
    title: 'Budgets',
    labels: { nova: 'Nova · lead', rex: 'Rex · QA' },
    channel: '#speichenwerk',
    lines: [
      { who: 'nova', atSec: 2.6, text: 'How much can I spend?' },
      { who: 'rex', atSec: 3.7, text: 'Fifteen cents today.' },
      { who: 'nova', atSec: 4.8, text: 'Then I ask for more.' },
    ],
  },
  endCard: {
    sec: 6.5,
    url: 'botbox.dunkel.tech',
    lines: [
      { who: 'nova', atSec: 1.5, text: 'Thanks for watching!' },
      { who: 'rex', atSec: 2.5, text: 'See you on GitHub.' },
    ],
  },
  music: { intro: 'episode1/music/intro.mp3', outro: 'episode1/music/outro.mp3', volume: 0.5 },
  scenes: [
    { id: 's0', clips: [{ from: 'plan_start', to: 'plan_end' }] },
    { id: 's1', clips: [{ from: 'ws_start', to: 'ws_end' }] },
    { id: 's2', clips: [{ from: 'bot_start', to: 'bot_end' }] },
    {
      id: 's3',
      clips: [
        { from: 'task_start', to: 'task_sent', toOffsetMs: 600, rate: 2 },
        { from: 'task_sent', to: 'stop_seen', fromOffsetMs: 600 },
        { from: 'stop_seen', to: 'task_end', rate: 1 },
      ],
    },
    { id: 's4', clips: [{ from: 'inbox_start', to: 'inbox_end' }] },
    { id: 's5', clips: [{ from: 'raise_start', to: 'raise_end' }] },
    {
      id: 's6',
      clips: [
        { from: 'cont_start', to: 'cont_sent', toOffsetMs: 600, rate: 2 },
        { from: 'cont_sent', to: 'cont_done', fromOffsetMs: 600 },
        { from: 'cont_done', to: 'cont_end', rate: 1 },
      ],
    },
    { id: 's7', clips: [], outro: true },
  ],
  outro: {
    command: 'botbox episodes --all',
    heading: 'Series complete',
    rows: [
      { status: 'done', slug: 'what-is-botbox', title: 'What is bot.Box?' },
      { status: 'done', slug: 'first-bot', title: 'Create your first bot' },
      { status: 'done', slug: 'connect-provider', title: 'Connect a model provider' },
      { status: 'done', slug: 'first-task', title: 'Your first task in a direct message' },
      { status: 'done', slug: 'connect-gitea', title: 'Connect Gitea' },
      { status: 'done', slug: 'team-work', title: 'Team work in a group chat' },
      { status: 'done', slug: 'approvals', title: 'Approvals and questions from bots' },
      { status: 'done', slug: 'mcp-servers', title: 'MCP servers and command approvals' },
      { status: 'done', slug: 'budgets', title: 'Keep costs under control' },
    ],
  },
};
