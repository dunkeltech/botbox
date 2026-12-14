// SPDX-License-Identifier: AGPL-3.0-only

package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
)

type mapResolver map[string][]netip.Addr

func (r mapResolver) LookupNetIP(_ context.Context, _ string, host string) ([]netip.Addr, error) {
	addresses, ok := r[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	return append([]netip.Addr(nil), addresses...), nil
}

func addrs(values ...string) []netip.Addr {
	out := make([]netip.Addr, 0, len(values))
	for _, v := range values {
		out = append(out, netip.MustParseAddr(v))
	}
	return out
}

func TestDialEndpointAllowsPrivateTargetsAndDialsValidatedAddress(t *testing.T) {
	resolver := mapResolver{
		"lmstudio.lan":         addrs("192.168.1.20"),
		"host.docker.internal": addrs("0.250.250.254"),
		"docker-desktop-host":  addrs("192.168.65.254"),
		"tailnet-gpu":          addrs("100.101.102.103"),
		"public.example.org":   addrs("8.8.8.8"),
	}
	for _, tt := range []struct {
		name, addr, want string
	}{
		{"loopback literal", "127.0.0.1:1234", "127.0.0.1:1234"},
		{"ipv6 loopback literal", "[::1]:11434", "[::1]:11434"},
		{"lan name", "lmstudio.lan:1234", "192.168.1.20:1234"},
		{"orbstack host gateway", "host.docker.internal:1234", "0.250.250.254:1234"},
		{"docker desktop host gateway", "docker-desktop-host:1234", "192.168.65.254:1234"},
		{"cgnat vpn", "tailnet-gpu:8000", "100.101.102.103:8000"},
		{"public https", "public.example.org:443", "8.8.8.8:443"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var dialed []string
			dial := func(_ context.Context, network, addr string) (net.Conn, error) {
				dialed = append(dialed, addr)
				if addr != tt.want {
					// The first address of a multi-address answer may be unreachable.
					return nil, errors.New("unreachable")
				}
				a, b := net.Pipe()
				_ = b.Close()
				return a, nil
			}
			conn, err := DialEndpoint(context.Background(), resolver, dial, "tcp", tt.addr, nil)
			if err != nil {
				t.Fatalf("dial %s: %v (dialed %v)", tt.addr, err, dialed)
			}
			_ = conn.Close()
			if dialed[len(dialed)-1] != tt.want {
				t.Fatalf("dialed %v, want literal %s", dialed, tt.want)
			}
		})
	}
}

func TestDialEndpointRejectsMetadataLinkLocalAndRelayAddresses(t *testing.T) {
	resolver := mapResolver{
		"metadata.google.internal": addrs("169.254.169.254"),
		"mixed.example":            addrs("192.168.1.20", "169.254.169.254"),
		"ec2-v6":                   addrs("fd00:ec2::254"),
		"nat64":                    addrs("64:ff9b::a9fe:a9fe"),
		"mapped":                   addrs("::ffff:169.254.169.254"),
		"empty":                    nil,
	}
	for _, addr := range []string{
		"169.254.169.254:80", "[fe80::1]:1234", "0.0.0.0:1234", "[::]:1234", "224.0.0.1:1234",
		"255.255.255.255:1234", "168.63.129.16:80", "metadata.google.internal:80",
		"mixed.example:1234", "ec2-v6:80", "nat64:80", "mapped:80", "empty:1234",
		"unknown.invalid:1234", "127.0.0.1:0", "127.0.0.1", "[2002:a9fe:a9fe::1]:80",
	} {
		t.Run(addr, func(t *testing.T) {
			dial := func(context.Context, string, string) (net.Conn, error) {
				t.Fatalf("dialed a denied destination %s", addr)
				return nil, nil
			}
			if _, err := DialEndpoint(context.Background(), resolver, dial, "tcp", addr, nil); !errors.Is(err, ErrEndpointDenied) {
				t.Fatalf("err = %v, want ErrEndpointDenied", err)
			}
		})
	}
}

func TestDialEndpointRejectsControlPlaneServices(t *testing.T) {
	resolver := mapResolver{
		"host.docker.internal": addrs("192.168.65.254"),
		"postgres":             addrs("172.20.0.5"),
		"alias-of-postgres":    addrs("172.20.0.5"),
	}
	deny := []HostPort{
		{Host: "host.docker.internal", Port: "15432"},
		{Host: "postgres", Port: "5432"},
		{Host: "127.0.0.1", Port: "4222"},
		{Host: "", Port: "8086"},
	}
	for _, tt := range []struct {
		addr   string
		denied bool
	}{
		{"host.docker.internal:15432", true},
		{"192.168.65.254:15432", true},
		{"alias-of-postgres:5432", true},
		{"[::1]:4222", true},
		{"localhost:8086", true},
		{"127.0.0.1:8086", true},
		{"host.docker.internal:1234", false},
		{"alias-of-postgres:1234", false},
		{"127.0.0.1:1234", false},
	} {
		t.Run(tt.addr, func(t *testing.T) {
			dialed := false
			dial := func(context.Context, string, string) (net.Conn, error) {
				dialed = true
				a, b := net.Pipe()
				_ = b.Close()
				return a, nil
			}
			r := resolver
			if tt.addr == "localhost:8086" {
				r = mapResolver{"localhost": addrs("127.0.0.1")}
			}
			conn, err := DialEndpoint(context.Background(), r, dial, "tcp", tt.addr, deny)
			if tt.denied {
				if !errors.Is(err, ErrEndpointDenied) || dialed {
					t.Fatalf("control-plane address reached: err=%v dialed=%v", err, dialed)
				}
				return
			}
			if err != nil {
				t.Fatalf("allowed endpoint refused: %v", err)
			}
			_ = conn.Close()
		})
	}
}

func TestDialEndpointHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resolver := mapResolver{"lmstudio.lan": addrs("192.168.1.20")}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return nil, ctx.Err()
	}
	if _, err := DialEndpoint(ctx, resolver, dial, "tcp", "lmstudio.lan:1234", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestDialPrivateEndpointAllowsPrivateAndRejectsPublicAndDenied(t *testing.T) {
	resolver := mapResolver{
		"mcp.lan":              addrs("192.168.1.50"),
		"rfc1918-10":           addrs("10.0.0.5"),
		"rfc1918-172":          addrs("172.16.4.2"),
		"ula":                  addrs("fd12::1"),
		"tailnet-mcp":          addrs("100.101.102.103"),
		"host.docker.internal": addrs("0.250.250.254"),
		"public.example.org":   addrs("8.8.8.8"),
		"mixed-public.local":   addrs("192.168.1.50", "8.8.8.8"),
		"mixed-meta.local":     addrs("192.168.1.50", "169.254.169.254"),
		"postgres":             addrs("172.20.0.5"),
	}
	deny := []HostPort{
		{Host: "postgres", Port: "5432"},
		{Host: "127.0.0.1", Port: "8080"},
	}

	allowed := []struct {
		name, addr, want string
	}{
		{"loopback v4", "127.0.0.1:8081", "127.0.0.1:8081"},
		{"loopback v6", "[::1]:8081", "[::1]:8081"},
		{"rfc1918 192.168", "mcp.lan:8080", "192.168.1.50:8080"},
		{"rfc1918 10", "rfc1918-10:8080", "10.0.0.5:8080"},
		{"rfc1918 172", "rfc1918-172:8080", "172.16.4.2:8080"},
		{"ipv6 ula", "ula:8080", "[fd12::1]:8080"},
		{"cgnat", "tailnet-mcp:8080", "100.101.102.103:8080"},
		{"orbstack host gateway", "host.docker.internal:8080", "0.250.250.254:8080"},
	}
	for _, tc := range allowed {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			var dialed string
			dial := func(_ context.Context, _, addr string) (net.Conn, error) {
				dialed = addr
				a, b := net.Pipe()
				_ = b.Close()
				return a, nil
			}
			conn, err := DialPrivateEndpoint(context.Background(), resolver, dial, "tcp", tc.addr, deny)
			if err != nil {
				t.Fatalf("DialPrivateEndpoint(%q) failed: %v", tc.addr, err)
			}
			_ = conn.Close()
			if dialed != tc.want {
				t.Fatalf("dialed %q, want %q", dialed, tc.want)
			}
		})
	}

	rejected := []string{
		"8.8.8.8:443",
		"1.1.1.1:80",
		"[2606:4700::1111]:443",
		"public.example.org:443",
		"mixed-public.local:8080",
		"mixed-meta.local:8080",
		"169.254.169.254:80",
		"[fe80::1]:8080",
		"0.0.0.0:8080",
		"224.0.0.1:8080",
		"168.63.129.16:80",
		"[fd00:ec2::254]:80",
		"postgres:5432",
		"172.20.0.5:5432",
		"127.0.0.1:8080",
		"[::1]:8080",
	}
	for _, addr := range rejected {
		t.Run("reject/"+addr, func(t *testing.T) {
			dial := func(context.Context, string, string) (net.Conn, error) {
				t.Fatalf("dialed forbidden address %s", addr)
				return nil, nil
			}
			if _, err := DialPrivateEndpoint(context.Background(), resolver, dial, "tcp", addr, deny); !errors.Is(err, ErrEndpointDenied) {
				t.Fatalf("DialPrivateEndpoint(%q) err = %v, want ErrEndpointDenied", addr, err)
			}
		})
	}

	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
			return nil, ctx.Err()
		}
		if _, err := DialPrivateEndpoint(ctx, resolver, dial, "tcp", "mcp.lan:8080", nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}
