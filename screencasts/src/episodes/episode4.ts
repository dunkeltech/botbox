import type { EpisodeDef } from '../types';

/**
 * Episode 4 "Your first task in a direct message". Scene ids match the
 * voiceover files (public/episode4/audio/<id>.mp3); marks come from
 * record/episode4.mjs. The waits for Nova's turns are cut or sped up.
 */
export const episode4: EpisodeDef = {
  id: 'episode4',
  number: 4,
  windowTitle: '127.0.0.1:8000',
  introSec: 6.6,
  intro: {
    title: 'Your first task',
    labels: { nova: 'Nova · frontend', rex: 'Rex · QA' },
    channel: 'dm · you + nova',
    lines: [
      { who: 'rex', atSec: 2.6, text: '@Nova got a task?' },
      { who: 'nova', atSec: 3.7, text: 'A website for a bike shop!' },
      { who: 'rex', atSec: 4.8, text: 'Ask before you guess.' },
    ],
  },
  endCard: {
    sec: 6.5,
    url: 'botbox.dunkel.tech',
    lines: [
      { who: 'nova', atSec: 1.5, text: 'Speichenwerk is online!' },
      { who: 'rex', atSec: 2.5, text: "Next time, I'm testing it." },
    ],
  },
  music: { intro: 'episode1/music/intro.mp3', outro: 'episode1/music/outro.mp3', volume: 0.5 },
  scenes: [
    { id: 's1', clips: [{ from: 'task_start', to: 'task_sent', toOffsetMs: 800 }] },
    { id: 's2', clips: [{ from: 'question_start', to: 'question_end' }] },
    { id: 's3', clips: [{ from: 'answer_start', to: 'build_start', toOffsetMs: 800 }] },
    // A time-lapse of the whole build turn.
    { id: 's4', clips: [{ from: 'build_start', to: 'build_end' }] },
    { id: 's5', clips: [{ from: 'tools_start', to: 'tools_end' }] },
    { id: 's6', clips: [{ from: 'result_start', to: 'result_end' }] },
    { id: 's7', clips: [{ from: 'change_start', to: 'change_end' }] },
    // The stop and the new message; the continued turn is cut.
    { id: 's8', clips: [{ from: 'stop_start', to: 'stop_sent', toOffsetMs: 1500 }] },
    { id: 's9', clips: [{ from: 'final_start', to: 'final_end' }] },
    { id: 's10', clips: [], outro: true },
  ],
  outro: {
    command: 'botbox episodes --upcoming',
    rows: [
      { status: 'done', slug: 'what-is-botbox', title: 'What is bot.Box?' },
      { status: 'done', slug: 'first-bot', title: 'Create your first bot' },
      { status: 'done', slug: 'connect-provider', title: 'Connect a model provider' },
      { status: 'done', slug: 'first-task', title: 'Your first task in a direct message' },
      { status: 'next', slug: 'group-chats', title: 'Work together in group chats' },
      { status: 'queued', slug: 'approvals', title: 'Approvals and questions from bots' },
      { status: 'queued', slug: 'budgets', title: 'Keep costs under control' },
    ],
  },
};
