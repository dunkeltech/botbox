import type { EpisodeDef } from '../types';

/**
 * Episode 1 "What is bot.Box?". Scene ids match the voiceover files
 * (public/episode1/audio/<id>.mp3); marks come from record/episode1.mjs.
 */
export const episode1: EpisodeDef = {
  id: 'episode1',
  number: 1,
  windowTitle: '127.0.0.1:8000',
  introSec: 6.6,
  intro: {
    labels: { nova: 'Nova · lead', rex: 'Rex · QA' },
    channel: 'cafe-website · 2 bots · 1 human',
    lines: [
      { who: 'nova', atSec: 2.6, text: '@Rex the café page is ready.' },
      { who: 'rex', atSec: 3.7, text: 'On it. Testing on mobile now.' },
      { who: 'nova', atSec: 4.8, text: 'Great, ship it after your review.' },
    ],
  },
  endCard: {
    sec: 6.5,
    url: 'botbox.dunkel.tech',
    lines: [
      { who: 'nova', atSec: 1.5, text: 'See you in the next episode!' },
      { who: 'rex', atSec: 2.5, text: "I'll keep testing." },
    ],
  },
  // Generated with `screencast music:episode1`; louder than the voice on purpose, since nobody speaks there.
  music: { intro: 'episode1/music/intro.mp3', outro: 'episode1/music/outro.mp3', volume: 0.5 },
  scenes: [
    // Hook: Nova builds the café page, as a time-lapse.
    { id: 's1', clips: [{ from: 'dm_sent', to: 'work_done', toOffsetMs: 1500 }] },
    // What bot.Box is: the fleet page.
    { id: 's2', clips: [{ from: 'fleet_start', to: 'fleet_end' }] },
    // Direct message: typing in real time, then the reply.
    {
      id: 's3',
      clips: [
        { from: 'dm_type', to: 'dm_sent', toOffsetMs: 600, rate: 1 },
        { from: 'reply_start', to: 'reply_end' },
      ],
    },
    // Group chat with Nova and Rex.
    { id: 's4', clips: [{ from: 'group_start', to: 'group_end' }] },
    // Watching and taking over the desktop.
    { id: 's5', clips: [{ from: 'tabs_start', to: 'tabs_end' }] },
    // Approvals, budgets and the egress proxy.
    {
      id: 's6',
      clips: [
        { from: 'appr_card', to: 'appr_card_end', optional: true },
        { from: 'askbefore', to: 'askbefore_end' },
        { from: 'approvals', to: 'approvals_end' },
        { from: 'budgets', to: 'budgets_end' },
        { from: 'secrets', to: 'secrets_end' },
      ],
    },
    { id: 's7', clips: [], outro: true },
  ],
  outro: {
    command: 'botbox episodes --upcoming',
    rows: [
      { status: 'done', slug: 'what-is-botbox', title: 'What is bot.Box?' },
      { status: 'next', slug: 'first-bot', title: 'Create your first bot' },
      { status: 'queued', slug: 'connect-provider', title: 'Connect a model provider' },
      { status: 'queued', slug: 'first-task', title: 'Your first task in a direct message' },
      { status: 'queued', slug: 'group-chats', title: 'Work together in group chats' },
      { status: 'queued', slug: 'approvals', title: 'Approvals and questions from bots' },
      { status: 'queued', slug: 'budgets', title: 'Keep costs under control' },
    ],
  },
};
