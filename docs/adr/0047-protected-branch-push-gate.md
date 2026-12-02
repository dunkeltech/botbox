<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0047. Protected-branch push gate in the egress proxy

- **Date:** 2026-11-29
- **Status:** Accepted
- **Updates:** [ADR-0015](0015-group-chat-orchestration.md) (`push_protected`)
- **Extends:** [ADR-0006](0006-selective-tls-interception.md), [ADR-0016](0016-zero-context-secret-requests.md), and [ADR-0046](0046-self-hosted-gitea-access.md)

## Context

Groups and bots can turn on the "Always ask me before" rule
`push_protected` (ADR-0015). Until now the rule was not enforced. The worker
searched the text of each tool call for "push" plus "main", "master", or the
configured branch. It then recorded a card and let the command run. The card
arrived after the push.

This happened while we recorded the Approvals screencast. A group had the
rule on, and `main` was not protected on the Gitea side. The bot ran
`git push origin main`, the commit landed, and the card later showed
"Protected push · Denied". AGENTS.md §7 requires risky bot actions to be
enforced in infrastructure, not by prompting or after the fact. Text matching
also misses pushes that a script, an alias, or a `git push` without a branch
name starts, and it matches commands that only mention a branch.

Every credential a bot uses for Git over HTTPS is injected by the per-bot
egress proxy (ADR-0016). Registered GitLab and Gitea instances are always
intercepted (ADR-0046). So every authenticated push that bot.Box makes
possible passes through a proxy that can read the request.

## Options Considered

### Option A — Keep text matching and stop the tool call

- **Pros:** No proxy change.
- **Cons:** Still prompt-level. A script, an alias, a background job, or a
  CLI without a pre-tool hook bypasses it. It cannot tell which branch a
  plain `git push` updates.

### Option B — Rely only on branch protection at the Git host

- **Pros:** The host enforces it for every client.
- **Cons:** bot.Box cannot ask a human, and the rule in bot.Box would promise
  something it does not do. Each team must configure each host.

### Option C — Gate `git-receive-pack` in the egress proxy

- **Pros:** The proxy reads the ref-update commands before any byte reaches
  the Git host. It works for every adapter and for generic Git credentials.
  The state lives in Postgres, so a proxy restart keeps it.
- **Cons:** Only intercepted connections are covered. The proxy must parse
  the start of the Git protocol and must fail closed when it cannot.

### Option D — Intercept all Git traffic, including passthrough hosts

- **Pros:** Also covers hosts that have no bot.Box credential.
- **Cons:** Breaks the selective interception of ADR-0006 and certificate
  pinning on hosts that need no secret. Such a push would need a credential
  inside the sandbox, which bot.Box never provides.

## Decision

Use option C. Text matching for `push_protected` is removed.

**What is gated.** On an intercepted connection, every `POST` whose path
ends in `/git-receive-pack` (case-insensitive) or whose `Content-Type` is
`application/x-git-receive-pack-request` goes through the gate. This holds
for every adapter and for generic secrets, and whether or not a credential
is injected.

**Parsing.** The proxy reads the command list at the start of the body:
optional `shallow` lines, then the ref-update commands up to the flush
packet. It accepts SHA-1 and SHA-256 object ids and `gzip` request
encoding. It reads at most 1 MiB and 1000 commands. A signed push
(`push-cert`), another encoding, a bad packet, or a missing flush makes the
request *unreadable*. A body that is only a flush packet is git's auth probe
and carries no update, so it goes through. The bytes read are forwarded
unchanged in front of the rest of the body when the push is allowed.

**Protected branches.** A rule protects `refs/heads/<name>`. The label is a
comma-separated list of branch names. An empty label means `main` and
`master`. Names compare case-insensitively, because a Git host on a
case-insensitive file system can store `Main` and `main` in the same ref.
Tags and other refs are not covered.

Every update kind is gated: create, fast-forward, force push, and delete.
The proxy does not have the host's object graph, so it cannot tell a force
push from a fast-forward. The card shows the old and new commit instead.

**Which conversation.** A bot has at most one running turn (unique index,
ADR-0025). The rules of that turn's group, or the bot's own rules for a
direct message, apply. The card goes into that conversation. With no running
turn there is nobody to ask. The proxy then checks the bot's own rules and
the rules of every group the bot belongs to. A push that any of them
protects is refused without a card.

**What an approval grants.** A card binds the conversation, the bot, the
repository (host and path, without `.git`, lower case), the ref, and the old
and new object ids. An approved card lets exactly that update through. A
second push of the same update after a network error therefore still works.
Git hosts reject an update whose old id no longer matches, so the approval
cannot move the branch from any other state. For each protected update:

1. An approved card for the same update lets it through.
2. A pending card for the same repository and ref holds it. No new card is
   opened, so a retry loop does not stack cards.
3. A denied card for the same update in the same turn holds it. A later turn
   may ask again, like a new host after a denial.
4. Otherwise the proxy opens a card and holds the push. A turn may open at
   most 3 push cards.

If any update in a push is held, the whole push is held. Approving a card
resumes the bot as for other cards (ADR-0015). The bot then retries the push.

**What the bot sees.** When the client asked for `report-status`, the proxy
answers `200` with a Git result: `unpack ok`, then `ng <ref> <reason>` for
every ref, inside side-band packets when the client asked for them, plus a
`remote:` line. Git then prints `! [remote rejected] main -> main (...)`.
Otherwise the proxy answers `403`. The body is drained up to 256 MiB first
so the client reads the answer instead of a broken pipe.

**Failures.** A database error answers `503` and forwards nothing. An
unreadable push is refused when any `push_protected` rule applies, and is
forwarded unchanged when none does.

## Consequences

- A push to a protected branch through bot.Box credentials reaches the Git
  host only after a human approves that exact update.
- The bot settings say what is held and what is not.
- Not covered, and documented in the bot settings: changes made through a
  Git host's REST API (for example merging a pull request or the contents
  API), pushes over a passthrough tunnel with a credential the sandbox got
  some other way, and symbolic refs on the host. Teams should keep branch
  protection on the Git host as well. A REST API gate is a separate change.
- A push started by a background job is judged by the bot's running turn.
- Held pushes do not write an egress log row, because the log's action enum
  is part of the public API. The card and the decision audit log record them.
