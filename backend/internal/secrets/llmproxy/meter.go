// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
)

// Usage contains provider accounting only; it never retains response text.
// Known is false if the stream is incomplete or usage cannot be reconciled.
type Usage struct {
	InputTokens  int64
	OutputTokens int64
	// CacheTokens are cache reads. Both cache fields are part of InputTokens.
	CacheTokens int64
	// CacheWriteTokens are Anthropic cache creation tokens. Other providers
	// do not report cache writes separately.
	CacheWriteTokens int64
	ReportedCost     json.Number
	Known            bool
	// Interrupted marks a successful response that ended before the provider
	// confirmed its usage, for example because the turn was stopped while the
	// model was streaming. The counts are then the last values the provider
	// reported, InputReported says whether they include the input, and
	// UnreportedBytes is the response size received after that report. The
	// budget meter settles an estimate from them instead of blocking budgets
	// until an admin reconciles the request (ADR-0063).
	Interrupted     bool
	InputReported   bool
	UnreportedBytes int64
}

// usageCollector bounds retained data to one SSE line or one JSON response.
type usageCollector struct {
	Usage
	buffer                 []byte
	streaming              bool
	invalid                bool
	terminal               bool
	finishSeen             bool
	responsesUsageComplete bool
	seen                   bool
	hasInput               bool
	hasOutput              bool
	anthropic              bool
	uncached               int64
	created                int64
	// received counts response bytes and reportedAt is the count at the last
	// usage report, so an interrupted stream knows how much output followed.
	received   int64
	reportedAt int64
}

func (c *usageCollector) Write(data []byte) (int, error) {
	size := len(data)
	if c.invalid {
		return size, nil
	}
	if !c.streaming {
		c.received += int64(size)
		if len(c.buffer)+size > 1<<20 {
			c.invalid = true
			c.buffer = nil
			return size, nil
		}
		c.buffer = append(c.buffer, data...)
		return size, nil
	}
	for len(data) > 0 {
		at := bytes.IndexByte(data, '\n')
		end := len(data)
		if at >= 0 {
			end = at + 1
		}
		if len(c.buffer)+end > 1<<20 {
			c.invalid = true
			c.buffer = nil
			return size, nil
		}
		c.buffer = append(c.buffer, data[:end]...)
		c.received += int64(end)
		data = data[end:]
		if at >= 0 {
			line := bytes.TrimSpace(c.buffer)
			if bytes.HasPrefix(line, []byte("data:")) {
				c.parse(bytes.TrimSpace(line[5:]))
			}
			c.buffer = c.buffer[:0]
		}
	}
	return size, nil
}

func (c *usageCollector) parse(data []byte) {
	if bytes.Equal(data, []byte("[DONE]")) {
		c.terminal = true
		return
	}
	if len(data) == 0 {
		return
	}
	var env struct {
		Type    string          `json:"type"`
		Usage   json.RawMessage `json:"usage"`
		Message struct {
			Usage json.RawMessage `json:"usage"`
		} `json:"message"`
		Response struct {
			Usage json.RawMessage `json:"usage"`
		} `json:"response"`
		UsageMetadata json.RawMessage   `json:"usageMetadata"`
		Candidates    []geminiCandidate `json:"candidates"`
		Choices       []struct {
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if json.Unmarshal(data, &env) != nil {
		c.invalid = true
		return
	}
	if len(env.UsageMetadata) > 0 || len(env.Candidates) > 0 || env.PromptFeedback.BlockReason != "" {
		c.parseGemini(env.UsageMetadata, geminiFinished(env.Candidates) || env.PromptFeedback.BlockReason != "")
		return
	}
	for _, choice := range env.Choices {
		if choice.FinishReason != "" {
			c.finishSeen = true
			break
		}
	}
	if env.Type == "message_stop" || env.Type == "response.completed" {
		c.terminal = true
	}
	usage := env.Usage
	if len(env.Message.Usage) > 0 {
		usage = env.Message.Usage
	}
	if len(env.Response.Usage) > 0 {
		usage = env.Response.Usage
	}
	if len(usage) == 0 || bytes.Equal(usage, []byte("null")) {
		return
	}
	var u struct {
		Input         *int64 `json:"input_tokens"`
		Output        *int64 `json:"output_tokens"`
		Prompt        *int64 `json:"prompt_tokens"`
		Completion    *int64 `json:"completion_tokens"`
		Read          *int64 `json:"cache_read_input_tokens"`
		Created       *int64 `json:"cache_creation_input_tokens"`
		PromptDetails struct {
			Cached *int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		InputDetails struct {
			Cached *int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		Cost json.Number `json:"cost"`
	}
	if json.Unmarshal(usage, &u) != nil {
		c.invalid = true
		return
	}
	input, output := u.Input, u.Output
	if u.Prompt != nil {
		input = u.Prompt
	}
	if u.Completion != nil {
		output = u.Completion
	}
	if strings.HasPrefix(env.Type, "message_") || u.Read != nil || u.Created != nil {
		c.anthropic = true
	}
	if input != nil {
		c.hasInput = true
		c.uncached = *input
		c.InputTokens = *input
	}
	if output != nil {
		c.hasOutput = true
		c.OutputTokens = *output
	}
	cache := u.InputDetails.Cached
	if u.PromptDetails.Cached != nil {
		cache = u.PromptDetails.Cached
	}
	if cache != nil {
		c.CacheTokens = *cache
	}
	if u.Read != nil {
		c.CacheTokens = *u.Read
	}
	// Anthropic usage fields are cumulative and can be updated independently.
	// Retain the uncached count so later cache updates never add it twice.
	if u.Created != nil {
		c.created = *u.Created
		c.CacheWriteTokens = c.created
	}
	if c.anthropic {
		c.InputTokens = c.uncached
		for _, extra := range []int64{c.CacheTokens, c.created} {
			if extra < 0 || c.InputTokens > math.MaxInt64-extra {
				c.invalid = true
				return
			}
			c.InputTokens += extra
		}
	}
	if u.Cost != "" {
		c.ReportedCost = u.Cost
	}
	if input != nil || output != nil {
		c.seen = true
		c.reportedAt = c.received
	}
	if c.InputTokens < 0 || c.OutputTokens < 0 || c.CacheTokens < 0 || c.CacheTokens > c.InputTokens {
		c.invalid = true
	}
	if env.Type == "response.completed" && input != nil && output != nil && !c.invalid {
		c.responsesUsageComplete = true
	}
}

func (c *usageCollector) hasCompleteUsage() bool {
	return !c.invalid && c.seen && c.hasInput && c.hasOutput && (!c.streaming || c.terminal || c.finishSeen)
}

func (c *usageCollector) finish(complete bool) Usage {
	if !c.streaming && !c.invalid {
		c.parse(c.buffer)
	}
	c.Known = complete && c.hasCompleteUsage()
	c.buffer = nil
	return c.Usage
}

// result ends metering of a response the provider accepted (2xx). A stream
// that was cut off (complete is false) is marked Interrupted so the meter can
// estimate it: the provider stops generating when the stream is canceled, so
// the bytes seen bound the output. A non-streaming body arrives only after
// generation finished, so a cut one may hide any amount of output and is
// estimated only when it was read in full. A response that ended normally
// without usage stays unknown: that points at a provider or configuration
// problem an admin should see. Counts that fail validation are never
// estimated either, because they may hide a much larger charge.
func (c *usageCollector) result(complete bool) Usage {
	usage := c.finish(complete)
	if !complete && !c.invalid && (c.streaming || (c.hasInput && c.hasOutput)) {
		usage.Interrupted = true
		usage.InputReported = c.hasInput
		usage.UnreportedBytes = c.received - c.reportedAt
	}
	return usage
}

func newUsageCollector(contentType string) *usageCollector {
	return &usageCollector{streaming: strings.HasPrefix(strings.ToLower(contentType), "text/event-stream")}
}
