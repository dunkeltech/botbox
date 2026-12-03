import type { EpisodeDef } from '../types';

/**
 * Episode 3 "Connect a model provider". Scene ids match the voiceover files
 * (public/episode3/audio/<id>.mp3); marks come from record/episode3.mjs.
 */
export const episode3: EpisodeDef = {
  id: 'episode3',
  number: 3,
  windowTitle: '127.0.0.1:8000',
  introSec: 6.6,
  intro: {
    title: 'Connect a model provider',
    labels: { nova: 'Nova · frontend', rex: 'Rex · QA' },
    channel: 'nova · no model yet',
    lines: [
      { who: 'rex', atSec: 2.6, text: '@Nova say hi!' },
      { who: 'nova', atSec: 3.7, text: "I can't think yet…" },
      { who: 'rex', atSec: 4.8, text: "Let's get you a brain." },
    ],
  },
  endCard: {
    sec: 6.5,
    url: 'botbox.dunkel.tech',
    lines: [
      { who: 'nova', atSec: 1.5, text: 'Thanks for the brain!' },
      { who: 'rex', atSec: 2.5, text: "Now let's get to work." },
    ],
  },
  music: { intro: 'episode1/music/intro.mp3', outro: 'episode1/music/outro.mp3', volume: 0.5 },
  scenes: [
    // Nova cannot answer: no provider credential yet.
    { id: 's1', clips: [{ from: 'problem_start', to: 'problem_end' }] },
    { id: 's2', clips: [{ from: 'how_start', to: 'how_end' }] },
    // The token is made on the viewer's machine. The terminal is an animation
    // with a masked token, never a recording of a real one.
    {
      id: 's3',
      clips: [{ from: 'cmd_start', to: 'cmd_end' }],
      terminal: {
        fromSec: 4.2,
        title: 'Your machine · Terminal',
        lines: [
          { kind: 'cmd', text: 'claude setup-token', atSec: 0.5 },
          { kind: 'out', text: 'Opening the browser to sign in with your Claude account…', atSec: 1.9 },
          { kind: 'ok', text: '✓ Long-lived token created', atSec: 3.6 },
          { kind: 'secret', text: 'sk-ant-oat01-••••••••••••••••••••••••', atSec: 4.2 },
        ],
      },
    },
    // Save the token. The wait while it is pasted is cut.
    {
      id: 's4',
      clips: [
        { from: 'save_start', to: 'paste_wait' },
        { from: 'paste_done', to: 'save_end' },
      ],
    },
    { id: 's5', clips: [{ from: 'table_start', to: 'table_end' }] },
    { id: 's6', clips: [{ from: 'net_start', to: 'net_end' }] },
    // Nova answers; most of the model's thinking time is cut.
    {
      id: 's7',
      clips: [
        { from: 'test_start', to: 'test_sent', rate: 1 },
        { from: 'test_sent', to: 'test_sent', toOffsetMs: 3000 },
        { from: 'test_answer', to: 'test_end' },
      ],
    },
    // A subscription is used outside the sandbox, so its usage shows as tokens in the budget.
    { id: 's8', clips: [{ from: 'uses_start', to: 'uses_end' }] },
    { id: 's9', clips: [], outro: true },
  ],
  outro: {
    command: 'botbox episodes --upcoming',
    rows: [
      { status: 'done', slug: 'what-is-botbox', title: 'What is bot.Box?' },
      { status: 'done', slug: 'first-bot', title: 'Create your first bot' },
      { status: 'done', slug: 'connect-provider', title: 'Connect a model provider' },
      { status: 'next', slug: 'first-task', title: 'Your first task in a direct message' },
      { status: 'queued', slug: 'group-chats', title: 'Work together in group chats' },
      { status: 'queued', slug: 'approvals', title: 'Approvals and questions from bots' },
      { status: 'queued', slug: 'budgets', title: 'Keep costs under control' },
    ],
  },
};
