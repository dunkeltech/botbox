# YouTube: Episode 5

## Title

Connect Your AI Agent to Self-Hosted Gitea Without Sharing the Token | bot.Box Episode 5

Alternatives:

- AI Agent Pushes to Git, Never Sees the Token: Self-Hosted Gitea | bot.Box Ep. 5
- Give Your AI Agent Git Access, Safely: Gitea, Secrets and Egress Proxy | bot.Box Episode 5

## Description

Connect a self-hosted Gitea server to your AI agent, without the agent ever seeing your token. In this bot.Box tutorial, our AI agent Nova (Claude Code) creates a repository with the Gitea CLI and pushes its website over Git HTTPS. When Nova needs credentials, it asks for them in the chat: you enter the token once, it goes straight to the egress proxy outside the Docker sandbox, and only for gitea.dunkel.tech. API access and Git access are separate grants that you can revoke on their own.

In this episode:
→ where to find it: Settings → MCP servers & GitLab → Self-hosted Gitea
→ Bots → Nova → Settings: assign Gitea, then allow the host under Secrets & egress
→ the secure secret request: the bot asks, you enter the token, the AI never sees it
→ separate grants for the Gitea REST API and for Git over HTTPS
→ the result: a repository and a commit from the bot's own Gitea account

Chapters
0:00 What we build in this episode
0:23 The code lives only on Nova's computer
0:38 Register Gitea under Settings
0:52 Give Nova access and allow the host
1:12 The task and the first token request
1:31 Separate grants for API and Git
1:42 The push, and the repository in Gitea
1:55 Coming up next

Previous episode: Your first task in a direct message. [link to episode 4]
First episode: What is bot.Box? https://youtu.be/2fr42P9tpro
Next episode: Team work in a group chat, where Nova and Rex work through issues and pull requests.

Links
Website: https://botbox.dunkel.tech
Source code (AGPL-3.0): https://github.com/dunkeltech/botbox

bot.Box is open source and runs on your own server. Git and API tokens are encrypted outside every sandbox, injected by the egress proxy only for the approved server, and never reach the bot, the chat or the language model.

#AIAgents #Gitea #SelfHosted #OpenSource #DevOps

## Tags

bot.Box, botbox, AI agents, Gitea, self-hosted Gitea, AI agent Git access, Claude Code, AI agent security, secrets management, API token security, egress proxy, Docker sandbox, git push, self-hosted AI, open source, DevOps, LLM

## Thumbnail

`episode5-thumbnail.png` in this folder (1280×720). Rendered with `screencast thumbnail:episode5`.
