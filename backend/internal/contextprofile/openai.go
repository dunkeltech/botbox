// SPDX-License-Identifier: AGPL-3.0-only

package contextprofile

import (
	"encoding/json"
	"strings"
)

// openAIChat profiles a Chat Completions request (Pi with OpenRouter or a
// workspace LLM endpoint, and OpenAI API keys).
func (b *builder) openAIChat(top map[string]json.RawMessage) bool {
	messages, ok := decodeArray(top["messages"])
	if !ok {
		return false
	}
	if !b.openAITools(top["tools"]) || !b.openAITools(top["functions"]) {
		return false
	}
	for _, raw := range messages {
		b.profile.MessageCount++
		var message map[string]json.RawMessage
		if !decodeObject(raw, &message) {
			b.add(CategoryOther, textBytes(raw))
			continue
		}
		switch role := stringField(message, "role"); role {
		case "system", "developer":
			b.openAIContent(CategorySystem, message["content"], nil)
		case "user":
			b.openAIContent(CategoryUserMessages, message["content"], nil)
		case "assistant":
			b.openAIContent(CategoryAssistantMessages, message["content"], nil)
			b.add(CategoryAssistantMessages, int64(len(stringField(message, "refusal"))))
			b.add(CategoryReasoning, int64(len(stringField(message, "reasoning_content", "reasoning"))))
			if details, found := message["reasoning_details"]; found {
				b.add(CategoryReasoning, textBytes(details))
			}
			if calls, ok := decodeArray(message["tool_calls"]); ok {
				for _, rawCall := range calls {
					b.openAIChatCall(rawCall)
				}
			}
			if legacy, found := message["function_call"]; found {
				var call map[string]json.RawMessage
				if decodeObject(legacy, &call) {
					name := stringField(call, "name")
					b.addCall("", name, int64(len(name))+argumentBytes(call["arguments"]))
				}
			}
		case "tool", "function":
			name := ""
			if role == "function" {
				name = stringField(message, "name")
			}
			entry := b.result(stringField(message, "tool_call_id"), name)
			entry.Count++
			b.openAIContent(CategoryToolResults, message["content"], entry)
		default:
			b.add(CategoryOther, textBytes(raw))
		}
	}
	return true
}

func (b *builder) openAIChatCall(raw json.RawMessage) {
	var call map[string]json.RawMessage
	if !decodeObject(raw, &call) {
		b.add(CategoryToolCalls, textBytes(raw))
		return
	}
	var function map[string]json.RawMessage
	if !decodeObject(call["function"], &function) && !decodeObject(call["custom"], &function) {
		b.add(CategoryToolCalls, textBytes(raw))
		return
	}
	name := stringField(function, "name")
	arguments := function["arguments"]
	if arguments == nil {
		arguments = function["input"]
	}
	b.addCall(stringField(call, "id"), name, int64(len(name))+argumentBytes(arguments))
}

// openAITools profiles Chat Completions tool definitions. Function tools nest
// their name; legacy functions and custom tools keep it at the top.
func (b *builder) openAITools(raw json.RawMessage) bool {
	if raw == nil {
		return true
	}
	items, ok := decodeArray(raw)
	if !ok {
		return false
	}
	for _, item := range items {
		var tool map[string]json.RawMessage
		if !decodeObject(item, &tool) {
			b.addTool("", item)
			continue
		}
		name := stringField(tool, "name")
		for _, nested := range []string{"function", "custom"} {
			var inner map[string]json.RawMessage
			if decodeObject(tool[nested], &inner) {
				name = stringField(inner, "name")
			}
		}
		if name == "" {
			name = stringField(tool, "type")
		}
		b.addTool(name, item)
	}
	return true
}

// openAIContent profiles a string or a list of content parts in either the
// Chat Completions or the Responses shape.
func (b *builder) openAIContent(category string, raw json.RawMessage, result *ToolResultSize) {
	if raw == nil {
		return
	}
	if text, ok := decodeString(raw); ok {
		b.add(category, int64(len(text)))
		if result != nil {
			result.Bytes += int64(len(text))
		}
		return
	}
	parts, ok := decodeArray(raw)
	if !ok {
		size := textBytes(raw)
		b.add(category, size)
		if result != nil {
			result.Bytes += size
		}
		return
	}
	for _, rawPart := range parts {
		var part map[string]json.RawMessage
		if !decodeObject(rawPart, &part) {
			b.add(CategoryOther, textBytes(rawPart))
			continue
		}
		var size int64
		switch stringField(part, "type") {
		case "text", "input_text", "output_text", "summary_text", "reasoning_text":
			size = int64(len(stringField(part, "text")))
		case "refusal":
			size = int64(len(stringField(part, "refusal")))
		case "image_url", "input_image":
			tokens := b.addImage(openAIImage(part))
			if result != nil {
				result.Images++
				result.ImageTokens += tokens
			}
			continue
		case "input_audio", "file", "input_file":
			b.addImage(openAIFile(part))
			if result != nil {
				result.Images++
			}
			continue
		default:
			size = textBytes(rawPart)
			b.add(CategoryOther, size)
			if result != nil {
				result.Bytes += size
			}
			continue
		}
		b.add(category, size)
		if result != nil {
			result.Bytes += size
		}
	}
}

// openAIImage reads an image part: Chat Completions nests the URL in an
// object, Responses puts it on the part.
func openAIImage(part map[string]json.RawMessage) imageInput {
	url := stringField(part, "image_url")
	detail := stringField(part, "detail")
	var nested map[string]json.RawMessage
	if decodeObject(part["image_url"], &nested) {
		url = stringField(nested, "url")
		detail = stringField(nested, "detail")
	}
	mediaType, data, ok := dataURL(url)
	if !ok || !strings.HasPrefix(mediaType, "image/") {
		return imageInput{detail: detail}
	}
	return imageInput{data: data, detail: detail}
}

func openAIFile(part map[string]json.RawMessage) imageInput {
	data := stringField(part, "file_data")
	var nested map[string]json.RawMessage
	for _, name := range []string{"file", "input_audio"} {
		if decodeObject(part[name], &nested) {
			data = stringField(nested, "file_data", "data")
		}
	}
	if _, payload, ok := dataURL(data); ok {
		data = payload
	}
	return imageInput{data: data, file: true}
}

// openAIResponses profiles a Responses API request (Codex).
func (b *builder) openAIResponses(top map[string]json.RawMessage) bool {
	if instructions, found := top["instructions"]; found {
		b.openAIContent(CategorySystem, instructions, nil)
	}
	if id := stringField(top, "previous_response_id"); id != "" {
		b.profile.ProviderState = true
	}
	if _, found := top["prompt"]; found {
		b.profile.ProviderState = true
	}
	if tools, found := top["tools"]; found {
		items, ok := decodeArray(tools)
		if !ok {
			return false
		}
		for _, item := range items {
			var tool map[string]json.RawMessage
			if !decodeObject(item, &tool) {
				b.addTool("", item)
				continue
			}
			name := stringField(tool, "name")
			if name == "" {
				name = stringField(tool, "type")
			}
			b.addTool(name, item)
		}
	}
	input := top["input"]
	if text, ok := decodeString(input); ok {
		b.profile.MessageCount++
		b.add(CategoryUserMessages, int64(len(text)))
		return true
	}
	items, ok := decodeArray(input)
	if !ok {
		return input == nil
	}
	for _, raw := range items {
		b.profile.MessageCount++
		var item map[string]json.RawMessage
		if !decodeObject(raw, &item) {
			b.add(CategoryOther, textBytes(raw))
			continue
		}
		b.responsesItem(item, raw)
	}
	return true
}

func (b *builder) responsesItem(item map[string]json.RawMessage, raw json.RawMessage) {
	kind := stringField(item, "type")
	switch {
	case kind == "message" || (kind == "" && item["role"] != nil):
		category := CategoryOther
		switch stringField(item, "role") {
		case "system", "developer":
			category = CategorySystem
		case "user":
			category = CategoryUserMessages
		case "assistant":
			category = CategoryAssistantMessages
		}
		b.openAIContent(category, item["content"], nil)
	case kind == "reasoning":
		b.openAIContent(CategoryReasoning, item["summary"], nil)
		b.openAIContent(CategoryReasoning, item["content"], nil)
		// Encrypted reasoning is opaque, but the provider decrypts it back
		// into context, so its size still shows where tokens go.
		b.add(CategoryReasoning, int64(len(stringField(item, "encrypted_content"))))
	case kind == "function_call" || kind == "custom_tool_call":
		name := stringField(item, "name")
		arguments := item["arguments"]
		if arguments == nil {
			arguments = item["input"]
		}
		b.addCall(stringField(item, "call_id"), name, int64(len(name))+argumentBytes(arguments))
	case kind == "item_reference":
		b.profile.ProviderState = true
	case strings.HasSuffix(kind, "_call_output"):
		entry := b.result(stringField(item, "call_id", "id"), "")
		entry.Count++
		b.openAIContent(CategoryToolResults, item["output"], entry)
	case strings.HasSuffix(kind, "_call"):
		// Built-in tools such as local_shell or computer name the tool by
		// their item type.
		size := textBytes(raw)
		if action, found := item["action"]; found {
			size = compactBytes(action)
		}
		b.addCall(stringField(item, "call_id", "id"), strings.TrimSuffix(kind, "_call"), size)
	default:
		b.add(CategoryOther, textBytes(raw))
	}
}
