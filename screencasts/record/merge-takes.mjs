// Appends a second take to an episode recording, so a failed end of a long
// recording can be redone without resetting the demo workspace.
// Usage inside devenv: node record/merge-takes.mjs <episode> <take dir> <last mark of take 1>
//
// Take 1 keeps its events up to the given mark; take 2 follows right after the
// end of the take 1 video. The originals stay as recording-take1.webm and
// events-take1.json, so the merge can run again.
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const [episode, takeName, lastMark] = process.argv.slice(2);
if (!episode || !takeName || !lastMark) throw new Error('usage: merge-takes.mjs <episode> <take dir> <last mark of take 1>');

const root = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const dir = path.join(root, 'public', episode);
const take2 = path.join(dir, takeName);
const video1 = path.join(dir, 'recording-take1.webm');
const events1 = path.join(dir, 'events-take1.json');
if (!fs.existsSync(video1)) {
  fs.renameSync(path.join(dir, 'recording.webm'), video1);
  fs.renameSync(path.join(dir, 'events.json'), events1);
}

const remotion = (args) => execFileSync('npx', ['remotion', ...args], { cwd: root, encoding: 'utf8' });
const durationMs = (file) =>
  Math.round(parseFloat(remotion(['ffprobe', '-v', 'error', '-show_entries', 'format=duration', '-of', 'csv=p=0', file])) * 1000);

const first = JSON.parse(fs.readFileSync(events1, 'utf8'));
const second = JSON.parse(fs.readFileSync(path.join(take2, 'events.json'), 'utf8'));
const cut = first.events.find((e) => e.type === 'mark' && e.name === lastMark);
if (!cut) throw new Error(`take 1 has no mark ${lastMark}`);

// Playwright writes WebM with gaps in its timestamps; re-encoding both takes
// gives one clean timeline whose length matches the event times.
const list = path.join(dir, '.takes.txt');
fs.writeFileSync(list, [video1, path.join(take2, 'recording.webm')].map((f) => `file '${f}'`).join('\n'));
const out = path.join(dir, 'recording.webm');
remotion(['ffmpeg', '-hide_banner', '-loglevel', 'error', '-y', '-f', 'concat', '-safe', '0', '-i', list,
  '-c:v', 'libvpx', '-crf', '8', '-b:v', '12M', '-deadline', 'good', '-cpu-used', '4', '-an', out]);
fs.rmSync(list);

const offset = durationMs(video1);
const events = [
  ...first.events.filter((e) => e.t <= cut.t),
  ...second.events.map((e) => ({ ...e, t: e.t + offset })),
];
fs.writeFileSync(path.join(dir, 'events.json'), JSON.stringify({ ...first, video: 'recording.webm', events }, null, 1));
console.log(`merged ${takeName} at ${offset} ms: ${events.length} events, ${durationMs(out)} ms of video`);
