// Generates intro and outro music with the ElevenLabs Music API.
// Usage inside devenv: screencast music:episode1
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const episode = process.argv[2];
if (!episode) throw new Error('usage: node tts/music.mjs <episode> [trackId]');
const only = process.argv[3];

function apiKey() {
  if (process.env.ELEVENLABS_API_KEY) return process.env.ELEVENLABS_API_KEY;
  const env = path.join(root, '..', '.env');
  const m = fs.existsSync(env) && fs.readFileSync(env, 'utf8').match(/^ELEVENLABS_API_KEY="?([^"\n]+)"?/m);
  if (!m) throw new Error('ELEVENLABS_API_KEY is not set');
  return m[1];
}

const cfg = JSON.parse(fs.readFileSync(path.join(root, 'episodes', episode, 'music.json'), 'utf8'));
const outDir = path.join(root, 'public', episode, 'music');
fs.mkdirSync(outDir, { recursive: true });
const key = apiKey();

for (const track of cfg.tracks) {
  if (only && track.id !== only) continue;
  const res = await fetch('https://api.elevenlabs.io/v1/music?output_format=mp3_44100_128', {
    method: 'POST',
    headers: { 'xi-api-key': key, 'content-type': 'application/json', accept: 'audio/mpeg' },
    body: JSON.stringify({ prompt: track.prompt, music_length_ms: track.lengthMs }),
  });
  // Never print the request: it carries the key in a header.
  if (!res.ok) throw new Error(`${track.id}: ElevenLabs returned ${res.status}: ${(await res.text()).slice(0, 300)}`);
  fs.writeFileSync(path.join(outDir, `${track.id}.mp3`), Buffer.from(await res.arrayBuffer()));
  console.log(track.id, 'ok');
}
