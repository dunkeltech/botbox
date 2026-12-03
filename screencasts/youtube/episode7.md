# YouTube: Episode 7

## Title

Your AI Agent Asks Before It Pushes to Main: Approvals and Human in the Loop | bot.Box Episode 7

Alternatives:

- Human in the Loop for AI Agents: Approve a Host, Deny a Push to Main | bot.Box Ep. 7
- AI Agent Guardrails Enforced by the Proxy, Not the Prompt | bot.Box Episode 7

## Description

Let your AI agents work on their own, but not decide everything without you. In this bot.Box tutorial, we set rules for when a bot has to ask first. Our AI agent Nova (Claude Code) wants to download a header photo from a server it has never used. The egress proxy blocks the request, a card shows up in the group chat, and the group pauses until a human approves. Then we ask Nova to push straight to the protected main branch: bot.Box holds the Git push before it reaches Gitea, we deny it, and Nova opens a pull request instead. The rules are enforced in the infrastructure, not only in the prompt.

In this episode:
→ Team → group details → Always ask me before: new hosts, protected pushes, budget raises and your own phrases
→ a new outbound host: the proxy blocks it, and the group waits for a human
→ the approvals inbox behind the bell, and who can decide what
→ approve: only this one host is added to the bot's allowlist, and the decision is logged
→ deny a push to a protected branch: the push stays blocked until you say what to do instead
→ the same rules for direct messages, per bot under Bots → Nova → Settings

Chapters
0:00 What we do in this episode
0:20 Rules: Always ask me before
0:37 A new host, and the group pauses
0:54 The approvals inbox
1:06 Approve, and Nova continues
1:25 A push to main, denied
1:39 A branch and a pull request instead
1:54 Rules for direct messages
2:09 Coming up next

Previous episode: Team work in a group chat. [link to episode 6]
First episode: What is bot.Box? https://youtu.be/2fr42P9tpro
Next episode: MCP servers, with approvals for single commands.

Links
Website: https://botbox.dunkel.tech
Source code (AGPL-3.0): https://github.com/dunkeltech/botbox

bot.Box is open source and runs on your own server. Every bot works on its own sandboxed Linux computer, all outbound traffic goes through an egress proxy you control, and risky steps wait for a human decision in the chat.

#AIAgents #HumanInTheLoop #SelfHosted #OpenSource #Gitea

## Tags

bot.Box, botbox, AI agents, human in the loop, AI agent approvals, AI agent guardrails, AI agent security, protected branch, git push, Gitea, pull request, egress proxy, allowlist, Claude Code, multi-agent, group chat, self-hosted AI, Docker sandbox, open source, LLM

## Thumbnail

`episode7-thumbnail.png` in this folder (1280×720). Rendered with `screencast thumbnail:episode7`.
