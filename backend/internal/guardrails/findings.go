// SPDX-License-Identifier: AGPL-3.0-only

package guardrails

import (
	"slices"
	"strconv"
)

const (
	maxGuardrailFindings = 32
	maxGuardrailPath     = 128
)

// GuardrailFinding identifies a matched rule and its location without text from the payload.
type GuardrailFinding struct {
	RuleSlug string `json:"ruleSlug"`
	Label    string `json:"label,omitempty"`
	Action   string `json:"action"`
	Path     string `json:"path,omitempty"`
	Source   string `json:"source,omitempty"`
}

type findingSet struct {
	items     []GuardrailFinding
	truncated bool
}

func (s *findingSet) add(finding GuardrailFinding) {
	if slices.Contains(s.items, finding) {
		return
	}
	if len(s.items) < maxGuardrailFindings {
		s.items = append(s.items, finding)
		return
	}
	s.truncated = true
	// Reserve room for the reason a call stopped even if earlier fields filled the list.
	for _, lower := range []string{ActionAudit, ActionRedact} {
		if finding.Action == lower {
			return
		}
		for i := len(s.items) - 1; i >= 0; i-- {
			if s.items[i].Action == lower {
				s.items[i] = finding
				return
			}
		}
	}
}

type findingLocation struct {
	path   string
	source string
}

// Paths use protocol keys only because arbitrary JSON keys can contain sensitive data.
func (l findingLocation) field(parentKey, key string) findingLocation {
	if l.path == "$" {
		switch key {
		case "instructions", "system", "systemInstruction":
			l.source = "system_instruction"
		case "tools":
			l.source = "tool_definition"
		}
	}
	switch parentKey {
	case "parts":
		switch key {
		case "functionResponse":
			l = l.withSource("tool_result")
		case "functionCall":
			l = l.withSource("tool_call")
		}
	case "messages", "message", "delta":
		if key == "function_call" || key == "tool_calls" {
			l = l.withSource("tool_call")
		}
	}
	switch key {
	case "arguments", "candidates", "choices", "completion", "content", "contents",
		"delta", "description", "function", "functionCall", "functionDeclarations",
		"functionResponse", "function_call", "input", "input_schema", "instructions",
		"message", "messages", "output", "output_text", "parameters", "parts", "prompt",
		"response", "system", "systemInstruction", "text", "tool_calls", "tools":
		return l.extend("." + key)
	default:
		return l.extend(".*")
	}
}

func (l findingLocation) index(index int) findingLocation {
	return l.extend("[" + strconv.Itoa(index) + "]")
}

func (l findingLocation) extend(segment string) findingLocation {
	if len(l.path) > maxGuardrailPath {
		return l
	}
	if len(l.path)+len(segment) > maxGuardrailPath {
		l.path += "…"
		return l
	}
	l.path += segment
	return l
}

func (l findingLocation) object(parentKey string, value map[string]any) findingLocation {
	switch parentKey {
	case "messages", "message", "input", "contents", "output":
		switch value["role"] {
		case "system", "developer":
			l = l.withSource("system_instruction")
		case "user":
			l = l.withSource("user_message")
		case "assistant", "model":
			l = l.withSource("assistant_message")
		case "tool", "function":
			l = l.withSource("tool_result")
		}
	}
	switch parentKey {
	case "content":
		switch value["type"] {
		case "tool_result":
			l = l.withSource("tool_result")
		case "tool_use":
			l = l.withSource("tool_call")
		}
	case "input", "output":
		switch value["type"] {
		case "function_call_output":
			l = l.withSource("tool_result")
		case "function_call":
			l = l.withSource("tool_call")
		}
	}
	return l
}

func (l findingLocation) withSource(source string) findingLocation {
	// A tool result or definition can contain JSON that resembles another message.
	// An identified enclosing source still describes where those fields came from.
	switch l.source {
	case "", "user_message", "assistant_message":
		l.source = source
	}
	return l
}
