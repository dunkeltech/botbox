# YouTube: Episode 3

## Title

Connect Claude Pro to Your AI Agent Without Exposing the Token | bot.Box Episode 3

Alternatives:

- Give Your AI Agent a Brain, Keep the Key: Claude Code Subscription | bot.Box Ep. 3
- How AI Agents Use Your API Keys Without Ever Seeing Them | bot.Box Episode 3

## Description

Connect a Claude Pro or Max subscription to a self-hosted AI agent, without the agent ever seeing your token. In this bot.Box tutorial, our AI agent Nova gets access to a language model: we create a long-lived token with claude setup-token, store it as a write-only secret, and let the egress proxy add it outside the Docker sandbox, only for api.anthropic.com. Claude Code inside the sandbox only ever sees a placeholder.

In this episode:
→ why a new bot can't answer yet: no provider credential
→ how a secret leaves the sandbox: placeholder, proxy match, real token added at the edge
→ claude setup-token on your own machine, not on the bot's computer
→ storing the token as an encrypted, write-only secret bound to one host
→ the allowlist: hosts of active secrets are allowed automatically
→ Nova's first answer, and the subscription tokens in the bot's budget

Chapters
0:00 Nova can't answer yet
0:16 How secrets stay outside the sandbox
0:31 Create a token with claude setup-token
0:44 Save the token as a write-only secret
1:01 Auto-allowed hosts and the allowlist
1:15 Nova answers
1:26 Token usage in the budget
1:37 Coming up next

Previous episode: Create your first bot. [link to episode 2]
First episode: What is bot.Box? https://youtu.be/2fr42P9tpro
Next episode: Your first task in a direct message.

Links
Website: https://botbox.dunkel.tech
Source code (AGPL-3.0): https://github.com/dunkeltech/botbox

bot.Box is open source and runs on your own server. Credentials are encrypted with AES-256-GCM, stored outside every sandbox, and can be replaced but never read back.

#AIAgents #ClaudeCode #SelfHosted #OpenSource #AISecurity

## Tags

bot.Box, botbox, AI agents, Claude Code, Claude Pro, Claude Max, claude setup-token, AI agent security, API key security, secrets management, egress proxy, allowlist, self-hosted AI, AI agent tutorial, Docker sandbox, open source, LLM

## Thumbnail

`episode3-thumbnail.png` in this folder (1280×720). Rendered with `screencast thumbnail:episode3`.
