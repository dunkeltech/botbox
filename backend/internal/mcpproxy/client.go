// SPDX-License-Identifier: AGPL-3.0-only

package mcpproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/llmendpoints"
	"github.com/dunkeltech/botbox/backend/internal/netguard"
)

const (
	// MaxResponseBytes caps upstream MCP JSON-RPC payloads to prevent memory exhaustion.
	MaxResponseBytes = 2 << 20
	// DefaultRequestTimeout bounds upstream MCP discovery and tool execution calls.
	DefaultRequestTimeout = 30 * time.Second
	maxDiscoveryPages     = 10
)

// UpstreamClientOptions configures SSRF-safe upstream dialing, control-plane
// exclusions, and container-to-host loopback translation for MCP servers.
type UpstreamClientOptions struct {
	Resolver      netguard.Resolver
	ControlPlane  []netguard.HostPort
	LoopbackAlias string
	Timeout       time.Duration
}

// UpstreamClient sends SSRF-safe Streamable HTTP JSON-RPC 2.0 requests to registered MCP servers.
type UpstreamClient struct {
	HTTPClient    *http.Client
	Timeout       time.Duration
	publicClient  *http.Client
	privateClient *http.Client
	loopbackAlias string
}

// UpstreamCallResult contains normalized content returned by an upstream tools/call invocation.
type UpstreamCallResult struct {
	Result  json.RawMessage
	IsError bool
	Text    string
}

// NewUpstreamClient builds an UpstreamClient with default resolver and no loopback rewrite.
func NewUpstreamClient() *UpstreamClient {
	return NewUpstreamClientWithOptions(UpstreamClientOptions{})
}

// NewUpstreamClientWithOptions builds an UpstreamClient with dual dialing policies:
// public hosts dial strictly via netguard.DialPublic over HTTPS:443, while local
// and private hosts dial via netguard.DialPrivateEndpoint with control-plane exclusions.
func NewUpstreamClientWithOptions(opts UpstreamClientOptions) *UpstreamClient {
	resolver := opts.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	deny := slices.Clone(opts.ControlPlane)
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	redirectErr := func(*http.Request, []*http.Request) error {
		return errors.New("upstream redirects are disallowed")
	}

	publicClient := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return netguard.DialPublic(ctx, resolver, dialer.DialContext, network, addr)
			},
			TLSHandshakeTimeout: 10 * time.Second,
		},
		CheckRedirect: redirectErr,
	}

	privateClient := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return netguard.DialPrivateEndpoint(ctx, resolver, dialer.DialContext, network, addr, deny)
			},
			TLSHandshakeTimeout: 10 * time.Second,
		},
		CheckRedirect: redirectErr,
	}

	return &UpstreamClient{
		Timeout:       timeout,
		HTTPClient:    publicClient,
		publicClient:  publicClient,
		privateClient: privateClient,
		loopbackAlias: strings.TrimSpace(opts.LoopbackAlias),
	}
}

// BuildAuthHeader formats the outbound authentication header from a server auth scheme and decrypted secret.
func BuildAuthHeader(scheme, headerName, username, secretValue string) (name, value string, err error) {
	switch scheme {
	case "", "none":
		return "", "", nil
	case "bearer":
		if strings.TrimSpace(secretValue) == "" {
			return "", "", errors.New("missing bearer token")
		}
		if strings.TrimSpace(headerName) == "" {
			headerName = "Authorization"
		}
		return headerName, "Bearer " + secretValue, nil
	case "header":
		if strings.TrimSpace(headerName) == "" || strings.TrimSpace(secretValue) == "" {
			return "", "", errors.New("missing header name or secret value")
		}
		return headerName, secretValue, nil
	case "basic":
		if strings.TrimSpace(username) == "" || strings.TrimSpace(secretValue) == "" {
			return "", "", errors.New("missing basic username or secret value")
		}
		if strings.TrimSpace(headerName) == "" {
			headerName = "Authorization"
		}
		encoded := base64.StdEncoding.EncodeToString([]byte(username + ":" + secretValue))
		return headerName, "Basic " + encoded, nil
	default:
		return "", "", fmt.Errorf("unsupported auth scheme %q", scheme)
	}
}

type jsonRPCEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// DiscoverTools performs MCP initialize + paginated tools/list against endpointURL.
func (c *UpstreamClient) DiscoverTools(ctx context.Context, endpointURL, authHeaderName, authHeaderValue, secretRaw string) ([]ToolDef, error) {
	initParams := map[string]any{
		"protocolVersion": "2025-03-26",
		"capabilities":    map[string]any{},
		"clientInfo": map[string]string{
			"name":    "botbox-mcp-proxy",
			"version": "0.1.0",
		},
	}
	sessionID, _, err := c.postRPC(ctx, endpointURL, authHeaderName, authHeaderValue, "", jsonRPCEnvelope{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params:  initParams,
	})
	if err != nil {
		return nil, scrubError(err, authHeaderValue, secretRaw)
	}

	// Best-effort initialized notification per MCP Streamable HTTP lifecycle.
	_, _, _ = c.postRPC(ctx, endpointURL, authHeaderName, authHeaderValue, sessionID, jsonRPCEnvelope{
		JSONRPC: "2.0",
		Method:  "notifications/initialized",
	})

	collected := make([]ToolDef, 0)
	cursor := ""
	for page := 0; page < maxDiscoveryPages; page++ {
		var params any
		if cursor != "" {
			params = map[string]string{"cursor": cursor}
		} else {
			params = map[string]any{}
		}
		nextSession, rawResult, listErr := c.postRPC(ctx, endpointURL, authHeaderName, authHeaderValue, sessionID, jsonRPCEnvelope{
			JSONRPC: "2.0",
			ID:      page + 2,
			Method:  "tools/list",
			Params:  params,
		})
		if listErr != nil {
			return nil, scrubError(listErr, authHeaderValue, secretRaw)
		}
		if nextSession != "" {
			sessionID = nextSession
		}
		var pageOut struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(rawResult, &pageOut); err != nil {
			return nil, errors.New("upstream tools/list returned malformed JSON")
		}
		for _, item := range pageOut.Tools {
			collected = append(collected, ToolDef{
				ToolName:    item.Name,
				Description: item.Description,
				InputSchema: item.InputSchema,
			})
			if len(collected) > MaxToolsPerServer {
				return nil, fmt.Errorf("upstream server exceeds %d tool limit", MaxToolsPerServer)
			}
		}
		if pageOut.NextCursor == "" || pageOut.NextCursor == cursor {
			break
		}
		cursor = pageOut.NextCursor
	}

	return NormalizeToolDefinitions(collected)
}

// CallUpstreamTool executes one JSON-RPC tools/call request and scrubs any credential reflections.
func (c *UpstreamClient) CallUpstreamTool(
	ctx context.Context,
	endpointURL, authHeaderName, authHeaderValue, secretRaw, toolName string,
	arguments json.RawMessage,
) (*UpstreamCallResult, error) {
	if len(arguments) == 0 {
		arguments = json.RawMessage(`{}`)
	}
	_, rawResult, err := c.postRPC(ctx, endpointURL, authHeaderName, authHeaderValue, "", jsonRPCEnvelope{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "tools/call",
		Params: map[string]any{
			"name":      toolName,
			"arguments": json.RawMessage(arguments),
		},
	})
	if err != nil {
		return nil, scrubError(err, authHeaderValue, secretRaw)
	}

	redact := credentialRedactor(authHeaderValue, secretRaw)
	scrubbed := rawResult
	if redact != nil && len(rawResult) > 0 {
		// Redact decoded values so JSON escaping cannot hide a reflected token.
		dec := json.NewDecoder(bytes.NewReader(rawResult))
		dec.UseNumber()
		var result any
		if err := dec.Decode(&result); err != nil {
			return nil, errors.New("upstream MCP tool returned malformed JSON")
		}
		result, err = redactJSON(result, redact)
		if err != nil {
			return nil, err
		}
		scrubbed, err = json.Marshal(result)
		if err != nil {
			return nil, errors.New("failed to encode MCP tool result")
		}
		if len(scrubbed) > MaxResponseBytes {
			return nil, fmt.Errorf("upstream MCP tool result exceeds %d byte limit after redaction", MaxResponseBytes)
		}
	}
	var parsed struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	text := string(scrubbed)
	isErr := false
	if json.Unmarshal(rawResult, &parsed) == nil {
		isErr = parsed.IsError
		parts := make([]string, 0, len(parsed.Content))
		for _, item := range parsed.Content {
			if item.Text == "" {
				continue
			}
			if redact != nil {
				item.Text = redact.Replace(item.Text)
			}
			parts = append(parts, item.Text)
		}
		if len(parts) > 0 {
			text = strings.Join(parts, "\n")
		}
	}
	return &UpstreamCallResult{
		Result:  scrubbed,
		IsError: isErr,
		Text:    text,
	}, nil
}

func (c *UpstreamClient) clientForTarget(parsed *url.URL, isLocal bool) (*http.Client, error) {
	if !isLocal {
		if !strings.EqualFold(parsed.Scheme, "https") || (parsed.Port() != "" && parsed.Port() != "443") {
			return nil, errors.New("public MCP servers must use https on port 443")
		}
	}
	if c != nil && c.privateClient == nil && c.publicClient == nil && c.HTTPClient != nil {
		return c.HTTPClient, nil
	}
	base := c
	if base == nil || (base.privateClient == nil && base.publicClient == nil) {
		base = NewUpstreamClient()
	}
	if isLocal {
		return base.privateClient, nil
	}
	return base.publicClient, nil
}

func (c *UpstreamClient) postRPC(
	ctx context.Context,
	endpointURL, authHeaderName, authHeaderValue, sessionID string,
	payload jsonRPCEnvelope,
) (string, json.RawMessage, error) {
	timeout := DefaultRequestTimeout
	if c != nil && c.Timeout > 0 {
		timeout = c.Timeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	parsed, err := url.Parse(endpointURL)
	if err != nil || parsed.Hostname() == "" {
		return "", nil, errors.New("invalid MCP endpoint URL")
	}
	isLocal := IsLocalOrPrivateHost(parsed.Hostname())
	client, err := c.clientForTarget(parsed, isLocal)
	if err != nil {
		return "", nil, err
	}

	targetURL := endpointURL
	overrideHost := ""
	if isLocal && c != nil && c.loopbackAlias != "" && llmendpoints.IsLoopbackHost(parsed.Hostname()) {
		targetURL = llmendpoints.TranslateLoopback(endpointURL, c.loopbackAlias)
		if strings.EqualFold(parsed.Scheme, "http") {
			// Preserve the registered Host header (e.g. localhost:8080) so local MCP
			// servers with DNS-rebinding Host validation accept container traffic.
			overrideHost = parsed.Host
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", nil, err
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(body)) //nolint:gosec // validated MCP endpoint dialed via netguard
	if err != nil {
		return "", nil, err
	}
	if overrideHost != "" {
		req.Host = overrideHost
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	if authHeaderName != "" && authHeaderValue != "" {
		req.Header.Set(authHeaderName, authHeaderValue)
	}

	resp, err := client.Do(req) //nolint:gosec // validated MCP endpoint dialed via netguard
	if err != nil {
		return "", nil, fmt.Errorf("upstream MCP request failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // best-effort close

	nextSession := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id"))
	limited := io.LimitReader(resp.Body, MaxResponseBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return "", nil, fmt.Errorf("read upstream MCP response: %w", err)
	}
	if len(raw) > MaxResponseBytes {
		return "", nil, fmt.Errorf("upstream MCP response exceeds %d byte limit", MaxResponseBytes)
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nextSession, nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, fmt.Errorf("upstream MCP server returned HTTP %d", resp.StatusCode)
	}
	if payload.ID == nil {
		return nextSession, nil, nil
	}

	msgBytes := raw
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		extracted, sseErr := extractJSONRPCFromSSE(raw)
		if sseErr != nil {
			return "", nil, sseErr
		}
		msgBytes = extracted
	}

	var rpcResp jsonRPCEnvelope
	if err := json.Unmarshal(msgBytes, &rpcResp); err != nil {
		return "", nil, errors.New("upstream MCP server returned invalid JSON-RPC")
	}
	if rpcResp.Error != nil {
		return "", nil, fmt.Errorf("upstream MCP error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return nextSession, rpcResp.Result, nil
}

func extractJSONRPCFromSSE(raw []byte) ([]byte, error) {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), MaxResponseBytes)
	var dataLines []string
	var lastJSON []byte
	flush := func() {
		if len(dataLines) == 0 {
			return
		}
		candidate := bytes.TrimSpace([]byte(strings.Join(dataLines, "\n")))
		dataLines = nil
		if len(candidate) > 0 && json.Valid(candidate) {
			lastJSON = candidate
		}
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			flush()
			continue
		}
		if payload, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimSpace(payload))
		}
	}
	flush()
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(lastJSON) == 0 {
		return nil, errors.New("upstream SSE stream contained no JSON-RPC payload")
	}
	return lastJSON, nil
}

func credentialRedactor(header, secret string) *strings.Replacer {
	values := []string{header, strings.TrimSpace(header)}
	if basic, ok := strings.CutPrefix(header, "Basic "); ok {
		values = append(values, basic)
	}
	values = append(values, secret, strings.TrimSpace(secret))
	var pairs []string
	for _, value := range values {
		if value != "" {
			pairs = append(pairs, value, "[REDACTED]")
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	return strings.NewReplacer(pairs...)
}

func redactJSON(value any, redact *strings.Replacer) (any, error) {
	switch v := value.(type) {
	case string:
		return redact.Replace(v), nil
	case json.Number:
		if redacted := redact.Replace(v.String()); redacted != v.String() {
			return redacted, nil
		}
	case map[string]any:
		redacted := make(map[string]any, len(v))
		for key, item := range v {
			safeKey := redact.Replace(key)
			if _, exists := redacted[safeKey]; exists {
				return nil, errors.New("redacting MCP tool result creates a duplicate JSON key")
			}
			safeItem, err := redactJSON(item, redact)
			if err != nil {
				return nil, err
			}
			redacted[safeKey] = safeItem
		}
		return redacted, nil
	case []any:
		for i, item := range v {
			safeItem, err := redactJSON(item, redact)
			if err != nil {
				return nil, err
			}
			v[i] = safeItem
		}
	}
	return value, nil
}

func scrubError(err error, header, secret string) error {
	if err != nil {
		if redact := credentialRedactor(header, secret); redact != nil {
			return errors.New(redact.Replace(err.Error()))
		}
	}
	return err
}
