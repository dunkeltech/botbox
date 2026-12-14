// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/llmendpoints"
	"github.com/dunkeltech/botbox/backend/internal/mcpproxy"
	"github.com/dunkeltech/botbox/backend/internal/netguard"
)

// proxyDatabaseURL keeps control-plane credentials outside the sandbox while
// translating a host-local development database into Docker's host endpoint.
func proxyDatabaseURL(database, override string) (string, error) {
	explicit := strings.TrimSpace(override) != ""
	raw := strings.TrimSpace(database)
	if explicit {
		raw = strings.TrimSpace(override)
	}
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		return "", errors.New("proxy database configuration requires a Postgres URL")
	}
	if !explicit && isLoopbackHost(parsed.Hostname()) {
		port := parsed.Port()
		if port == "" {
			port = "5432"
		}
		parsed.Host = net.JoinHostPort("host.docker.internal", port)
	}
	return parsed.String(), nil
}

// proxyNATSURL translates a host-local NATS endpoint into Docker's host endpoint
// so per-bot egress proxy containers can receive revision-aware invalidations.
func proxyNATSURL(natsURL, override string) string {
	explicit := strings.TrimSpace(override) != ""
	raw := strings.TrimSpace(natsURL)
	if explicit {
		raw = strings.TrimSpace(override)
	}
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return raw
	}
	if !explicit && isLoopbackHost(parsed.Hostname()) {
		port := parsed.Port()
		if port == "" {
			port = "4222"
		}
		parsed.Host = net.JoinHostPort("host.docker.internal", port)
	}
	return parsed.String()
}

// proxySandboxRelayURL translates a host-local relay bind address into a URL
// reachable from per-bot egress worker containers unless explicitly overridden.
func proxySandboxRelayURL(listenAddr, override string) string {
	if explicit := strings.TrimSpace(override); explicit != "" {
		return explicit
	}
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		return ""
	}
	if strings.HasPrefix(addr, ":") {
		addr = "0.0.0.0" + addr
	}
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	parsed, err := url.Parse(addr)
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	host := parsed.Hostname()
	if isLoopbackHost(host) || host == "0.0.0.0" || host == "::" {
		port := parsed.Port()
		if port == "" {
			port = "8086"
		}
		parsed.Host = net.JoinHostPort("host.docker.internal", port)
	}
	return parsed.String()
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// llmEndpointModelClient lists models of workspace LLM endpoints. Endpoints may
// be private (ADR-0059), so the API's own services stay unreachable through it.
func llmEndpointModelClient(listenAddr string) *http.Client {
	return llmendpoints.NewHTTPClient(nil, controlPlaneDeny(listenAddr), 5*time.Second, 5*time.Second)
}

func mcpLoopbackAlias() string {
	if alias := strings.TrimSpace(os.Getenv("BOTBOX_MCP_ENDPOINT_HOST_ALIAS")); alias != "" {
		return alias
	}
	return strings.TrimSpace(os.Getenv("BOTBOX_LLM_ENDPOINT_HOST_ALIAS"))
}

// mcpUpstreamClient syncs workspace MCP servers while keeping control-plane
// services unreachable and translating loopback targets when the API runs in Docker.
func mcpUpstreamClient(listenAddr, loopbackAlias string) *mcpproxy.UpstreamClient {
	return mcpproxy.NewUpstreamClientWithOptions(mcpproxy.UpstreamClientOptions{
		ControlPlane:  controlPlaneDeny(listenAddr),
		LoopbackAlias: loopbackAlias,
	})
}

func controlPlaneDeny(listenAddr string) []netguard.HostPort {
	return llmendpoints.DenyFromAddresses(
		listenAddr,
		os.Getenv("DATABASE_URL"),
		os.Getenv("NATS_URL"),
		os.Getenv("BOTBOX_AUTH_BROKER_URL"),
		envOrDefault("BOTBOX_SANDBOX_RELAY_ADDR", "127.0.0.1:8086"),
		os.Getenv("BOTBOX_METRICS_ADDR"),
	)
}
