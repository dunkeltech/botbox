// SPDX-License-Identifier: AGPL-3.0-only

package mcpproxy

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/dunkeltech/botbox/backend/internal/knowledge"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/google/uuid"
)

// MemoryHandler exposes the tools for the bot's own knowledge base and for the
// shared one on the bot's private egress proxy. Both use one endpoint because
// every sandbox already knows it, so no new sandbox image is needed (ADR-0068).
// A turn ID selects work for the pinned identity and never changes that identity.
func MemoryHandler(svc memory.Service, shared knowledge.Service, workspaceID, botID uuid.UUID) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
		if err != nil {
			writeProxyRPCError(w, http.StatusBadRequest, nil, -32600, "invalid memory request body")
			return
		}
		var req rpcRequest
		if json.Unmarshal(raw, &req) != nil || req.JSONRPC != "2.0" || req.Method == "" {
			writeProxyRPCError(w, http.StatusOK, nil, -32600, "invalid JSON-RPC request")
			return
		}
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		switch req.Method {
		case "initialize":
			writeProxyRPCOK(w, req.ID, map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]string{"name": "botbox-memory", "version": "0.1.0"},
			})
		case "tools/list":
			writeProxyRPCOK(w, req.ID, map[string]any{"tools": append(memory.ToolDefinitions(true), knowledge.ToolDefinitions(true)...)})
		case "tools/call":
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			var args struct {
				TurnID uuid.UUID `json:"turn_id"`
			}
			if json.Unmarshal(req.Params, &params) != nil || json.Unmarshal(params.Arguments, &args) != nil || args.TurnID == uuid.Nil {
				writeProxyRPCError(w, http.StatusOK, req.ID, -32602, "a valid turn_id is required")
				return
			}
			scope := memory.ToolScope{WorkspaceID: workspaceID, BotID: botID, TurnID: args.TurnID}
			var text string
			var callErr error
			if knowledge.IsTool(params.Name) {
				text, callErr = shared.Call(r.Context(), scope, params.Name, params.Arguments)
				text = knowledge.ToolResult(text, callErr)
			} else {
				text, callErr = svc.Call(r.Context(), scope, params.Name, params.Arguments)
				text = memory.ToolResult(text, callErr)
			}
			writeProxyRPCOK(w, req.ID, map[string]any{
				"isError": callErr != nil,
				"content": []map[string]string{{"type": "text", "text": text}},
			})
		default:
			writeProxyRPCError(w, http.StatusOK, req.ID, -32601, "method not found")
		}
	})
}
