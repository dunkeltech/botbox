// Generates the voiceover with ElevenLabs: one MP3 per scene.
// Usage inside devenv: screencast tts:episode1
// The key comes from ELEVENLABS_API_KEY or the repository's git-ignored .env.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.join(path.dirname(fileURLToPath(import.meta.url)), '..');
const episode = process.argv[2];
if (!episode) throw new Error('usage: node tts/generate.mjs <episode> [sceneId]');
const only = process.argv[3];

function apiKey() {
  if (process.env.ELEVENLABS_API_KEY) return process.env.ELEVENLABS_API_KEY;
  const env = path.join(root, '..', '.env');
  const m = fs.existsSync(env) && fs.readFileSync(env, 'utf8').match(/^ELEVENLABS_API_KEY="?([^"\n]+)"?/m);
  if (!m) throw new Error('ELEVENLABS_API_KEY is not set');
  return m[1];
}

const cfg = JSON.parse(fs.readFileSync(path.join(root, 'episodes', episode, 'voiceover.json'), 'utf8'));
const outDir = path.join(root, 'public', episode, 'audio');
fs.mkdirSync(outDir, { recursive: true });
const key = apiKey();

for (const [i, scene] of cfg.scenes.entries()) {
  if (only && scene.id !== only) continue;
  const res = await fetch(`https://api.elevenlabs.io/v1/text-to-speech/${cfg.voiceId}?output_format=mp3_44100_128`, {
    method: 'POST',
    headers: { 'xi-api-key': key, 'content-type': 'application/json', accept: 'audio/mpeg' },
    body: JSON.stringify({
      text: scene.text,
      model_id: cfg.model,
      // Neighbouring texts keep the intonation consistent across scene cuts.
      previous_text: cfg.scenes[i - 1]?.text,
      next_text: cfg.scenes[i + 1]?.text,
      voice_settings: { stability: 0.5, similarity_boost: 0.85, style: 0.1, use_speaker_boost: true },
    }),
  });
  // Never print the request: it carries the key in a header.
  if (!res.ok) throw new Error(`${scene.id}: ElevenLabs returned ${res.status}: ${(await res.text()).slice(0, 200)}`);
  fs.writeFileSync(path.join(outDir, `${scene.id}.mp3`), Buffer.from(await res.arrayBuffer()));
  console.log(scene.id, 'ok');
}
