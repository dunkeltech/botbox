// SPDX-License-Identifier: AGPL-3.0-only

package budgets

import (
	"math"

	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

// estimateBytesPerToken is deliberately below the usual four bytes per token.
// Gemini requests of bot.Box bots measure about 3.3 request bytes per billed
// input token, so three keeps the estimate above the real charge (ADR-0063).
const estimateBytesPerToken = 3

// EstimateInterruptedUsage turns the partial usage of an interrupted proxy
// request into counts the meter can charge. Provider-reported counts are kept
// as they are. Input the provider never reported comes from the forwarded
// request size; output received after the last report comes from its size.
// Both size rules overcount, so budgets never gain capacity from an estimate.
// ok is false when nothing safe can be estimated: the request then still
// needs an admin, as before.
func EstimateInterruptedUsage(usage llmproxy.Usage, requestBytes int64) (llmproxy.Usage, bool) {
	if !usage.Interrupted || usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.CacheTokens < 0 ||
		usage.CacheTokens > usage.InputTokens || usage.UnreportedBytes < 0 || requestBytes < 0 {
		return usage, false
	}
	if !usage.InputReported {
		if requestBytes == 0 {
			return usage, false
		}
		// Without a report there is no cache information. Pricing all input
		// at the full input rate is the conservative choice.
		usage.InputTokens = ceilTokens(requestBytes)
		usage.CacheTokens, usage.CacheWriteTokens = 0, 0
	}
	extra := ceilTokens(usage.UnreportedBytes)
	if usage.OutputTokens > math.MaxInt64-extra {
		return usage, false
	}
	usage.OutputTokens += extra
	// A cost reported in a partial stream does not cover the estimated part.
	usage.ReportedCost = ""
	usage.Known = true
	return usage, true
}

func ceilTokens(bytes int64) int64 {
	return bytes/estimateBytesPerToken + min(bytes%estimateBytesPerToken, 1)
}
