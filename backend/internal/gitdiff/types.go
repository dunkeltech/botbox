// SPDX-License-Identifier: AGPL-3.0-only

// Package gitdiff inspects Git repositories inside a bot sandbox using
// bounded, hardened read-only git commands and produces secret-redacted diffs.
package gitdiff

import (
	"context"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/google/uuid"
)

const (
	// SandboxHomeDir is the confinement root for all sandbox Git inspection.
	SandboxHomeDir = "/home/bot"
	// MaxRepos bounds repository discovery inside /home/bot.
	MaxRepos = 20
	// MaxBranchesPerRepo bounds the number of local/remote branch refs returned per repository.
	MaxBranchesPerRepo = 100
	// MaxFilesPerSnapshot bounds changed file metadata entries per snapshot or diff.
	MaxFilesPerSnapshot = 100
	// MaxFileDiffBytes caps unified diff output stored or returned for a single file.
	MaxFileDiffBytes = 128 * 1024
	// MaxTotalDiffBytes caps total unified diff output stored or returned per response.
	MaxTotalDiffBytes = 512 * 1024
	// MaxUntrackedPreviewBytes skips diffing untracked files larger than 128 KiB.
	MaxUntrackedPreviewBytes = 128 * 1024
	// DefaultGitTimeout bounds each git command inside the sandbox.
	DefaultGitTimeout = 10 * time.Second
	// TurnSnapshotTimeout bounds baseline and final snapshot capture around a turn.
	// Large repositories with cold filesystem caches can exceed 5s during `git status`.
	TurnSnapshotTimeout = 15 * time.Second
)

// FileStatus classifies a changed path in Git.
type FileStatus string

// Git file status values emitted by gitdiff inspection and API responses.
const (
	StatusAdded     FileStatus = "added"
	StatusModified  FileStatus = "modified"
	StatusDeleted   FileStatus = "deleted"
	StatusRenamed   FileStatus = "renamed"
	StatusUntracked FileStatus = "untracked"
)

// Scope selects which Git comparison window to inspect.
type Scope string

// Git inspection scope values supported by the changes API.
const (
	ScopeTurn        Scope = "turn"
	ScopeWorkingTree Scope = "working_tree"
	ScopeBranch      Scope = "branch"
)

// ExecRunner executes bounded commands inside a running bot sandbox.
type ExecRunner interface {
	ExecCommand(ctx context.Context, id compute.EnvID, workdir string, cmd []string) (compute.ExecResult, error)
}

// FileSummary describes one changed file and its line delta.
type FileSummary struct {
	Path      string     `json:"path"`
	OldPath   string     `json:"oldPath,omitempty"`
	Status    FileStatus `json:"status"`
	Additions int        `json:"additions"`
	Deletions int        `json:"deletions"`
	Binary    bool       `json:"binary"`
	Truncated bool       `json:"truncated"`
}

// RepoSummary describes a discovered Git repository under /home/bot.
type RepoSummary struct {
	Path           string   `json:"path"`
	Name           string   `json:"name"`
	Branch         string   `json:"branch"`
	HeadSHA        string   `json:"headSha"`
	DirtyFiles     int      `json:"dirtyFiles"`
	UntrackedFiles int      `json:"untrackedFiles"`
	Branches       []string `json:"branches"`
}

// ChangesResult captures changed files and a redacted unified diff for a repo.
type ChangesResult struct {
	RepoPath          string
	RepoName          string
	Branch            string
	HeadSHA           string
	BaseRef           string
	BaseSHA           string
	AvailableBaseRefs []string
	FilesChanged      int
	Additions         int
	Deletions         int
	Files             []FileSummary
	UntrackedFiles    []string
	DiffText          string
	Truncated         bool
	CapturedAt        time.Time
}

// RepoBaseline records pre-turn repository state so post-turn capture can
// isolate only changes made during the turn.
type RepoBaseline struct {
	RepoPath   string
	HeadSHA    string
	Branch     string
	EntryState map[string]string
}

// Baseline holds pre-turn state keyed by canonical repository path.
// Captured is true only when CaptureBaseline finished across all discovered
// repositories without error or cancellation.
type Baseline struct {
	Captured bool
	Repos    map[string]RepoBaseline
}

// TurnSnapshot represents a persisted per-turn Git change summary and diff.
type TurnSnapshot struct {
	ID             uuid.UUID
	RepoPath       string
	RepoName       string
	Branch         string
	HeadSHA        string
	BaseSHA        string
	FilesChanged   int
	Additions      int
	Deletions      int
	Files          []FileSummary
	UntrackedFiles []string
	DiffText       string
	Truncated      bool
}

// ChatGitChangesMetadata is persisted compactly in messages.metadata for kind="git_changes".
type ChatGitChangesMetadata struct {
	SnapshotID   uuid.UUID     `json:"snapshotId"`
	TurnID       uuid.UUID     `json:"turnId"`
	BotID        uuid.UUID     `json:"botId"`
	RepoPath     string        `json:"repoPath"`
	RepoName     string        `json:"repoName"`
	Branch       string        `json:"branch"`
	HeadSHA      string        `json:"headSha"`
	FilesChanged int           `json:"filesChanged"`
	Additions    int           `json:"additions"`
	Deletions    int           `json:"deletions"`
	Files        []FileSummary `json:"files"`
	Truncated    bool          `json:"truncated"`
}
