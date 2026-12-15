// SPDX-License-Identifier: AGPL-3.0-only

// Package mcpproxy implements control-plane MCP server discovery, credential
// injection, per-bot command policy enforcement (allow/ask/deny), and audit logging.
package mcpproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/egresspolicy"
	"github.com/dunkeltech/botbox/backend/internal/netguard"
)

const (
	// MaxToolsPerServer bounds cached tool catalogs per registered MCP server.
	MaxToolsPerServer = 200
	// MaxToolSchemaBytes bounds each tool's serialized JSON inputSchema.
	MaxToolSchemaBytes = 64 << 10
	// MaxToolDescriptionBytes bounds each tool description stored in Postgres.
	MaxToolDescriptionBytes = 4096
)

var (
	slugRegex         = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}[a-z0-9]$`)
	toolNameRegex     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	endpointHostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	endpointPathChars = regexp.MustCompile(`^[A-Za-z0-9._~/%-]*$`)
	cgnatPrefix       = netip.MustParsePrefix("100.64.0.0/10")
)

// ToolDef represents a validated MCP tool entry discovered from or registered for a server.
type ToolDef struct {
	ToolName    string          `json:"toolName"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ValidateSlug checks and normalizes a workspace-unique MCP server slug.
func ValidateSlug(raw string) (string, bool) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if !slugRegex.MatchString(slug) {
		return "", false
	}
	return slug, true
}

// ValidateToolName checks a single MCP tool identifier.
func ValidateToolName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if !toolNameRegex.MatchString(name) {
		return "", false
	}
	return name, true
}

// FormatPrefixedToolName builds the unambiguous aggregated tool identifier for a server and tool.
// Because server slugs allow only [a-z0-9-], "__" cannot appear inside a slug.
func FormatPrefixedToolName(slug, toolName string) string {
	return "mcp__" + slug + "__" + toolName
}

// ParsePrefixedToolName splits an aggregated tool identifier into server slug and tool name.
func ParsePrefixedToolName(name string) (slug, toolName string, ok bool) {
	rest, hasPrefix := strings.CutPrefix(name, "mcp__")
	if !hasPrefix {
		return "", "", false
	}
	rawSlug, rawTool, found := strings.Cut(rest, "__")
	if !found {
		return "", "", false
	}
	validSlug, okSlug := ValidateSlug(rawSlug)
	validTool, okTool := ValidateToolName(rawTool)
	if !okSlug || !okTool {
		return "", "", false
	}
	return validSlug, validTool, true
}

// IsLocalOrPrivateHost reports whether host names a local, loopback, Docker/k8s,
// private-network, or CGNAT MCP server target rather than a public internet host.
func IsLocalOrPrivateHost(host string) bool {
	h := strings.TrimSuffix(strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]"), ".")
	if h == "" {
		return false
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		if ip.Zone() != "" || !netguard.EndpointAddressAllowed(ip) {
			return false
		}
		unmapped := ip.Unmap()
		return unmapped.IsLoopback() || unmapped.IsPrivate() || cgnatPrefix.Contains(unmapped)
	}
	if !validEndpointHostname(h) {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if h == "host.docker.internal" || h == "gateway.docker.internal" {
		return true
	}
	if !strings.Contains(h, ".") {
		return true
	}
	for _, suffix := range []string{".local", ".internal", ".lan", ".home.arpa", ".localdomain"} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return false
}

func validEndpointHostname(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !endpointHostLabel.MatchString(label) {
			return false
		}
	}
	// An all-numeric last label is an IP literal in disguise (for example 2130706433).
	if _, err := strconv.Atoi(labels[len(labels)-1]); err == nil {
		return false
	}
	return true
}

// ValidateEndpointURL enforces strict HTTPS port-443 endpoints for public hosts
// while permitting http/https and custom ports for local or private MCP targets.
func ValidateEndpointURL(raw string) (canonicalURL string, host string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 512 || strings.ContainsAny(trimmed, " \t\r\n\x00\\#?") {
		return "", "", errors.New("endpointUrl must be a valid URL (max 512 chars) without query parameters or fragments")
	}
	parsed, parseErr := url.Parse(trimmed)
	if parseErr != nil || parsed.Opaque != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", "", errors.New("endpointUrl must be a valid URL without credentials, query parameters, or fragments")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", errors.New("endpointUrl must use http or https")
	}
	if strings.HasSuffix(parsed.Host, ":") {
		return "", "", errors.New("endpointUrl port is invalid")
	}
	port := parsed.Port()
	if port != "" {
		n, convErr := strconv.Atoi(port)
		if convErr != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return "", "", errors.New("endpointUrl port is invalid")
		}
	}

	rawHost := strings.ToLower(parsed.Hostname())
	if rawHost == "" || strings.ContainsAny(rawHost, " /\\*?@") {
		return "", "", errors.New("invalid target host")
	}
	if ip, ipErr := netip.ParseAddr(rawHost); ipErr == nil {
		if ip.Zone() != "" {
			return "", "", errors.New("invalid target host")
		}
		if !netguard.EndpointAddressAllowed(ip) {
			return "", "", errors.New("target IP address is not allowed")
		}
		unmapped := ip.Unmap()
		host = unmapped.String()
		if !IsLocalOrPrivateHost(host) {
			return "", "", errors.New("raw public IP targets are not allowed")
		}
	} else {
		host = strings.TrimSuffix(rawHost, ".")
		if !validEndpointHostname(host) {
			return "", "", errors.New("invalid target host")
		}
	}

	isLocal := IsLocalOrPrivateHost(host)
	if !isLocal {
		if scheme != "https" {
			return "", "", errors.New("only https targets are allowed for public hosts")
		}
		if port != "" && port != "443" {
			return "", "", errors.New("non-443 ports are only allowed for local or private hosts")
		}
		normHost, ok := egresspolicy.NormalizeAndValidateHost(host)
		if !ok || strings.HasPrefix(normHost, "*.") {
			return "", "", errors.New("endpointUrl host must be a valid public DNS hostname")
		}
		host = normHost
	}

	cleanPath := parsed.EscapedPath()
	if cleanPath == "" {
		cleanPath = "/mcp"
	}
	if !validEndpointPath(cleanPath) {
		return "", "", errors.New("endpointUrl path is invalid")
	}

	var canonical string
	if !isLocal {
		canonical = "https://" + host + ":443" + cleanPath
	} else {
		authority := host
		if strings.Contains(host, ":") {
			authority = "[" + host + "]"
		}
		if port != "" && (scheme != "http" || port != "80") && (scheme != "https" || port != "443") {
			authority += ":" + port
		}
		canonical = scheme + "://" + authority + cleanPath
	}
	if len(canonical) > 512 {
		return "", "", errors.New("canonical endpointUrl exceeds 512 chars")
	}
	return canonical, host, nil
}

func validEndpointPath(cleanPath string) bool {
	if !strings.HasPrefix(cleanPath, "/") || strings.Contains(cleanPath, "//") || !endpointPathChars.MatchString(cleanPath) {
		return false
	}
	candidate := cleanPath
	for range 4 {
		if strings.ContainsAny(candidate, "\x00\\") {
			return false
		}
		for _, segment := range strings.Split(candidate, "/") {
			if segment == "." || segment == ".." {
				return false
			}
		}
		decoded, err := url.PathUnescape(candidate)
		if err != nil {
			return false
		}
		if decoded == candidate {
			return true
		}
		candidate = decoded
	}
	// Reject excessively nested encodings or remaining dot segments.
	for _, segment := range strings.Split(candidate, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return !strings.ContainsAny(candidate, "\x00\\")
}

// NormalizeToolDefinitions validates, deduplicates, and bounds a list of MCP tool schemas.
func NormalizeToolDefinitions(defs []ToolDef) ([]ToolDef, error) {
	if len(defs) > MaxToolsPerServer {
		return nil, fmt.Errorf("at most %d tools may be registered per MCP server", MaxToolsPerServer)
	}
	seen := make(map[string]bool, len(defs))
	out := make([]ToolDef, 0, len(defs))
	for _, item := range defs {
		name, ok := ValidateToolName(item.ToolName)
		if !ok {
			return nil, fmt.Errorf("invalid MCP tool name %q", item.ToolName)
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate MCP tool %q", name)
		}
		seen[name] = true

		desc := strings.TrimSpace(item.Description)
		if len(desc) > MaxToolDescriptionBytes {
			desc = desc[:MaxToolDescriptionBytes]
		}
		schema := item.InputSchema
		if len(schema) == 0 || string(schema) == "null" {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		if len(schema) > MaxToolSchemaBytes || !json.Valid(schema) {
			return nil, fmt.Errorf("invalid or oversized inputSchema for tool %q", name)
		}
		var obj map[string]any
		if err := json.Unmarshal(schema, &obj); err != nil {
			return nil, fmt.Errorf("inputSchema for tool %q must be a JSON object", name)
		}
		out = append(out, ToolDef{
			ToolName:    name,
			Description: desc,
			InputSchema: schema,
		})
	}
	return out, nil
}
