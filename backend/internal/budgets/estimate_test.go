// SPDX-License-Identifier: AGPL-3.0-only

package budgets

import (
	"math"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
)

func TestEstimateInterruptedUsage(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		usage                llmproxy.Usage
		requestBytes         int64
		ok                   bool
		input, output, cache int64
	}{
		{"reported input kept, tail counted", llmproxy.Usage{Interrupted: true, InputReported: true, InputTokens: 100, CacheTokens: 40, CacheWriteTokens: 5, OutputTokens: 5, UnreportedBytes: 10}, 9000, true, 100, 9, 40},
		{"input from request size", llmproxy.Usage{Interrupted: true, CacheTokens: 0, UnreportedBytes: 3}, 651306, true, 217102, 1, 0},
		{"rounds up", llmproxy.Usage{Interrupted: true}, 1, true, 1, 0, 0},
		{"reported cost dropped", llmproxy.Usage{Interrupted: true, InputReported: true, InputTokens: 1, ReportedCost: "0.5"}, 0, true, 1, 0, 0},
		{"not interrupted", llmproxy.Usage{InputReported: true, InputTokens: 1}, 10, false, 0, 0, 0},
		{"no input and no request size", llmproxy.Usage{Interrupted: true}, 0, false, 0, 0, 0},
		{"negative request size", llmproxy.Usage{Interrupted: true}, -1, false, 0, 0, 0},
		{"negative input", llmproxy.Usage{Interrupted: true, InputReported: true, InputTokens: -1}, 10, false, 0, 0, 0},
		{"negative output", llmproxy.Usage{Interrupted: true, InputReported: true, OutputTokens: -1}, 10, false, 0, 0, 0},
		{"cache above input", llmproxy.Usage{Interrupted: true, InputReported: true, InputTokens: 1, CacheTokens: 2}, 10, false, 0, 0, 0},
		{"negative tail", llmproxy.Usage{Interrupted: true, InputReported: true, InputTokens: 1, UnreportedBytes: -3}, 10, false, 0, 0, 0},
		{"output overflow", llmproxy.Usage{Interrupted: true, InputReported: true, InputTokens: 1, OutputTokens: math.MaxInt64, UnreportedBytes: 3}, 10, false, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := EstimateInterruptedUsage(tc.usage, tc.requestBytes)
			if ok != tc.ok {
				t.Fatalf("ok=%v usage=%+v", ok, got)
			}
			if !ok {
				return
			}
			if !got.Known || got.InputTokens != tc.input || got.OutputTokens != tc.output || got.CacheTokens != tc.cache || got.ReportedCost != "" {
				t.Fatalf("usage=%+v", got)
			}
			if !tc.usage.InputReported && got.CacheWriteTokens != 0 {
				t.Fatalf("cache writes kept without a report: %+v", got)
			}
		})
	}
}
