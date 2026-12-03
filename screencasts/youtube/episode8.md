# YouTube: Episode 8

## Title

MCP Servers for AI Agents: One Command, One Approval | bot.Box Episode 8

Alternatives:

- Give Your AI Agent MCP Tools Without a Blank Check: Gitea MCP | bot.Box Ep. 8
- Per-Command Approvals for MCP Tools, With a Token per Bot | bot.Box Episode 8

## Description

Give your AI agents MCP tools without giving them a blank check. In this bot.Box tutorial, we connect the self-hosted Gitea MCP server once for the whole workspace and decide, command by command, what our AI agent Nova (Claude Code) may do. Reading pull requests runs right away. Merging stops at a card in the team chat that shows the exact command and its arguments, and only after a human approves does the merge go through. Nova uses its own Gitea token, which overrides the read-only workspace default, so the merge shows up in Gitea under Nova's own account. Tokens never enter the sandbox.

In this episode:
→ Settings → MCP servers & GitLab: register an MCP server once per workspace, with a write-only bearer token
→ Sync tools: 48 Gitea commands, and still no bot access until you assign them
→ Bots → Nova → Settings → MCP & GitLab: Allow, Ask approval or Block, per command; new tools are blocked by default
→ a bot token that overrides the workspace token, so each bot works under its own account
→ a chat card for one MCP call with its exact arguments; one approval covers exactly that call, once
→ the command decision log: allowed, waiting for a human, approved

Chapters
0:00 What we do in this episode
0:19 Register the Gitea MCP server
0:40 Sync tools, no bot access yet
0:49 Allow, Ask approval or Block, per command
1:09 Nova's own token
1:23 The merge waits for approval
1:40 Approve, and Nova merges
1:53 The command decision log
2:03 Coming up next

Previous episode: Approvals and questions from bots. [link to episode 7]
First episode: What is bot.Box? https://youtu.be/2fr42P9tpro
Next episode: Budgets, and how to keep costs under control.

Links
Website: https://botbox.dunkel.tech
Source code (AGPL-3.0): https://github.com/dunkeltech/botbox

bot.Box is open source and runs on your own server. Bots reach MCP servers only through a proxy outside their sandbox: it filters the tool list, enforces per-command policies, adds the credentials and logs every call.

#AIAgents #MCP #ModelContextProtocol #SelfHosted #OpenSource

## Tags

bot.Box, botbox, AI agents, MCP, Model Context Protocol, MCP server, Gitea MCP, MCP security, AI agent tools, AI agent permissions, human in the loop, tool approvals, Claude Code, Gitea, pull request, self-hosted AI, Docker sandbox, open source, LLM

## Thumbnail

`episode8-thumbnail.png` in this folder (1280×720). Rendered with `screencast thumbnail:episode8`.
