// SPDX-License-Identifier: AGPL-3.0-only

package buildruns

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	// pickupInterval keeps label checks rare: one list call per line every few
	// minutes is enough for issues, and it spares the Git host's rate limit.
	pickupInterval = 5 * time.Minute
	// pickupBatch bounds the runs one check queues, so a label on many old
	// issues does not flood the line at once. The next check takes more.
	pickupBatch = 10
)

func (e *Engine) pickUpLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := e.PickUp(ctx); err != nil && ctx.Err() == nil {
				e.logger().Warn("build line pickup failed", "err", err)
			}
		}
	}
}

// PickUp queues runs for open issues that carry the label of a line and never
// had a run in it. A run that was cancelled or failed is not picked up again;
// people start it by hand (ADR-0070).
func (e *Engine) PickUp(ctx context.Context) error {
	now := e.now()
	lines, err := db.New(e.Pool).ClaimBuildLinesForPickup(ctx, db.ClaimBuildLinesForPickupParams{
		CheckedAt: pgtype.Timestamptz{Time: now, Valid: true}, Before: pgtype.Timestamptz{Time: now.Add(-pickupInterval), Valid: true},
	})
	if err != nil {
		return fmt.Errorf("claim build lines for pickup: %w", err)
	}
	var errs []error
	for _, line := range lines {
		if err := e.pickUpLine(ctx, line); err != nil {
			errs = append(errs, fmt.Errorf("line %s: %w", line.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) pickUpLine(ctx context.Context, line db.BuildLine) error {
	q := db.New(e.Pool)
	row, err := q.GetBuildLine(ctx, db.GetBuildLineParams{WorkspaceID: line.WorkspaceID, ID: line.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		// Someone deleted the line after the claim.
		return nil
	}
	if err != nil {
		return fmt.Errorf("load build line: %w", err)
	}
	if err := e.ready(ctx, q, row); err != nil {
		return notReadyIsFine(err)
	}
	host, err := e.host(ctx, q, row.BuildLine)
	if err != nil {
		return notReadyIsFine(err)
	}
	issues, err := host.LabeledIssues(ctx, row.BuildLine.AutoLabel.String)
	if err != nil {
		return err
	}
	queued := 0
	for _, issue := range issues {
		if !issue.Open || issue.Number < 1 || issue.Number > 1<<30 || queued >= pickupBatch {
			continue
		}
		seen, err := q.BuildRunIssueSeen(ctx, db.BuildRunIssueSeenParams{
			WorkspaceID: line.WorkspaceID, LineID: line.ID, IssueNumber: int32(issue.Number), // #nosec G115 -- checked above
		})
		if err != nil {
			return fmt.Errorf("check runs of issue: %w", err)
		}
		if seen {
			continue
		}
		_, err = e.queueRun(ctx, row.BuildLine, issue, "bot.Box", row.BuildLine.CreatedByUserID)
		if errors.Is(err, ErrIssueBusy) {
			continue
		}
		if err != nil {
			return err
		}
		queued++
	}
	return nil
}

// notReadyIsFine drops ErrNotReady: a line without a lead, bots or a token
// waits until someone fixes it, and a warning every few minutes helps nobody.
func notReadyIsFine(err error) error {
	if errors.Is(err, ErrNotReady) {
		return nil
	}
	return err
}
