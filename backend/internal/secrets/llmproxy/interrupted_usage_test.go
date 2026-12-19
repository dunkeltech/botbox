// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"strings"
	"testing"
)

// A stopped turn cuts the stream before the final usage report. The meter
// needs the last reported counts and the size of what followed (ADR-0063).
func TestUsageCollectorResultMarksInterruptedResponses(t *testing.T) {
	const geminiFrame = "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}],\"usageMetadata\":{\"promptTokenCount\":100,\"candidatesTokenCount\":5,\"cachedContentTokenCount\":40}}\n\n"
	const anthropicStart = "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":8,\"cache_read_input_tokens\":4}}}\n\n"
	const tail = "data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"more\"}}\n\n"
	for _, tc := range []struct {
		name, body, content         string
		complete                    bool
		known, interrupted, inputOK bool
		input, output, cache        int64
		// The blank line after a usage frame counts as unreported too.
		unreported int64
	}{
		{"gemini cut after usage", geminiFrame + "data: {\"candi", "text/event-stream", false, false, true, true, 100, 5, 40, 1 + int64(len("data: {\"candi"))},
		{"anthropic cut after start", anthropicStart + tail, "text/event-stream", false, false, true, true, 12, 0, 4, 1 + int64(len(tail))},
		{"cut before any usage", tail, "text/event-stream", false, false, true, false, 0, 0, 0, int64(len(tail))},
		// A JSON body arrives after generation finished; a cut one may hide
		// any amount of output.
		{"cut json body", `{"choices":[{"message":{"content":"par`, "application/json", false, false, false, false, 0, 0, 0, 0},
		{"json without output count", `{"usage":{"prompt_tokens":12}}`, "application/json", false, false, false, false, 0, 0, 0, 0},
		{"complete json, client left", `{"usage":{"prompt_tokens":12,"completion_tokens":3}}`, "application/json", false, false, true, true, 12, 3, 0, 0},
		{"complete stream", geminiFrame + "data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":100,\"candidatesTokenCount\":9}}\n\n", "text/event-stream", true, true, false, true, 100, 9, 0, 0},
		// A client disconnect right after [DONE] or finish_reason+usage must keep
		// provider counts instead of downgrading to an estimate.
		{"openai stream with usage and DONE", "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"usage\":{\"prompt_tokens\":42,\"completion_tokens\":7}}\n\ndata: [DONE]\n\n", "text/event-stream", true, true, false, true, 42, 7, 0, 0},
		{"openai stream with finish_reason and usage before DONE", "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"usage\":{\"prompt_tokens\":42,\"completion_tokens\":7}}\n\n", "text/event-stream", true, true, false, true, 42, 7, 0, 0},
		// A normal end without usage points at a provider or configuration
		// problem, so it is not estimated.
		{"ended without usage", "data: [DONE]\n\n", "text/event-stream", true, false, false, false, 0, 0, 0, 0},
		// Contradicting counts may hide a larger charge and are never estimated.
		{"invalid counts", "data: {\"usageMetadata\":{\"promptTokenCount\":1,\"cachedContentTokenCount\":5}}\n\n", "text/event-stream", false, false, false, false, 0, 0, 0, 0},
		{"malformed frame", "data: {not json}\n\n", "text/event-stream", false, false, false, false, 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newUsageCollector(tc.content)
			for _, b := range []byte(tc.body) {
				_, _ = c.Write([]byte{b})
			}
			got := c.result(tc.complete)
			if got.Known != tc.known || got.Interrupted != tc.interrupted {
				t.Fatalf("known=%v interrupted=%v usage=%+v", got.Known, got.Interrupted, got)
			}
			if !tc.interrupted {
				return
			}
			if got.InputReported != tc.inputOK || got.InputTokens != tc.input || got.OutputTokens != tc.output ||
				got.CacheTokens != tc.cache || got.UnreportedBytes != tc.unreported {
				t.Fatalf("usage=%+v", got)
			}
			if c.buffer != nil {
				t.Fatal("response data retained")
			}
		})
	}
	// An oversize line cannot be trusted and is not estimated.
	c := newUsageCollector("text/event-stream")
	_, _ = c.Write([]byte(strings.Repeat("x", (1<<20)+1)))
	if c.result(false).Interrupted {
		t.Fatal("oversize response estimated")
	}
}

func TestNativeInterruptedUsage(t *testing.T) {
	const first = `data: {"response":{"candidates":[{"content":{"parts":[{"text":"part"}]}}],"usageMetadata":{"promptTokenCount":200,"candidatesTokenCount":7,"cachedContentTokenCount":150}}}` + "\r\n\r\n"
	const cut = `data: {"response":{"candidates":[{"content":{"parts":[{"te`
	for _, tc := range []struct {
		name, data, token string
		interrupted       bool
		input, output     int64
		minUnreported     int64
	}{
		{"cut mid frame", first + cut, "tok", true, 200, 7, int64(len(cut))},
		{"cut before first frame", cut, "tok", true, 0, 0, int64(len(cut))},
		// A frame that echoes the credential is rejected outright, as in a
		// complete stream; it is never estimated.
		{"token echo", strings.Replace(first, "part", "secret-token", 1) + cut, "secret-token", false, 0, 0, 0},
		{"malformed frame", "data: {oops}\r\n\r\n" + cut, "tok", false, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := nativeInterruptedUsage([]byte(tc.data), tc.token)
			if got.Interrupted != tc.interrupted || got.Known {
				t.Fatalf("usage=%+v", got)
			}
			if !tc.interrupted {
				return
			}
			if got.InputReported != (tc.input > 0) || got.InputTokens != tc.input || got.OutputTokens != tc.output || got.UnreportedBytes < tc.minUnreported {
				t.Fatalf("usage=%+v", got)
			}
		})
	}
}
