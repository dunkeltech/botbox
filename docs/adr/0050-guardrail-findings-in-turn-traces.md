<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0050. Show guardrail findings in turn traces

- **Date:** 2026-12-03
- **Status:** Accepted
- **Extends:** [ADR-0035](0035-llm-proxy-guardrails.md)

## Context

A blocked model call can match rules that would redact or audit. The
inspector used to show a single outcome and a flat list of rule slugs and
labels. It could not identify which rule blocked the call or which part of
the payload matched. A message supplied by a CLI can include assembled
context that is absent from the chat transcript.
CLI history can also send the same protected value in every model call.
Repeated notices obscure the chat and make new findings harder to spot.

## Options

- A prompt preview would show the surrounding text. Masking detected spans
  still leaves text that the configured policy may never have scanned for
  other sensitive values.
- A finding can record the matched rule, its action, and a structural
  location where the guardrail already evaluates the payload.
- Deduplicating by rule or replacement label would hide distinct values
  caught by the same rule. A keyed, scoped fingerprint identifies repeat
  values without persisting the values themselves.

## Decision

Store findings on the existing conversation-scoped guardrail tool trace.
Each finding has a rule slug, the rule's configured action, and a built-in
detector class when available. JSON locations use allow-listed protocol
keys and array indices. Dynamic keys appear as `*` because keys can
contain sensitive data. The inspector labels recognizable protocol
sources such as system instructions and tool results. Streamed findings
identify the response stream because the checking window can span chunks.

Persist up to 32 distinct findings and give blocking findings priority
when the list fills up. The trace records whether any were omitted. It
contains no prompt or response text, matched values, custom replacement
tokens in findings, or arbitrary JSON keys.

Show intervention details in Tool calls for direct messages and group
chats. For redactions, record only newly masked values per workspace, bot,
and conversation. The worker stores HMAC-SHA-256 fingerprints in a private
table and claims them in the transaction that creates the tool step. The
HMAC uses an application-specific key derived from the active KEK and
includes the three scope IDs. The audit event still records every match,
and blocks still get a trace on the affected turn.

## Consequences

The inspector can distinguish a block from other matches and show which
model field to investigate. The proxy has protocol locations and lacks
the provenance needed to link a field to a specific chat message. Older
traces keep their rule and label list. Findings use the existing history
permissions. Older inline cards are hidden in the chat. Older traces lack
fingerprints, so the first encounter after upgrading can still appear in
Tool calls. Rotating the primary KEK starts a new fingerprint history.
Deleting the conversation or bot removes its stored fingerprints.
