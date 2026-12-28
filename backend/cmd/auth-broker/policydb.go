// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// openPolicyDatabase connects to the database that holds the GitLab and Gitea
// access policy. Its errors are safe to log: they never contain the URL.
func openPolicyDatabase(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, policyDatabaseError(err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, policyDatabaseError(err)
	}
	return pool, nil
}

// policyDatabaseError names the cause without wrapping err. Driver errors can
// quote parts of the connection string, which must not reach the logs.
func policyDatabaseError(err error) error {
	reason := "connection failed"
	var (
		parseErr *pgconn.ParseConfigError
		pgErr    *pgconn.PgError
		dnsErr   *net.DNSError
		netErr   net.Error
	)
	switch {
	case errors.As(err, &parseErr):
		reason = "DATABASE_URL is invalid"
	case errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "28"):
		// Class 28 covers a wrong password and a missing pg_hba.conf rule.
		reason = "server rejected the login (SQLSTATE " + pgErr.Code + ")"
	case errors.As(err, &pgErr):
		reason = "server error (SQLSTATE " + pgErr.Code + ")"
	// A DNS timeout is also a net.Error, so check DNS before timeouts.
	case errors.As(err, &dnsErr):
		reason = "database host name could not be resolved"
	case errors.Is(err, syscall.ECONNREFUSED):
		reason = "connection refused"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		reason = "connection timed out"
	}
	return fmt.Errorf("policy database unavailable: %s", reason)
}
