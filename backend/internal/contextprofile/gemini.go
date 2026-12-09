// SPDX-License-Identifier: AGPL-3.0-only

package contextprofile

import (
	"encoding/json"
	"strings"
)

// Gemini accepts camelCase and snake_case field names, so each lookup lists both.

// gemini profiles a generateContent request (agy with an API key or Google
// Cloud, and the request nested in native Cloud Code calls).
func (b *builder) gemini(top map[string]json.RawMessage) bool {
	contents, ok := decodeArray(field(top, "contents"))
	if !ok {
		return false
	}
	if stringField(top, "cachedContent", "cached_content") != "" {
		b.profile.ProviderState = true
	}
	if system := field(top, "systemInstruction", "system_instruction"); system != nil {
		b.geminiContent(CategorySystem, system)
	}
	if tools := field(top, "tools"); tools != nil {
		items, ok := decodeArray(tools)
		if !ok {
			return false
		}
		for _, item := range items {
			b.geminiTool(item)
		}
	}
	for _, raw := range contents {
		b.profile.MessageCount++
		var content map[string]json.RawMessage
		if !decodeObject(raw, &content) {
			b.add(CategoryOther, textBytes(raw))
			continue
		}
		category := CategoryOther
		switch stringField(content, "role") {
		case "user", "":
			category = CategoryUserMessages
		case "model":
			category = CategoryAssistantMessages
		case "function":
			category = CategoryToolResults
		}
		b.geminiContent(category, raw)
	}
	return true
}

// builtinGeminiTools names the provider tools, which are keyed by type
// rather than carrying a name. A slice keeps the match deterministic.
var builtinGeminiTools = []struct{ key, name string }{
	{"googleSearch", "google_search"},
	{"google_search", "google_search"},
	{"googleSearchRetrieval", "google_search_retrieval"},
	{"codeExecution", "code_execution"},
	{"code_execution", "code_execution"},
	{"urlContext", "url_context"},
	{"url_context", "url_context"},
}

func (b *builder) geminiTool(raw json.RawMessage) {
	var tool map[string]json.RawMessage
	if !decodeObject(raw, &tool) {
		b.addTool("", raw)
		return
	}
	declarations, ok := decodeArray(field(tool, "functionDeclarations", "function_declarations"))
	if ok {
		for _, declaration := range declarations {
			var fields map[string]json.RawMessage
			_ = decodeObject(declaration, &fields)
			b.addTool(stringField(fields, "name"), declaration)
		}
		return
	}
	for _, builtin := range builtinGeminiTools {
		if _, found := tool[builtin.key]; found {
			b.addTool(builtin.name, raw)
			return
		}
	}
	b.addTool("", raw)
}

// geminiContent profiles the parts of one Content object.
func (b *builder) geminiContent(category string, raw json.RawMessage) {
	var content map[string]json.RawMessage
	if !decodeObject(raw, &content) {
		b.add(category, textBytes(raw))
		return
	}
	parts, ok := decodeArray(field(content, "parts"))
	if !ok {
		b.add(category, textBytes(field(content, "parts")))
		return
	}
	for _, rawPart := range parts {
		var part map[string]json.RawMessage
		if !decodeObject(rawPart, &part) {
			b.add(CategoryOther, textBytes(rawPart))
			continue
		}
		b.geminiPart(category, part, rawPart)
	}
}

func (b *builder) geminiPart(category string, part map[string]json.RawMessage, raw json.RawMessage) {
	if text, ok := decodeString(part["text"]); ok {
		if string(part["thought"]) == "true" {
			b.add(CategoryReasoning, int64(len(text)))
			return
		}
		b.add(category, int64(len(text)))
		return
	}
	if inline := field(part, "inlineData", "inline_data"); inline != nil {
		var blob map[string]json.RawMessage
		_ = decodeObject(inline, &blob)
		mediaType := stringField(blob, "mimeType", "mime_type")
		b.addImage(imageInput{data: stringField(blob, "data"), file: !strings.HasPrefix(mediaType, "image/")})
		return
	}
	if field(part, "fileData", "file_data") != nil {
		b.addImage(imageInput{file: true})
		return
	}
	if call := field(part, "functionCall", "function_call"); call != nil {
		var fields map[string]json.RawMessage
		_ = decodeObject(call, &fields)
		name := stringField(fields, "name")
		b.addCall(stringField(fields, "id"), name, int64(len(name))+argumentBytes(fields["args"]))
		return
	}
	if response := field(part, "functionResponse", "function_response"); response != nil {
		var fields map[string]json.RawMessage
		_ = decodeObject(response, &fields)
		entry := b.result(stringField(fields, "id"), stringField(fields, "name"))
		entry.Count++
		size := argumentBytes(fields["response"])
		entry.Bytes += size
		b.add(CategoryToolResults, size)
		if parts, ok := decodeArray(fields["parts"]); ok {
			for _, rawPart := range parts {
				var nested map[string]json.RawMessage
				if !decodeObject(rawPart, &nested) {
					continue
				}
				if inline := field(nested, "inlineData", "inline_data"); inline != nil {
					var blob map[string]json.RawMessage
					_ = decodeObject(inline, &blob)
					entry.Images++
					entry.ImageTokens += b.addImage(imageInput{data: stringField(blob, "data")})
				}
			}
		}
		return
	}
	if code := field(part, "executableCode", "executable_code"); code != nil {
		b.addCall("", "code_execution", textBytes(code))
		return
	}
	if result := field(part, "codeExecutionResult", "code_execution_result"); result != nil {
		entry := b.result("", "code_execution")
		entry.Count++
		size := textBytes(result)
		entry.Bytes += size
		b.add(CategoryToolResults, size)
		return
	}
	// A thought signature is an opaque handle, not prompt text.
	if field(part, "thoughtSignature", "thought_signature") != nil && len(part) == 1 {
		return
	}
	b.add(CategoryOther, textBytes(raw))
}

func field(fields map[string]json.RawMessage, names ...string) json.RawMessage {
	for _, name := range names {
		if value, found := fields[name]; found {
			return value
		}
	}
	return nil
}
