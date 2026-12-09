// SPDX-License-Identifier: AGPL-3.0-only

package contextprofile

import "encoding/json"

// anthropic profiles a Messages API request (Claude Code, and Pi through
// OpenRouter's Messages route).
func (b *builder) anthropic(top map[string]json.RawMessage) bool {
	messages, ok := decodeArray(top["messages"])
	if !ok {
		return false
	}
	if system, found := top["system"]; found {
		b.anthropicContent(CategorySystem, system, nil)
	}
	if tools, found := top["tools"]; found {
		items, ok := decodeArray(tools)
		if !ok {
			return false
		}
		for _, tool := range items {
			var fields map[string]json.RawMessage
			if !decodeObject(tool, &fields) {
				b.addTool("", tool)
				continue
			}
			b.addTool(stringField(fields, "name"), tool)
		}
	}
	for _, raw := range messages {
		b.profile.MessageCount++
		var message map[string]json.RawMessage
		if !decodeObject(raw, &message) {
			b.add(CategoryOther, textBytes(raw))
			continue
		}
		category := CategoryOther
		switch stringField(message, "role") {
		case "user":
			category = CategoryUserMessages
		case "assistant":
			category = CategoryAssistantMessages
		}
		b.anthropicContent(category, message["content"], nil)
	}
	return true
}

// anthropicContent profiles a string or a list of content blocks. Text goes
// to category; tool blocks, thinking and images go to their own categories.
// Inside a tool result, result receives the text and image totals.
func (b *builder) anthropicContent(category string, raw json.RawMessage, result *ToolResultSize) {
	if text, ok := decodeString(raw); ok {
		b.add(category, int64(len(text)))
		if result != nil {
			result.Bytes += int64(len(text))
		}
		return
	}
	blocks, ok := decodeArray(raw)
	if !ok {
		size := textBytes(raw)
		b.add(category, size)
		if result != nil {
			result.Bytes += size
		}
		return
	}
	for _, rawBlock := range blocks {
		var block map[string]json.RawMessage
		if !decodeObject(rawBlock, &block) {
			b.add(CategoryOther, textBytes(rawBlock))
			continue
		}
		kind := stringField(block, "type")
		switch kind {
		case "text":
			size := int64(len(stringField(block, "text")))
			b.add(category, size)
			if result != nil {
				result.Bytes += size
			}
		case "image", "document":
			tokens := b.addImage(anthropicSource(block["source"], kind == "document"))
			if result != nil {
				result.Images++
				result.ImageTokens += tokens
			}
		case "tool_use", "server_tool_use", "mcp_tool_use":
			name := stringField(block, "name")
			b.addCall(stringField(block, "id"), name, int64(len(name))+argumentBytes(block["input"]))
		case "tool_result", "mcp_tool_result", "web_search_tool_result", "web_fetch_tool_result", "code_execution_tool_result":
			entry := b.result(stringField(block, "tool_use_id"), "")
			entry.Count++
			b.anthropicContent(CategoryToolResults, block["content"], entry)
		case "thinking":
			b.add(CategoryReasoning, int64(len(stringField(block, "thinking"))))
		case "redacted_thinking":
			b.add(CategoryReasoning, int64(len(stringField(block, "data"))))
		default:
			size := textBytes(rawBlock)
			b.add(CategoryOther, size)
			if result != nil {
				result.Bytes += size
			}
		}
	}
}

func anthropicSource(raw json.RawMessage, document bool) imageInput {
	var source map[string]json.RawMessage
	if !decodeObject(raw, &source) {
		return imageInput{file: true}
	}
	if stringField(source, "type") != "base64" {
		return imageInput{file: document}
	}
	data := stringField(source, "data")
	if document {
		return imageInput{data: data, file: true}
	}
	return imageInput{data: data}
}
