<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0067. Accept complete stream usage across providers and auto-settle estimates

- **Date:** 2026-12-17
- **Status:** Accepted
- **Amends:** [ADR-0063](0063-estimate-interrupted-proxy-usage.md)

## Context

In daily use with `openai-compatible` endpoints (such as Pi), clients often close the HTTP response stream immediately upon reading `data: [DONE]` before the proxy's `io.Copy` observes upstream EOF. Because only the Codex ChatGPT plan path checked for a complete provider usage report (`responsesUsageComplete`), all such requests were treated as interrupted, had their real `usage_known` counts discarded, and were saved with `usage_estimated = true`.

Furthermore, ADR-0063 kept every `usage_estimated = true` row in the manual "Unresolved usage" list even though it already carried a conservative charge.

## Decision

1. **Trust complete provider usage across all streaming providers.** When a 2xx stream delivered valid input and output token counts along with a terminal signal (`[DONE]`, `message_stop`, `response.completed`, or OpenAI `choices[].finish_reason`), treat the stream as complete (`usage_known = true`, `usage_estimated = false`) even if the client closes the connection before upstream EOF.
2. **Do not list estimated rows for manual reconciliation.** Rows with `usage_estimated = true` already hold a conservative charge (`usage_known` stays `false` so context analysis does not confuse estimates with provider reports) and are excluded from `ListUnresolvedSubscriptionUsage` and `Reconcile*Usage`.

## Consequences

- Complete streaming responses on `openai-compatible` and other providers retain exact token accounting (`usage_known = true`) and accurate context usage data.
- Truly interrupted streams are billed conservatively once without creating manual reconciliation noise for operators.
- Existing `usage_estimated = true` rows disappear immediately from the unresolved list while preserving their booked charges and `usage_known = false` status.
- Clean 2xx streams that omit provider `usage` altogether remain unpriced (`usage_known = false`, no `cost_micros`) so provider misconfigurations still surface in the unresolved list.
