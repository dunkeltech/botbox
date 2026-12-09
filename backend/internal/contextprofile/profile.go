// SPDX-License-Identifier: AGPL-3.0-only

// Package contextprofile measures what a model request spends its prompt on.
//
// The bot CLIs own their context: system prompt, tool schemas, history and
// compaction live inside the sandbox. Only the egress proxy sees the complete
// request, so it profiles each body before forwarding it. A profile holds
// sizes, counts and validated tool names. It never holds prompt text, JSON
// keys or other request values, so it can be stored and shown to chat members
// without exposing secrets or content that a guardrail would redact
// (ADR-0060).
package contextprofile

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// Version identifies the stored profile layout.
const Version = 1

// Wire protocols a profile can describe.
const (
	ProtocolAnthropicMessages = "anthropic_messages"
	ProtocolOpenAIChat        = "openai_chat"
	ProtocolOpenAIResponses   = "openai_responses"
	ProtocolGemini            = "gemini"
	ProtocolCloudCode         = "cloud_code"
	ProtocolUnknown           = "unknown"
)

// Categories of prompt content. Sizes are bytes of decoded text, except for
// tool definitions and tool call arguments, which the model reads as JSON.
const (
	CategorySystem            = "system"
	CategoryToolDefinitions   = "tool_definitions"
	CategoryUserMessages      = "user_messages"
	CategoryAssistantMessages = "assistant_messages"
	CategoryToolCalls         = "tool_calls"
	CategoryToolResults       = "tool_results"
	CategoryReasoning         = "reasoning"
	// CategoryImages holds the encoded size of images and files. Their token
	// cost comes from Images.EstimatedTokens, not from this byte count.
	CategoryImages = "images"
	CategoryOther  = "other"
)

// Categories lists every category in display order.
var Categories = []string{
	CategorySystem,
	CategoryToolDefinitions,
	CategoryUserMessages,
	CategoryAssistantMessages,
	CategoryToolCalls,
	CategoryToolResults,
	CategoryReasoning,
	CategoryImages,
	CategoryOther,
}

const (
	maxTools       = 64
	maxToolResults = 20
)

// Profile is the structural breakdown of one model request.
type Profile struct {
	Version      int              `json:"version"`
	Protocol     string           `json:"protocol"`
	BodyBytes    int64            `json:"body_bytes"`
	MessageCount int              `json:"message_count"`
	ToolCount    int              `json:"tool_count"`
	Categories   map[string]int64 `json:"categories"`
	// Tools are the largest tool definitions, largest first.
	Tools        []ToolSize `json:"tools,omitempty"`
	ToolsOmitted int        `json:"tools_omitted,omitempty"`
	// ToolResults aggregates tool output by tool name, largest first.
	ToolResults        []ToolResultSize `json:"tool_results,omitempty"`
	ToolResultsOmitted int              `json:"tool_results_omitted,omitempty"`
	Images             Images           `json:"images"`
	// ProviderState is true when the request points at context stored by the
	// provider (previous_response_id, cachedContent). The proxy cannot see
	// that part, so the breakdown misses it while usage still counts it.
	ProviderState bool `json:"provider_state,omitempty"`
}

// ToolSize is the size of one tool definition. An empty name means the
// name was missing or did not pass validation.
type ToolSize struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// ToolResultSize aggregates the results of one tool. An empty name means the
// call that produced the result is not part of the request.
type ToolResultSize struct {
	Name        string `json:"name"`
	Count       int    `json:"count"`
	Bytes       int64  `json:"bytes"`
	Images      int    `json:"images,omitempty"`
	ImageTokens int64  `json:"image_tokens,omitempty"`
}

// Images counts image and file inputs.
type Images struct {
	Count int `json:"count"`
	// EstimatedTokens covers the images whose dimensions could be read.
	EstimatedTokens int64 `json:"estimated_tokens"`
	// Unestimated counts files, remote URLs and unreadable images.
	Unestimated int `json:"unestimated"`
}

// Tool names are the only request values a profile keeps. The pattern admits
// the names CLIs and MCP servers generate and nothing that can carry prose.
var toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.:\-]{1,128}$`)

func toolName(name string) string {
	if toolNamePattern.MatchString(name) {
		return name
	}
	return ""
}

// Analyze profiles a request body sent to the upstream path. It never fails:
// a body it cannot parse yields an unknown protocol with only its size.
func Analyze(path string, body []byte) Profile {
	empty := Profile{Version: Version, Protocol: ProtocolUnknown, BodyBytes: int64(len(body)), Categories: map[string]int64{}}
	var top map[string]json.RawMessage
	if !decodeObject(body, &top) {
		return empty
	}
	var b *builder
	ok := false
	switch {
	case strings.HasSuffix(path, "/messages"):
		b = newBuilder(ProtocolAnthropicMessages, anthropicImages, len(body))
		ok = b.anthropic(top)
	case strings.HasSuffix(path, "/chat/completions"):
		b = newBuilder(ProtocolOpenAIChat, openAIImages, len(body))
		ok = b.openAIChat(top)
	case strings.HasSuffix(path, "/responses"):
		b = newBuilder(ProtocolOpenAIResponses, openAIImages, len(body))
		ok = b.openAIResponses(top)
	case strings.Contains(path, "v1internal:"):
		var request map[string]json.RawMessage
		if raw, found := top["request"]; found && decodeObject(raw, &request) {
			b = newBuilder(ProtocolCloudCode, geminiImages, len(body))
			ok = b.gemini(request)
		}
	case strings.Contains(path, ":generateContent") || strings.Contains(path, ":streamGenerateContent"):
		b = newBuilder(ProtocolGemini, geminiImages, len(body))
		ok = b.gemini(top)
	}
	if !ok {
		return empty
	}
	return b.finish()
}

type builder struct {
	profile   Profile
	images    imageFamily
	tools     []ToolSize
	callNames map[string]string
	results   map[string]*ToolResultSize
}

func newBuilder(protocol string, images imageFamily, size int) *builder {
	return &builder{
		profile: Profile{
			Version:    Version,
			Protocol:   protocol,
			BodyBytes:  int64(size),
			Categories: map[string]int64{},
		},
		images:    images,
		callNames: map[string]string{},
		results:   map[string]*ToolResultSize{},
	}
}

func (b *builder) add(category string, n int64) {
	if n > 0 {
		b.profile.Categories[category] += n
	}
}

func (b *builder) addTool(name string, raw json.RawMessage) {
	size := compactBytes(raw)
	b.profile.ToolCount++
	b.add(CategoryToolDefinitions, size)
	b.tools = append(b.tools, ToolSize{Name: toolName(name), Bytes: size})
}

// addCall records a tool call and remembers its name, so the matching result
// can be attributed to the same tool.
func (b *builder) addCall(id, name string, size int64) {
	b.add(CategoryToolCalls, size)
	if id != "" {
		b.callNames[id] = toolName(name)
	}
}

// result returns the aggregate for a tool result, looked up by call ID or,
// when the protocol names it directly, by tool name.
func (b *builder) result(id, name string) *ToolResultSize {
	if name == "" {
		name = b.callNames[id]
	}
	name = toolName(name)
	entry := b.results[name]
	if entry == nil {
		entry = &ToolResultSize{Name: name}
		b.results[name] = entry
	}
	return entry
}

func (b *builder) finish() Profile {
	p := b.profile
	sort.SliceStable(b.tools, func(i, j int) bool {
		if b.tools[i].Bytes != b.tools[j].Bytes {
			return b.tools[i].Bytes > b.tools[j].Bytes
		}
		return b.tools[i].Name < b.tools[j].Name
	})
	if len(b.tools) > maxTools {
		p.ToolsOmitted = len(b.tools) - maxTools
		b.tools = b.tools[:maxTools]
	}
	p.Tools = b.tools
	results := make([]ToolResultSize, 0, len(b.results))
	for _, entry := range b.results {
		results = append(results, *entry)
	}
	sort.Slice(results, func(i, j int) bool {
		left := results[i].Bytes + results[i].ImageTokens*4
		right := results[j].Bytes + results[j].ImageTokens*4
		if left != right {
			return left > right
		}
		return results[i].Name < results[j].Name
	})
	if len(results) > maxToolResults {
		p.ToolResultsOmitted = len(results) - maxToolResults
		results = results[:maxToolResults]
	}
	if len(results) > 0 {
		p.ToolResults = results
	}
	return p
}

func decodeObject(raw []byte, dst any) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{' && json.Unmarshal(raw, dst) == nil
}

func decodeArray(raw json.RawMessage) ([]json.RawMessage, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil, false
	}
	var items []json.RawMessage
	return items, json.Unmarshal(raw, &items) == nil
}

// decodeString returns the value of a JSON string. Other types are not text.
func decodeString(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var value string
	return value, json.Unmarshal(raw, &value) == nil
}

func stringField(fields map[string]json.RawMessage, names ...string) string {
	for _, name := range names {
		if value, ok := decodeString(fields[name]); ok {
			return value
		}
	}
	return ""
}

// compactBytes is the size the model reads for JSON it receives verbatim,
// such as tool schemas and call arguments.
func compactBytes(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var out bytes.Buffer
	if json.Compact(&out, raw) != nil {
		return int64(len(raw))
	}
	return int64(out.Len())
}

// argumentBytes measures call arguments that arrive either as a JSON string
// (OpenAI) or as an object (Anthropic, Gemini).
func argumentBytes(raw json.RawMessage) int64 {
	if value, ok := decodeString(raw); ok {
		return int64(len(value))
	}
	if string(bytes.TrimSpace(raw)) == "null" {
		return 0
	}
	return compactBytes(raw)
}

// textBytes sums the decoded string values of an arbitrary JSON value. It is
// the fallback for content shapes this package does not model.
func textBytes(raw json.RawMessage) int64 {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return 0
	}
	return walkStrings(value)
}

func walkStrings(value any) int64 {
	switch v := value.(type) {
	case string:
		return int64(len(v))
	case []any:
		var total int64
		for _, child := range v {
			total += walkStrings(child)
		}
		return total
	case map[string]any:
		var total int64
		for _, child := range v {
			total += walkStrings(child)
		}
		return total
	default:
		return 0
	}
}
