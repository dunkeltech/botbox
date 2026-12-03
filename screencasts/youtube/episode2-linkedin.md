How long does it take to give an AI agent its own computer? About 3 minutes.

In episode 2 of my bot.Box video series, we create our first bot from an empty workspace. Nova gets a name, a role and a brain, and then its own Linux desktop in a Docker sandbox on your server.

In the video you'll see:

→ the role: Nova is a frontend developer for small websites, and you can change that at any time
→ the brain: Claude Code, Codex, Antigravity or Pi via OpenRouter, with only priced models, so budgets always add up
→ the computer: an isolated Linux desktop, an egress proxy and a home folder that survives restarts
→ Take control: the desktop is yours, and the bot waits until you hand it back
→ a terminal and a file browser right next to the desktop

My favourite moment: we open a website in Nova's browser, and it doesn't load. A new bot can only reach the hosts you have allowed. Every blocked request shows up in the egress log, and one click puts the host on the bot's allowlist. The agent gets a computer, but you decide where it can go.

Watch episode 2: [link to episode 2]
Missed episode 1? https://youtu.be/2fr42P9tpro

bot.Box is open source (AGPL-3.0) and self-hosted: https://github.com/dunkeltech/botbox

Which host would you allow first for your agent?

Next episode: connecting a model provider.

#AIAgents #OpenSource #SelfHosted #ClaudeCode #DevTools
