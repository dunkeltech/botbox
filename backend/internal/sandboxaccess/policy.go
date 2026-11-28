// SPDX-License-Identifier: AGPL-3.0-only

// Package sandboxaccess enforces explicit, one-way, port-specific HTTP access
// grants between isolated bot sandboxes in the same workspace.
package sandboxaccess

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

const (
	// InternalHostSuffix identifies inter-sandbox HTTP destinations handled by the egress proxy.
	InternalHostSuffix = ".sandbox.botbox.internal"
	// ProtocolHTTP is the only supported inter-sandbox protocol in v1.
	ProtocolHTTP = "http"

	// MaxRequestBodyBytes bounds request bodies relayed between sandboxes.
	MaxRequestBodyBytes = 32 << 20
	// MaxResponseBodyBytes bounds response bodies relayed between sandboxes.
	MaxResponseBodyBytes = 64 << 20
)

var (
	// ErrInvalidPort indicates a destination port outside 1..65535 or reserved by the platform.
	ErrInvalidPort = errors.New("invalid or reserved destination port")
	// ErrInvalidProtocol indicates an unsupported inter-sandbox grant protocol.
	ErrInvalidProtocol = errors.New("unsupported sandbox access protocol")
	// ErrInvalidTarget indicates a malformed internal sandbox host or target.
	ErrInvalidTarget = errors.New("invalid internal sandbox target")
)

// IsReservedPlatformPort reports whether port is reserved for internal sandbox
// infrastructure (Xtigervnc, websockify/noVNC, agent gRPC, desktop MCP, Chromium DevTools).
func IsReservedPlatformPort(port int) bool {
	switch port {
	case 5900, 6080, 9090, 9091, 9222:
		return true
	default:
		return false
	}
}

// ValidatePort validates an application port for inter-sandbox HTTP access.
func ValidatePort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w: port must be between 1 and 65535", ErrInvalidPort)
	}
	if IsReservedPlatformPort(port) {
		return fmt.Errorf("%w: port %d is reserved for platform services", ErrInvalidPort, port)
	}
	return nil
}

// ValidateProtocol validates and normalizes the inter-sandbox protocol.
func ValidateProtocol(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return ProtocolHTTP, nil
	}
	if p != ProtocolHTTP {
		return "", fmt.Errorf("%w: only http is supported", ErrInvalidProtocol)
	}
	return ProtocolHTTP, nil
}

// FormatInternalURL returns the canonical internal URL for reaching destBotID on port.
func FormatInternalURL(destBotID uuid.UUID, port int) string {
	return fmt.Sprintf("http://%s%s:%d", destBotID.String(), InternalHostSuffix, port)
}

// IsInternalHost reports whether host (with or without port) targets the internal sandbox namespace.
func IsInternalHost(rawHost string) bool {
	host := strings.TrimSpace(rawHost)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return host == strings.TrimPrefix(InternalHostSuffix, ".") || strings.HasSuffix(host, InternalHostSuffix)
}

// ParseInternalTarget parses "<bot_uuid>.sandbox.botbox.internal[:port]" and validates
// both the destination bot UUID and application port.
func ParseInternalTarget(rawHostPort string) (uuid.UUID, int, error) {
	raw := strings.TrimSpace(rawHostPort)
	if raw == "" {
		return uuid.Nil, 0, ErrInvalidTarget
	}
	host := raw
	port := 80
	if strings.Contains(raw, ":") {
		h, p, err := net.SplitHostPort(raw)
		if err != nil {
			return uuid.Nil, 0, ErrInvalidTarget
		}
		host = h
		parsedPort, convErr := strconv.Atoi(p)
		if convErr != nil {
			return uuid.Nil, 0, ErrInvalidPort
		}
		port = parsedPort
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if !strings.HasSuffix(host, InternalHostSuffix) {
		return uuid.Nil, 0, ErrInvalidTarget
	}
	label := strings.TrimSuffix(host, InternalHostSuffix)
	if label == "" || strings.Contains(label, ".") {
		return uuid.Nil, 0, ErrInvalidTarget
	}
	destBotID, err := uuid.Parse(label)
	if err != nil || destBotID == uuid.Nil {
		return uuid.Nil, 0, ErrInvalidTarget
	}
	if err := ValidatePort(port); err != nil {
		return uuid.Nil, 0, err
	}
	return destBotID, port, nil
}
