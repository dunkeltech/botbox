// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	agentv1 "github.com/dunkeltech/botbox/backend/internal/gen/proto/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// piPlaceholderKey makes Pi treat the endpoint provider as usable. The egress
// proxy strips it and injects the real key, if any, outside the sandbox.
// #nosec G101 -- placeholder value, not a credential.
const piPlaceholderKey = "botbox-placeholder"

var piSessionID = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9_.-]{0,253}[a-zA-Z0-9])?$`)

// piEndpointModel describes the model of an openai-compatible bot. Pi has no
// catalog for workspace endpoints, so the agent declares the one saved model.
type piEndpointModel struct {
	id            string
	contextWindow int
	imageInput    bool
}

// piEndpointFromRequest validates the Pi provider fields of a CLI request and
// returns the endpoint model, or nil for OpenRouter.
func piEndpointFromRequest(req *agentv1.RunCLIRequest) (*piEndpointModel, error) {
	switch req.PiProvider {
	case "", "openrouter":
		if req.ContextWindow != 0 || req.ImageInput {
			return nil, status.Error(codes.InvalidArgument, "model settings require an openai-compatible Pi provider")
		}
		if req.PiProvider != "" && req.Cli != "pi" {
			return nil, status.Error(codes.InvalidArgument, "Pi provider requires Pi")
		}
		return nil, nil
	case bots.OpenAICompatibleProvider:
		if req.Cli != "pi" {
			return nil, status.Error(codes.InvalidArgument, "Pi provider requires Pi")
		}
		window := int(req.ContextWindow)
		if window == 0 {
			window = bots.DefaultEndpointContextWindow
		}
		if !bots.ValidEndpointContextWindow(window) {
			return nil, status.Error(codes.InvalidArgument, "invalid context window")
		}
		return &piEndpointModel{id: req.Model, contextWindow: window, imageInput: req.ImageInput}, nil
	default:
		return nil, status.Error(codes.InvalidArgument, "unsupported Pi provider")
	}
}

func piProviderID(endpoint *piEndpointModel) string {
	if endpoint != nil {
		return bots.OpenAICompatibleProvider
	}
	return "openrouter"
}

// piEndpointProvider configures Pi's openai-completions client for the
// egress proxy route. Pi detects server quirks from the base URL, which is
// always the proxy here, so the compat fields are set explicitly to what
// LM Studio, Ollama, llama.cpp and vLLM accept (checked against Pi 1.5.2).
func piEndpointProvider(proxy string, endpoint *piEndpointModel) map[string]any {
	input := []string{"text"}
	if endpoint.imageInput {
		input = append(input, "image")
	}
	return map[string]any{
		"baseUrl": strings.TrimRight(proxy, "/") + "/llm/" + bots.OpenAICompatibleProvider,
		"api":     "openai-completions",
		// Pi only offers models whose provider has a key; the proxy replaces it.
		"apiKey": piPlaceholderKey,
		"compat": map[string]any{
			"supportsStore":            false,
			"supportsDeveloperRole":    false,
			"supportsReasoningEffort":  false,
			"supportsUsageInStreaming": true,
			"maxTokensField":           "max_tokens",
		},
		"models": []map[string]any{{
			"id":            endpoint.id,
			"name":          endpoint.id,
			"contextWindow": endpoint.contextWindow,
			// Leave most of the window for the conversation and tool results.
			"maxTokens": min(16384, endpoint.contextWindow/4),
			"input":     input,
		}},
	}
}

func writePiConfig(dir, proxy string, slugs []string, endpoint *piEndpointModel) error {
	providers := map[string]any{
		"openrouter": map[string]string{"baseUrl": strings.TrimRight(proxy, "/") + "/llm/openrouter/v1"},
	}
	if endpoint != nil {
		// Only the bound endpoint is offered, so a fuzzy --model match cannot
		// fall back to OpenRouter's catalog.
		providers = map[string]any{bots.OpenAICompatibleProvider: piEndpointProvider(proxy, endpoint)}
	}
	models := map[string]any{"providers": providers}
	servers := map[string]map[string]string{}
	add := func(name, url string) {
		servers[name] = map[string]string{"url": url, "exposure": "direct"}
	}
	add("botbox-desktop", DesktopMCPURL)
	add("botbox-team", TeamMCPURL)
	add("botbox-memory", MemoryMCPURL)
	for _, slug := range slugs {
		add("mcp-"+slug, EgressMCPBaseURL+"/"+slug)
	}
	for name, value := range map[string]any{
		"models.json": models,
		"mcp.json":    map[string]any{"mcpServers": servers},
	} {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil { // #nosec G703 -- filenames and temporary directory are controlled by the agent
			return err
		}
	}
	return nil
}
