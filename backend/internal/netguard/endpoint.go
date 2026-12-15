// SPDX-License-Identifier: AGPL-3.0-only

package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"
)

// ErrEndpointDenied indicates that a model endpoint resolved to an address
// that no workspace-registered endpoint may reach.
var ErrEndpointDenied = errors.New("destination is not a permitted model endpoint")

// HostPort names a control-plane service that model endpoints must never reach.
// An empty Host stands for every local interface, as in a ":8080" listen address.
type HostPort struct {
	Host string
	Port string
}

// Model endpoints such as LM Studio or Ollama usually run on loopback, a LAN
// or a VPN, so private ranges are allowed on purpose (ADR-0059). These ranges
// stay closed because they reach cloud metadata services, broadcast or tunnel
// relays that can embed any other address. 0.0.0.0/8 stays open apart from
// 0.0.0.0 itself, because OrbStack serves host.docker.internal on 0.250.250.254.
var endpointDeniedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("fd00:ec2::/32"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/32"),
}

var (
	cgnatPrefix   = netip.MustParsePrefix("100.64.0.0/10")
	zeroNetPrefix = netip.MustParsePrefix("0.0.0.0/8")
)

// EndpointAddressAllowed reports whether a model endpoint may connect to ip.
func EndpointAddressAllowed(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	for _, prefix := range endpointDeniedPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// PrivateEndpointAddressAllowed reports whether ip is a permitted local, private,
// CGNAT/VPN, or OrbStack host-gateway address, excluding public internet and
// denied metadata/link-local/relay ranges.
func PrivateEndpointAddressAllowed(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !EndpointAddressAllowed(ip) {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || cgnatPrefix.Contains(ip) || zeroNetPrefix.Contains(ip)
}

// ResolveEndpointAddresses resolves host once and rejects the whole answer if
// any address is denied, so a mixed answer cannot slip a metadata address in.
func ResolveEndpointAddresses(ctx context.Context, resolver Resolver, host string) ([]netip.Addr, error) {
	return resolveAllowedEndpointAddresses(ctx, resolver, host, EndpointAddressAllowed)
}

// ResolvePrivateEndpointAddresses resolves host once and rejects the whole answer
// if empty or if any returned address is public or in a denied range.
func ResolvePrivateEndpointAddresses(ctx context.Context, resolver Resolver, host string) ([]netip.Addr, error) {
	return resolveAllowedEndpointAddresses(ctx, resolver, host, PrivateEndpointAddressAllowed)
}

func resolveAllowedEndpointAddresses(ctx context.Context, resolver Resolver, host string, allow func(netip.Addr) bool) ([]netip.Addr, error) {
	if literal, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if !allow(literal) {
			return nil, ErrEndpointDenied
		}
		return []netip.Addr{literal.Unmap()}, nil
	}
	addresses, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addresses) == 0 {
		return nil, ErrEndpointDenied
	}
	for i, address := range addresses {
		if !allow(address) {
			return nil, ErrEndpointDenied
		}
		addresses[i] = address.Unmap()
	}
	return addresses, nil
}

// DialEndpoint dials a workspace-registered model endpoint. It resolves once,
// dials only the validated literal address (no DNS rebinding between check and
// connect), and refuses the control-plane services in deny by name and by address.
func DialEndpoint(ctx context.Context, resolver Resolver, dial func(context.Context, string, string) (net.Conn, error), network, addr string, deny []HostPort) (net.Conn, error) {
	return dialValidatedEndpoint(ctx, resolver, dial, network, addr, deny, ResolveEndpointAddresses)
}

// DialPrivateEndpoint dials a local or private endpoint (such as a local MCP server).
// It resolves once, rejects any public or denied address, dials only the validated
// literal address, and refuses the control-plane services in deny.
func DialPrivateEndpoint(ctx context.Context, resolver Resolver, dial func(context.Context, string, string) (net.Conn, error), network, addr string, deny []HostPort) (net.Conn, error) {
	return dialValidatedEndpoint(ctx, resolver, dial, network, addr, deny, ResolvePrivateEndpointAddresses)
}

func dialValidatedEndpoint(
	ctx context.Context,
	resolver Resolver,
	dial func(context.Context, string, string) (net.Conn, error),
	network, addr string,
	deny []HostPort,
	resolve func(context.Context, Resolver, string) ([]netip.Addr, error),
) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || port == "" || port == "0" {
		return nil, ErrEndpointDenied
	}
	addresses, err := resolve(ctx, resolver, host)
	if err != nil {
		return nil, err
	}
	if deniedControlPlane(ctx, resolver, host, port, addresses, deny) {
		return nil, ErrEndpointDenied
	}
	for _, address := range addresses {
		conn, dialErr := dial(ctx, network, net.JoinHostPort(address.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		err = dialErr
	}
	return nil, err
}

func deniedControlPlane(ctx context.Context, resolver Resolver, host, port string, addresses []netip.Addr, deny []HostPort) bool {
	for _, entry := range deny {
		if entry.Port != port {
			continue
		}
		denyHost := strings.Trim(strings.ToLower(entry.Host), "[]")
		if denyHost == "" || denyHost == "0.0.0.0" || denyHost == "::" {
			// A wildcard listener answers on every local address.
			for _, address := range addresses {
				if address.IsLoopback() {
					return true
				}
			}
			continue
		}
		if strings.EqualFold(denyHost, strings.Trim(host, "[]")) {
			return true
		}
		denied, err := resolveAny(ctx, resolver, denyHost)
		if err != nil {
			continue
		}
		for _, d := range denied {
			for _, address := range addresses {
				if d.Unmap() == address || (d.IsLoopback() && address.IsLoopback()) {
					return true
				}
			}
		}
	}
	return false
}

func resolveAny(ctx context.Context, resolver Resolver, host string) ([]netip.Addr, error) {
	if literal, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{literal}, nil
	}
	if host == "localhost" {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::1")}, nil
	}
	return resolver.LookupNetIP(ctx, "ip", host)
}
