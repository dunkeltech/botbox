// SPDX-License-Identifier: AGPL-3.0-only

package buildruns_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/buildlines"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/google/uuid"
)

func labeledFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, func(in *buildlines.Input) {
		label := " bot "
		in.AutoLabel = &label
	})
	f.label(482, "bot", "bug")
	f.label(483, "bot") // closed
	return f
}

func (f *fixture) label(number int, labels ...string) {
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	issue := f.host.issues[number]
	issue.Number, issue.Labels = number, labels
	f.host.issues[number] = issue
}

func (f *fixture) pickUp() {
	f.t.Helper()
	if err := f.engine.PickUp(f.ctx); err != nil {
		f.t.Fatalf("pick up: %v", err)
	}
}

// runs returns the issue numbers of all runs of the line.
func (f *fixture) runs() []int {
	f.t.Helper()
	rows, err := f.pool.Query(f.ctx, `SELECT issue_number FROM build_runs WHERE line_id = $1 ORDER BY issue_number, created_at`, f.line)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) wantRuns(when string, want ...int) {
	f.t.Helper()
	if got := f.runs(); !slices.Equal(got, want) {
		f.t.Fatalf("%s: runs for issues %v, want %v", when, got, want)
	}
}

func TestPickUpLabeledIssues(t *testing.T) {
	f := labeledFixture(t)
	f.pickUp()
	// Only the open issue with the label; 484 has no label, 483 is closed.
	f.wantRuns("first check", 482)
	if f.host.labeled[0] != "bot" {
		t.Errorf("label = %q, want it trimmed", f.host.labeled[0])
	}
	var actor string
	if err := f.pool.QueryRow(f.ctx, `SELECT actor FROM build_run_events ORDER BY created_at LIMIT 1`).Scan(&actor); err != nil || actor != "bot.Box" {
		t.Errorf("event actor = %q %v", actor, err)
	}

	// The line is checked again only after the interval.
	f.label(484, "bot")
	f.now = f.now.Add(4 * time.Minute)
	f.pickUp()
	f.wantRuns("too early", 482)
	f.now = f.now.Add(2 * time.Minute)
	f.pickUp()
	f.wantRuns("after the interval", 482, 484)

	// A cancelled run does not come back by itself, but people can start it.
	var first uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `SELECT id FROM build_runs WHERE issue_number = 482`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Cancel(f.ctx, f.ws, f.owner, first); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Hour)
	f.pickUp()
	f.wantRuns("after cancel", 482, 484)
	if _, err := f.engine.Start(f.ctx, f.ws, f.owner, f.line, 482); err != nil {
		t.Fatalf("start again by hand: %v", err)
	}
	f.wantRuns("started by hand", 482, 482, 484)
}

func TestPickUpIsOffWithoutLabel(t *testing.T) {
	f := newFixture(t, nil)
	f.label(482, "bot")
	f.pickUp()
	f.wantRuns("no label on the line")
	if len(f.host.labeled) != 0 {
		t.Errorf("host was asked for %v", f.host.labeled)
	}
}

func TestPickUpTakesABatch(t *testing.T) {
	f := labeledFixture(t)
	for n := 1; n <= 12; n++ {
		f.host.issues[n] = githost.Issue{Number: n, Title: "Issue", Open: true, Labels: []string{"bot"}}
	}
	f.pickUp()
	if got := len(f.runs()); got != 10 {
		t.Fatalf("runs after one check = %d, want 10", got)
	}
	f.now = f.now.Add(10 * time.Minute)
	f.pickUp()
	if got := len(f.runs()); got != 13 {
		t.Fatalf("runs after two checks = %d, want 13", got)
	}
}

func TestPickUpWaitsForAReadyLine(t *testing.T) {
	for name, breakLine := range map[string]string{
		"role without bot": `DELETE FROM build_line_bots WHERE role_key = 'review'`,
		"no token":         `UPDATE build_lines SET git_token_secret_id = NULL`,
	} {
		t.Run(name, func(t *testing.T) {
			f := labeledFixture(t)
			f.exec(breakLine)
			f.pickUp()
			f.wantRuns("line not ready")
		})
	}
	t.Run("git host down", func(t *testing.T) {
		f := labeledFixture(t)
		f.host.labelErr = githost.ErrUnavailable
		if err := f.engine.PickUp(f.ctx); !errors.Is(err, githost.ErrUnavailable) {
			t.Fatalf("host down = %v", err)
		}
		f.wantRuns("host down")
		f.host.labelErr = nil
		f.now = f.now.Add(10 * time.Minute)
		f.pickUp()
		f.wantRuns("host is back", 482)
	})
}

// A Git host that does not answer must not stop the runs of other lines.
func TestSlowPickUpDoesNotBlockRuns(t *testing.T) {
	f := labeledFixture(t)
	f.label(482)
	f.queue.notify = make(chan queued, 4)
	asked := make(chan struct{}, 1)
	f.host.labelHook = func(ctx context.Context) {
		asked <- struct{}{}
		<-ctx.Done()
	}
	ctx, stop := context.WithTimeout(f.ctx, time.Minute)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.engine.Loop(ctx, time.Millisecond)
	}()
	defer func() { stop(); <-done }()
	select {
	case <-asked:
	case <-ctx.Done():
		t.Fatal("the line was never checked")
	}
	if _, err := f.engine.Start(f.ctx, f.ws, f.owner, f.line, 482); err != nil {
		t.Fatal(err)
	}
	select {
	case turn := <-f.queue.notify:
		if turn.bot != f.lead {
			t.Errorf("turn for %s, want the lead", turn.bot)
		}
	case <-ctx.Done():
		t.Fatal("the run did not start while the Git host was slow")
	}
}
