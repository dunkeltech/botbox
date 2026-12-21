// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/gitdiff"
)

type fakeRemoteExec struct {
	remotes map[string]string
}

func (f fakeRemoteExec) ExecCommand(_ context.Context, _ compute.EnvID, _ string, cmd []string) (compute.ExecResult, error) {
	// HardenedGitArgs puts repoPath directly after "-C".
	var repoPath string
	for i := 0; i+1 < len(cmd); i++ {
		if cmd[i] == "-C" {
			repoPath = cmd[i+1]
			break
		}
	}
	joined := strings.Join(cmd, " ")
	if strings.Contains(joined, "remote get-url origin") {
		if url, ok := f.remotes[repoPath]; ok {
			return compute.ExecResult{Stdout: url + "\n"}, nil
		}
		return compute.ExecResult{ExitCode: 2}, nil
	}
	if strings.Contains(joined, "remote -v") {
		if url, ok := f.remotes[repoPath]; ok {
			return compute.ExecResult{Stdout: "origin\t" + url + " (fetch)\n"}, nil
		}
		return compute.ExecResult{}, nil
	}
	return compute.ExecResult{ExitCode: 1}, nil
}

func TestFilterSnapshotsForBuildLine(t *testing.T) {
	exec := fakeRemoteExec{
		remotes: map[string]string{
			"/home/bot/workspace/system-map": "https://gitlab.inovex.de/jgehring/system-map.git",
			"/home/bot/work/odoo-dev-57":     "git@gitlab.inovex.de:inovex/odoo-dev-57.git",
		},
	}
	snapshots := []gitdiff.TurnSnapshot{
		{RepoPath: "/home/bot/workspace/system-map", RepoName: "system-map"},
		{RepoPath: "/home/bot/work/odoo-dev-57", RepoName: "odoo-dev-57"},
		{RepoPath: "/home/bot/work/no-remote", RepoName: "no-remote"},
	}
	got := filterSnapshotsForBuildLine(
		context.Background(),
		exec,
		"env-1",
		snapshots,
		"https://gitlab.inovex.de:443",
		"jgehring/system-map",
	)
	if len(got) != 1 || got[0].RepoName != "system-map" {
		t.Fatalf("filterSnapshotsForBuildLine = %+v, want only system-map", got)
	}
}
