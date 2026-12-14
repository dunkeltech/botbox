// SPDX-License-Identifier: AGPL-3.0-only

// Package llmendpoints validates workspace-registered OpenAI-compatible model
// servers (LM Studio, Ollama, vLLM, ...) and company AI gateways, and reaches
// them with the restricted endpoint dialer (ADR-0059, ADR-0064).
package llmendpoints

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/netguard"
)

const (
	// MaxBaseURLLength matches llm_endpoints.base_url.
	MaxBaseURLLength = 512
	// MaxModels caps the model list returned to the bot editor.
	MaxModels = 500
	// maxModelListBytes bounds the /models response read from an endpoint.
	maxModelListBytes = 1 << 20
	// DefaultLoopbackHost is how Docker containers reach the host's loopback services.
	DefaultLoopbackHost = "host.docker.internal"
)

var (
	// ErrInvalidBaseURL reports a base URL that cannot be registered.
	ErrInvalidBaseURL = errors.New("baseUrl must be an http or https URL without credentials, query, or fragment")
	// ErrUnreachable hides transport and upstream details from API responses.
	ErrUnreachable = errors.New("model endpoint is unreachable")

	hostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	pathChars = regexp.MustCompile(`^[A-Za-z0-9._~/-]*$`)
)

// NormalizeBaseURL validates raw and returns the canonical base URL, such as
// http://localhost:1234/v1. Private hosts, IP literals and custom ports are
// allowed; credentials, queries, fragments and addresses that the endpoint
// dialer would refuse are not.
func NormalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > MaxBaseURLLength || strings.ContainsAny(raw, " \t\r\n\\") {
		return "", ErrInvalidBaseURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return "", ErrInvalidBaseURL
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", ErrInvalidBaseURL
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", ErrInvalidBaseURL
	}
	if port := u.Port(); port != "" {
		n, convErr := strconv.Atoi(port)
		if convErr != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return "", ErrInvalidBaseURL
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return "", ErrInvalidBaseURL
	}
	if ip, ipErr := netip.ParseAddr(host); ipErr == nil {
		if ip.Zone() != "" || !netguard.EndpointAddressAllowed(ip) {
			return "", ErrInvalidBaseURL
		}
		host = ip.Unmap().String()
	} else if !validHostname(host) {
		return "", ErrInvalidBaseURL
	}
	path := u.EscapedPath()
	if !pathChars.MatchString(path) || strings.Contains(path, "//") {
		return "", ErrInvalidBaseURL
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return "", ErrInvalidBaseURL
		}
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port := u.Port(); port != "" {
		authority += ":" + port
	}
	normalized := scheme + "://" + authority + strings.TrimRight(path, "/")
	if len(normalized) > MaxBaseURLLength {
		return "", ErrInvalidBaseURL
	}
	return normalized, nil
}

func validHostname(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	// An all-numeric name is an IP literal in disguise (for example 2130706433).
	last := labels[len(labels)-1]
	if _, err := strconv.Atoi(last); err == nil {
		return false
	}
	return true
}

// IsLoopbackHost reports whether host names the local machine.
func IsLoopbackHost(host string) bool {
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// TranslateLoopback rewrites a loopback base URL to alias. People register
// LM Studio as http://localhost:1234/v1 because that is what it shows, but
// the egress worker runs in a container where loopback is the container
// itself. An empty alias keeps the URL, for an API that runs on the host.
func TranslateLoopback(baseURL, alias string) string {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return baseURL
	}
	u, err := url.Parse(baseURL)
	if err != nil || !IsLoopbackHost(u.Hostname()) {
		return baseURL
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort(alias, port)
	} else {
		u.Host = alias
	}
	return u.String()
}

// DenyFromAddresses turns control-plane URLs and listen addresses, such as
// postgres://user@db:5432/x or 127.0.0.1:8080, into dialer deny entries.
// Empty and unparsable values are skipped; defaults fill missing ports.
func DenyFromAddresses(values ...string) []netguard.HostPort {
	defaults := map[string]string{"postgres": "5432", "postgresql": "5432", "nats": "4222", "http": "80", "https": "443"}
	var out []netguard.HostPort
	for _, raw := range values {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if !strings.Contains(raw, "://") {
			host, port, err := net.SplitHostPort(raw)
			if err == nil && port != "" {
				out = append(out, netguard.HostPort{Host: host, Port: port})
			}
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			continue
		}
		port := u.Port()
		if port == "" {
			port = defaults[strings.ToLower(u.Scheme)]
		}
		if port != "" {
			out = append(out, netguard.HostPort{Host: u.Hostname(), Port: port})
		}
	}
	return out
}

// NewHTTPClient returns a client that reaches model endpoints only through
// netguard.DialEndpoint, never follows redirects and ignores proxy settings.
// timeout bounds the whole exchange (0 relies on the request context);
// headerTimeout bounds the wait for a slow local model to start answering.
func NewHTTPClient(resolver netguard.Resolver, deny []netguard.HostPort, timeout, headerTimeout time.Duration) *http.Client {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	deny = slices.Clone(deny)
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return netguard.DialEndpoint(ctx, resolver, dialer.DialContext, network, addr, deny)
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("model endpoint redirects are disallowed")
		},
	}
}

// ListModels reads GET {baseURL}/models and returns the sorted, unique model
// IDs that a bot may save. apiKey, when set, is sent in authHeader the same
// way the proxy sends it (see SetToken). Errors never include upstream bodies,
// headers or the key.
func ListModels(ctx context.Context, client *http.Client, baseURL, apiKey, authHeader string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, ErrUnreachable
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		SetToken(req.Header, authHeader, apiKey)
	}
	resp, err := client.Do(req) //nolint:gosec // baseURL comes from an admin-registered endpoint and the dialer enforces ADR-0059
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrUnreachable, ctxErr)
		}
		return nil, ErrUnreachable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxModelListBytes))
		return nil, fmt.Errorf("%w: status %d", ErrUnreachable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelListBytes+1))
	if err != nil || len(body) > maxModelListBytes {
		return nil, ErrUnreachable
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, ErrUnreachable
	}
	seen := make(map[string]bool, len(list.Data))
	models := make([]string, 0, len(list.Data))
	for _, entry := range list.Data {
		if !bots.ValidEndpointModel(entry.ID) || seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		models = append(models, entry.ID)
	}
	slices.Sort(models)
	if len(models) > MaxModels {
		models = models[:MaxModels]
	}
	return models, nil
}
