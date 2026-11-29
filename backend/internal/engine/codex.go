// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// ParseCodexStream decodes NDJSON output from `codex exec --json`.
func ParseCodexStream(ctx context.Context, r io.Reader) ([]Event, error) {
	var codex codexStream
	return scanNDJSON(ctx, "codex", r, codex.parseLine, nil)
}

// codexStream keeps the MCP calls of one turn that were already reported.
// Codex reports each MCP call as item.started and item.completed. A
// completion without a start must still report the call, because the
// request_secret card is created from the call event (ADR-0016).
type codexStream struct {
	mcpCalls map[string]bool
}

// codexMCPItem is an mcp_tool_call item. Codex 0.170 runs MCP tools inside
// its `exec` code-mode tool. The JSON stream never shows that wrapper, only
// one mcp_tool_call item per call the script actually made (ADR-0004).
type codexMCPItem struct {
	ID        string          `json:"id"`
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Status    string          `json:"status"`
	Result    *struct {
		Content json.RawMessage `json:"content"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (s *codexStream) parseLine(line []byte) ([]Event, error) {
	var env struct {
		Type      string          `json:"type"`
		SessionID string          `json:"thread_id"`
		Item      json.RawMessage `json:"item"`
		Usage     *struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
			CacheTokens  int64 `json:"cached_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return nil, err
	}

	var out []Event
	switch env.Type {
	case "thread.started", "turn.started":
		out = append(out, Event{Kind: EventKindStatus, Status: "thinking", SessionID: env.SessionID})
	case "item.started", "item.completed":
		items, err := s.parseItem(env.Type == "item.completed", env.Item)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	case "turn.completed":
		if env.Usage != nil {
			out = append(out, Event{
				Kind:         EventKindUsage,
				InputTokens:  env.Usage.InputTokens,
				OutputTokens: env.Usage.OutputTokens,
				CacheTokens:  env.Usage.CacheTokens,
			})
		}
		out = append(out, Event{Kind: EventKindStatus, Status: "idle"})
	}
	return out, nil
}

// parseItem decodes only the fields of the item's own type, so a new item
// type with differently typed fields cannot abort the turn (ADR-0004).
func (s *codexStream) parseItem(completed bool, raw json.RawMessage) ([]Event, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, err
	}
	switch head.Type {
	case "command_execution":
		var item struct {
			ID               string `json:"id"`
			Command          string `json:"command"`
			AggregatedOutput string `json:"aggregated_output"`
			ExitCode         int    `json:"exit_code"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		if !completed {
			inputJSON, _ := json.Marshal(map[string]string{"command": item.Command})
			return []Event{{Kind: EventKindToolCall, ToolID: item.ID, ToolName: "shell", ToolInput: inputJSON, Status: "action"}}, nil
		}
		return []Event{{Kind: EventKindToolResult, ToolID: item.ID, Text: item.AggregatedOutput, IsError: item.ExitCode != 0}}, nil
	case "agent_message":
		var item struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		if completed && item.Text != "" {
			return []Event{{Kind: EventKindTextDelta, Text: item.Text}}, nil
		}
	case "mcp_tool_call":
		return s.parseMCPItem(completed, raw)
	}
	return nil, nil
}

func (s *codexStream) parseMCPItem(completed bool, raw json.RawMessage) ([]Event, error) {
	var item codexMCPItem
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, err
	}
	// Without these fields the engine cannot tell which tool ran. Failing
	// the turn is safer than dropping a possible secret request silently.
	if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.Server) == "" || strings.TrimSpace(item.Tool) == "" {
		return nil, errors.New("codex mcp_tool_call item is missing id, server or tool")
	}
	var out []Event
	if !s.mcpCalls[item.ID] {
		if s.mcpCalls == nil {
			s.mcpCalls = map[string]bool{}
		}
		s.mcpCalls[item.ID] = true
		// Arguments stay as Codex sent them. A JSON string is not an MCP
		// argument object, and decoding it would treat a call the MCP
		// server rejected as a valid request.
		var input json.RawMessage
		if args := bytes.TrimSpace(item.Arguments); len(args) > 0 && !bytes.Equal(args, []byte("null")) {
			input = item.Arguments
		}
		// Same mcp__server__tool form as Claude and Pi, so tool-name
		// checks such as IsRequestSecretTool and isTeamTool apply unchanged.
		out = append(out, Event{
			Kind:      EventKindToolCall,
			ToolID:    item.ID,
			ToolName:  "mcp__" + item.Server + "__" + item.Tool,
			ToolInput: input,
			Status:    "action",
		})
	}
	if !completed {
		return out, nil
	}
	delete(s.mcpCalls, item.ID)
	result := Event{Kind: EventKindToolResult, ToolID: item.ID, IsError: item.Status == "failed" || item.Error != nil}
	if item.Error != nil {
		result.Text = item.Error.Message
	} else if item.Result != nil {
		content := bytes.TrimSpace(item.Result.Content)
		if len(content) > 0 && !bytes.Equal(content, []byte("null")) {
			if content[0] != '[' {
				return nil, errors.New("codex mcp_tool_call result content is not a block list")
			}
			// MCP content uses the same text and image blocks as Claude
			// tool results. Image data is skipped, not copied into chat.
			text, err := claudeBlockText(content)
			if err != nil {
				return nil, err
			}
			result.Text = text
		}
	}
	return append(out, result), nil
}
