// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const fixturePassword = "fixture-db-password" //nolint:gosec // test fixture, not a real credential

func TestPolicyDatabaseErrorNamesCauseWithoutDetails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"wrong password", &pgconn.PgError{Code: "28P01", Message: fixturePassword}, "server rejected the login (SQLSTATE 28P01)"},
		{"no access rule", &pgconn.PgError{Code: "28000", Message: fixturePassword}, "server rejected the login (SQLSTATE 28000)"},
		{"missing database", &pgconn.PgError{Code: "3D000", Message: fixturePassword}, "server error (SQLSTATE 3D000)"},
		{"unknown host", &net.DNSError{Err: "no such host", Name: fixturePassword, IsNotFound: true}, "database host name could not be resolved"},
		{"slow DNS", &net.DNSError{Err: "timeout", Name: fixturePassword, IsTimeout: true}, "database host name could not be resolved"},
		{"refused", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, "connection refused"},
		{"deadline", context.DeadlineExceeded, "connection timed out"},
		{"unknown", errors.New(fixturePassword), "connection failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := policyDatabaseError(fmt.Errorf("connect %s: %w", fixturePassword, tc.err)).Error()
			if want := "policy database unavailable: " + tc.want; got != want {
				t.Fatalf("policyDatabaseError = %q, want %q", got, want)
			}
		})
	}
}

func TestOpenPolicyDatabaseFailures(t *testing.T) {
	t.Parallel()
	// The listener accepts at the TCP level but never answers the Postgres
	// handshake, like a database that hangs.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closed.Addr().String()
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, url, want string
		timeout         time.Duration
	}{
		{"invalid port", "postgres://botbox:" + fixturePassword + "@127.0.0.1:not-a-port/botbox", "DATABASE_URL is invalid", 10 * time.Second},
		{"refused", "postgres://botbox:" + fixturePassword + "@" + closedAddr + "/botbox?sslmode=disable", "connection refused", 10 * time.Second},
		{"silent server", "postgres://botbox:" + fixturePassword + "@" + silent.Addr().String() + "/botbox?sslmode=disable", "connection timed out", 100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), tc.timeout)
			defer cancel()
			pool, err := openPolicyDatabase(ctx, tc.url)
			if err == nil {
				pool.Close()
				t.Fatal("openPolicyDatabase succeeded, want an error")
			}
			if want := "policy database unavailable: " + tc.want; err.Error() != want {
				t.Errorf("error = %q, want %q", err, want)
			}
			if strings.Contains(err.Error(), fixturePassword) {
				t.Error("error contains the database password")
			}
		})
	}
}
