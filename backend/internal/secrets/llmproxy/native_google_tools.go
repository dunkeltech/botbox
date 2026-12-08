// SPDX-License-Identifier: AGPL-3.0-only

package llmproxy

import (
	"bytes"
	"encoding/json"
)

const callMCPToolName = "call_mcp_tool"

func nativeMCPDeclarations(raw []byte, tools map[string]func(json.RawMessage) error) (json.RawMessage, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	var groups []struct {
		Functions []json.RawMessage `json:"functionDeclarations"`
	}
	if json.Unmarshal(raw, &groups) != nil {
		return nil, false
	}
	var declared []json.RawMessage
	seen := make(map[string]bool)
	for _, group := range groups {
		for _, raw := range group.Functions {
			var function struct {
				Name string `json:"name"`
			}
			if !decodeJSONObject(raw, &function) {
				return nil, false
			}
			allowed := tools[function.Name] != nil || (len(tools) > 0 && function.Name == callMCPToolName)
			if !allowed {
				continue
			}
			if seen[function.Name] {
				return nil, false
			}
			seen[function.Name] = true
			declared = append(declared, raw)
		}
	}
	if len(declared) == 0 {
		return nil, true
	}
	// Only work sandbox tools reach the model. Native file, shell, and web
	// capabilities stay out of the credential-bearing runtime.
	safe, err := json.Marshal([]map[string][]json.RawMessage{{"functionDeclarations": declared}})
	return safe, err == nil
}

func validNativeMCPCall(value any, tools map[string]func(json.RawMessage) error) bool {
	call, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for key := range call {
		if key != "name" && key != "id" && key != "args" {
			return false
		}
	}
	if id, present := call["id"]; present {
		text, ok := id.(string)
		if !ok || len(text) > 256 {
			return false
		}
	}
	name, _ := call["name"].(string)
	var payload json.RawMessage
	if args, present := call["args"]; present {
		data, err := json.Marshal(args)
		if err != nil {
			return false
		}
		payload = data
	}
	if validate := tools[name]; validate != nil {
		return validate(payload) == nil
	}
	if name == callMCPToolName && len(tools) > 0 {
		return validWrappedMCPCall(payload, tools)
	}
	return false
}

func validWrappedMCPCall(raw json.RawMessage, tools map[string]func(json.RawMessage) error) bool {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return false
	}
	for key := range fields {
		if key != "ServerName" && key != "ToolName" && key != "Arguments" {
			return false
		}
	}
	var serverName, toolName string
	if json.Unmarshal(fields["ServerName"], &serverName) != nil || serverName == "" ||
		json.Unmarshal(fields["ToolName"], &toolName) != nil || toolName == "" {
		return false
	}
	validate := tools["mcp_"+serverName+"_"+toolName]
	if validate == nil {
		return false
	}
	args := json.RawMessage("{}")
	if rawArgs, ok := fields["Arguments"]; ok {
		trimmed := bytes.TrimSpace(rawArgs)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return false
		}
		args = trimmed
	}
	return validate(args) == nil
}
