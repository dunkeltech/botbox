# Screencasts

Pipeline for the getting-started videos. Playwright records the locally running app, ElevenLabs speaks the voiceover, and Remotion turns both into a framed product video (1920×1080, 60 fps).

## Run

All tools come from devenv. `screencast <npm script>` installs the packages on first use and points Remotion at the Playwright headless shell from devenv.

```bash
devenv up                                    # the app on http://127.0.0.1:8000
BOTBOX_DEMO_EMAIL=… BOTBOX_DEMO_PASSWORD=… screencast record:episode1
screencast tts:episode1                      # voiceover; needs ELEVENLABS_API_KEY or the repo's .env
screencast music:episode1                    # intro and outro music (ElevenLabs Music API)
screencast build:episode1                    # render, then master the loudness to -16 LUFS: out/episode1.mp4
screencast thumbnail:episode1                # YouTube thumbnail, 1280×720: out/episode1-thumbnail.png
screencast studio                            # optional: preview and tweak
```

Every episode has the same steps, with its own number: `record:episode2`, `tts:episode2`, `build:episode2`. Episodes share the music from episode 1. Each recording expects a prepared demo workspace; the header of `record/<episode>.mjs` names it. Episode 2, for example, needs a workspace without bots and a model price.

If only the end of a long recording fails, record it again as a second take instead of resetting the workspace. For episode 2, `BOTBOX_RESUME=tour` records the tour of the existing Nova into `public/episode2/take2`, and `node record/merge-takes.mjs episode2 take2 desktop_end` appends it to the first take.

Recording runs real bot turns against the demo workspace (Nova, Rex). It costs LLM tokens and changes the workspace: it creates the group chat `cafe-website` and leaves files in Nova's home.

## How it fits together

- `record/cursor-overlay.js` is injected with `addInitScript`. It draws a cursor, smooths the stepped Playwright mouse moves with a CSS transition, and shows a ripple on every click.
- `record/recorder.mjs` paces the session like a person (400–800 ms pauses, typing at 45 ms per key) and writes `public/<episode>/events.json`: timestamps in milliseconds since the video started, normalised coordinates of clicks and focus areas, named marks, and the callout texts.
- `src/plan.ts` cuts scenes between marks, fits each scene to its voiceover, maps events to frames, groups them into camera moves and picks the callouts.
- `src/episodes/<episode>.ts` defines an episode: scenes as cuts between marks, the chat lines of the intro and the end card, and the outro list.
- `src/components/Intro.tsx` and `EndCard.tsx` open and close every episode: the logo assembles, and Nova and Rex (avatars exported from the app into `public/brand/`, without their SMIL animations so renders stay frame-exact) talk in chat bubbles.
- `src/Episode.tsx` frames the recording (82 % width, 16 px radius, hairline border, soft shadow, mesh background, macOS title bar), zooms with `spring()` (damping 18, stiffness 120) to 1.35–1.5×, and fades in and out.

Write the product name as `botbox` in voiceover texts, so the voice does not read "bot dot box".

Recordings, timelines, audio and renders are git-ignored.
