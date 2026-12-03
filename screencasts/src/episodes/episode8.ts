import type { EpisodeDef } from '../types';

/**
 * Episode 8 "MCP servers". Scene ids match the voiceover files
 * (public/episode8/audio/<id>.mp3); marks come from record/episode8.mjs.
 * The waits while a person pastes the workspace token (scene 1) and Nova's
 * own token (scene 3b) are cut out, and the bot's work runs as a time-lapse
 * between fixed-rate clicks and typing.
 */
export const episode8: EpisodeDef = {
  id: 'episode8',
  number: 8,
  windowTitle: '127.0.0.1:8000',
  introSec: 6.6,
  intro: {
    title: 'MCP servers',
    labels: { nova: 'Nova · lead', rex: 'Rex · QA' },
    channel: '#speichenwerk',
    lines: [
      { who: 'nova', atSec: 2.6, text: 'Merge it via MCP?' },
      { who: 'rex', atSec: 3.7, text: 'One command, one approval.' },
      { who: 'nova', atSec: 4.8, text: 'Fair enough.' },
    ],
  },
  endCard: {
    sec: 6.5,
    url: 'botbox.dunkel.tech',
    lines: [
      { who: 'nova', atSec: 1.5, text: 'Merged, with approval.' },
      { who: 'rex', atSec: 2.5, text: 'And it is in the log.' },
    ],
  },
  music: { intro: 'episode1/music/intro.mp3', outro: 'episode1/music/outro.mp3', volume: 0.5 },
  scenes: [
    { id: 's0', clips: [{ from: 'plan_start', to: 'plan_end' }] },
    {
      id: 's1',
      clips: [
        { from: 'reg_start', to: 'secret_paste' },
        { from: 'secret_pasted', to: 'reg_end' },
      ],
    },
    { id: 's2', clips: [{ from: 'sync_start', to: 'sync_end' }] },
    { id: 's3', clips: [{ from: 'policy_start', to: 'policy_end' }] },
    {
      id: 's3b',
      clips: [
        { from: 'token_start', to: 'token_paste' },
        { from: 'token_pasted', to: 'token_end' },
      ],
    },
    {
      id: 's4',
      clips: [
        { from: 'task_start', to: 'task_sent', toOffsetMs: 600, rate: 2 },
        { from: 'task_sent', to: 'card_seen', fromOffsetMs: 600 },
        { from: 'card_seen', to: 'task_end', rate: 1 },
      ],
    },
    {
      id: 's5',
      clips: [
        { from: 'approve_start', to: 'approve_clicked', rate: 1 },
        { from: 'approve_clicked', to: 'work_end' },
        { from: 'work_end', to: 'approve_end', rate: 1 },
      ],
    },
    { id: 's6', clips: [{ from: 'log_start', to: 'log_end' }] },
    { id: 's7', clips: [], outro: true },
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
      { status: 'done', slug: 'approvals', title: 'Approvals and questions from bots' },
      { status: 'done', slug: 'mcp-servers', title: 'MCP servers and command approvals' },
      { status: 'next', slug: 'budgets', title: 'Keep costs under control' },
    ],
  },
};
