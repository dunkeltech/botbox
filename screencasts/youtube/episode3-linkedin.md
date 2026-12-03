Your AI agent needs your API key. Does it need to see it?

In bot.Box, it doesn't. In episode 3 of my video series, our bot Nova gets access to a language model, a Claude Pro or Max subscription, and never sees the token.

In the video you'll see:

→ why a new bot can't answer yet: no provider credential
→ claude setup-token, run on your own machine, not on the bot's computer
→ the token stored as an encrypted, write-only secret: you can replace it, but nobody can read it back, not even you
→ the secret bound to one host, api.anthropic.com
→ Nova's first answer, and what it used on the bot's budget page

The part I care about most is how this works. Inside the sandbox, Claude Code only ever sends a placeholder. The egress proxy, outside the bot's computer, swaps in the real token, and only for the matching server. A prompt injection can't leak a key the agent never had.

Watch episode 3: [link to episode 3]
Missed episode 1? https://youtu.be/2fr42P9tpro

bot.Box is open source (AGPL-3.0) and self-hosted: https://github.com/dunkeltech/botbox

How do you keep credentials away from your AI agents today?

Next episode: Nova's first real task in a direct message.

#AIAgents #AISecurity #ClaudeCode #SelfHosted #OpenSource
