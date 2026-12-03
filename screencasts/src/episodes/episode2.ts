import type { EpisodeDef } from '../types';

/**
 * Episode 2 "Create your first bot". Scene ids match the voiceover files
 * (public/episode2/audio/<id>.mp3); marks come from record/episode2.mjs.
 */
export const episode2: EpisodeDef = {
  id: 'episode2',
  number: 2,
  windowTitle: '127.0.0.1:8000',
  introSec: 6.6,
  intro: {
    title: 'Create your first bot',
    labels: { nova: 'Nova · new', rex: 'Rex · QA' },
    channel: 'welcome · 1 new bot',
    lines: [
      { who: 'rex', atSec: 2.6, text: '@Nova welcome to the team!' },
      { who: 'nova', atSec: 3.7, text: 'Thanks! I just got my own computer.' },
      { who: 'rex', atSec: 4.8, text: "Nice. Let's build something." },
    ],
  },
  endCard: {
    sec: 6.5,
    url: 'botbox.dunkel.tech',
    lines: [
      { who: 'nova', atSec: 1.5, text: 'Next up: my language model!' },
      { who: 'rex', atSec: 2.5, text: 'See you in episode 3.' },
    ],
  },
  // The series shares one pair of tracks.
  music: { intro: 'episode1/music/intro.mp3', outro: 'episode1/music/outro.mp3', volume: 0.5 },
  scenes: [
    // The empty fleet.
    { id: 's1', clips: [{ from: 'fleet_start', to: 'fleet_end' }] },
    { id: 's2', clips: [{ from: 'identity_start', to: 'identity_end' }] },
    { id: 's3', clips: [{ from: 'role_start', to: 'role_end' }] },
    { id: 's4', clips: [{ from: 'brain_start', to: 'brain_end' }] },
    { id: 's5', clips: [{ from: 'computer_start', to: 'computer_end' }] },
    { id: 's6', clips: [{ from: 'create_start', to: 'create_end' }] },
    // Start the sandbox; the wait for Docker is cut out.
    {
      id: 's7',
      clips: [
        { from: 'start_click', to: 'start_wait', rate: 1 },
        { from: 'desktop_ready', to: 'desktop_end' },
      ],
    },
    // Take control and try a website: the egress proxy blocks the new host.
    { id: 's8', clips: [{ from: 'control_start', to: 'browse_end' }] },
    // Terminal and files, then hand back.
    { id: 's9', clips: [{ from: 'tools_start', to: 'tools_end' }] },
    // Preview of the egress episode: allow the host, reload. The proxy's reload wait is cut.
    {
      id: 's10',
      clips: [
        { from: 'allow_start', to: 'allow_end' },
        { from: 'reload_start', to: 'reload_end' },
      ],
    },
    { id: 's11', clips: [{ from: 'handback_start', to: 'handback_end' }] },
    { id: 's12', clips: [], outro: true },
  ],
  outro: {
    command: 'botbox episodes --upcoming',
    rows: [
      { status: 'done', slug: 'what-is-botbox', title: 'What is bot.Box?' },
      { status: 'done', slug: 'first-bot', title: 'Create your first bot' },
      { status: 'next', slug: 'connect-provider', title: 'Connect a model provider' },
      { status: 'queued', slug: 'first-task', title: 'Your first task in a direct message' },
      { status: 'queued', slug: 'group-chats', title: 'Work together in group chats' },
      { status: 'queued', slug: 'approvals', title: 'Approvals and questions from bots' },
      { status: 'queued', slug: 'budgets', title: 'Keep costs under control' },
    ],
  },
};
