import type { EpisodeDef } from '../types';

/**
 * Episode 7 "Approvals". Scene ids match the voiceover files
 * (public/episode7/audio/<id>.mp3); marks come from record/episode7.mjs.
 * Typing and clicks keep a readable fixed rate; the bots' work in between
 * runs as a time-lapse.
 */
export const episode7: EpisodeDef = {
  id: 'episode7',
  number: 7,
  windowTitle: '127.0.0.1:8000',
  introSec: 6.6,
  intro: {
    title: 'Approvals',
    labels: { nova: 'Nova · lead', rex: 'Rex · QA' },
    channel: '#speichenwerk',
    lines: [
      { who: 'nova', atSec: 2.6, text: 'Can I push to main?' },
      { who: 'rex', atSec: 3.7, text: 'Ask a human first.' },
      { who: 'nova', atSec: 4.8, text: 'Branch and PR it is.' },
    ],
  },
  endCard: {
    sec: 6.5,
    url: 'botbox.dunkel.tech',
    lines: [
      { who: 'nova', atSec: 1.5, text: 'Approved, thanks!' },
      { who: 'rex', atSec: 2.5, text: 'Denied is fine too.' },
    ],
  },
  music: { intro: 'episode1/music/intro.mp3', outro: 'episode1/music/outro.mp3', volume: 0.5 },
  scenes: [
    { id: 's0', clips: [{ from: 'plan_start', to: 'plan_end' }] },
    { id: 's1', clips: [{ from: 'rules_start', to: 'rules_end' }] },
    {
      id: 's2',
      clips: [
        { from: 'trigger_start', to: 'trigger_sent', toOffsetMs: 600, rate: 2 },
        { from: 'trigger_sent', to: 'card_seen', fromOffsetMs: 600 },
        { from: 'card_seen', to: 'trigger_end', rate: 1 },
      ],
    },
    { id: 's3', clips: [{ from: 'inbox_start', to: 'inbox_end' }] },
    {
      id: 's4',
      clips: [
        { from: 'approve_start', to: 'work_start', rate: 1.6 },
        { from: 'work_start', to: 'work_end' },
        { from: 'work_end', to: 'approve_end', rate: 1 },
      ],
    },
    {
      id: 's5',
      clips: [
        { from: 'deny_start', to: 'deny_sent', toOffsetMs: 600, rate: 2 },
        { from: 'deny_sent', to: 'push_seen', fromOffsetMs: 600 },
        { from: 'push_seen', to: 'deny_done', rate: 1.3 },
      ],
    },
    {
      id: 's5b',
      clips: [
        { from: 'deny_done', to: 'redirect_sent', toOffsetMs: 600, rate: 2 },
        { from: 'redirect_sent', to: 'pr_seen', fromOffsetMs: 600 },
        { from: 'pr_seen', to: 'deny_end', rate: 1 },
      ],
    },
    { id: 's6', clips: [{ from: 'dm_start', to: 'dm_end' }] },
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
      { status: 'next', slug: 'mcp-servers', title: 'MCP servers and command approvals' },
      { status: 'queued', slug: 'budgets', title: 'Keep costs under control' },
    ],
  },
};
