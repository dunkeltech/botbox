<!-- SPDX-License-Identifier: AGPL-3.0-only -->

# 0063. Charge interrupted proxy requests from an estimate

- **Date:** 2026-12-09
- **Status:** Accepted

## Context

The LLM proxy meters every budgeted request. When the provider never confirms
the usage, the request keeps an unknown cost. An unknown cost blocks every
monetary budget that covers the bot until an owner or admin reconciles the
request by hand. This is fail-closed on purpose: a missing report must never
turn into free budget capacity.

Stopping a turn often causes exactly this case. The CLI cancels the model
request mid-stream. Gemini sends its final `usageMetadata` only at the end,
and Anthropic sends output counts only in the last `message_delta`. The
canceled request then has no usage, and the bot's next turn fails with
`engine.usage_reconciliation_required`. This happens often in daily use, even
though the model price is known and the proxy saw most of the request.

## Options

1. **Keep manual reconciliation.** Safe, but stopping a turn regularly
   blocks the bot until an admin acts.
2. **Charge nothing for interrupted requests.** Simple, but lets budgets
   underrun by the cost of every interrupted request. Rejected.
3. **Charge the reservation.** Only bounded requests have one. Gemini
   requests through agy have none, which is the most common case.
4. **Charge a conservative estimate from what the proxy saw.** Use
   provider-reported counts where they exist and size-based upper estimates
   for the rest.

## Decision

Option 4.

- The usage collector marks a 2xx streaming response as `Interrupted` only
  when it was cut off, because the upstream read failed or the client
  disconnected. It keeps the last reported counts and the number of response
  bytes received after the last report. A canceled stream stops generation,
  so the bytes seen bound the output.
- A non-streaming body arrives only after generation finished. A cut one may
  hide any amount of output, so it is estimated only when it was read in full
  with input and output counts (the client left while it was written). A
  request canceled before response headers arrived is not estimated for the
  same reason: the provider may already have generated the whole answer.
- A response that ended normally without usage stays unknown. That points at
  a provider or configuration problem an admin should see.
- Counts that fail validation (negative, cache above input, malformed frames,
  token echo, oversize lines) are never estimated.
- The meter estimates:
  - **Input:** the provider-reported input if there is one. Otherwise the
    forwarded request size at three bytes per token, with no cache discount.
    Measured Gemini requests have about 3.3 request bytes per billed input
    token, so this overcounts.
  - **Output:** the reported output plus the bytes received after the last
    report at three bytes per token. SSE framing makes this an overcount.
  - A reservation caps the charge, because it already bounds the whole
    request.
- Zero-priced models are not estimated. Their charge is zero either way
  (ADR-0059).
- The row stores the charge, `usage_known = false` and
  `usage_estimated = true`. The context usage view therefore does not show
  estimated counts as real context sizes. The row blocks no budget.
- Estimated rows stay in the owner/admin "Unresolved usage" list with their
  counts. Reconciling one replaces the estimate with the entered counts and
  clears the flag.

## Consequences

- Stopping a turn no longer blocks the bot. Budgets stay conservative because
  the estimate overcounts and is capped by any reservation.
- Interrupted requests can be charged somewhat more than the provider bills.
  Admins can correct that in the list.
- Cut non-streaming responses and requests canceled before any response
  still block budgets until an admin reconciles them.
- Without a reported input and without a request profile (for example a
  request the proxy could not profile), nothing safe can be estimated. Such
  requests still need manual reconciliation.
