// SPDX-License-Identifier: AGPL-3.0-only

package gitdiff

import (
	"errors"
	"path"
	"strings"
)

var (
	// ErrInvalidRepoPath indicates a repository path failed sandbox confinement or safety checks.
	ErrInvalidRepoPath = errors.New("invalid repository path")
	// ErrInvalidFilePath indicates a file filter path failed relative path safety checks.
	ErrInvalidFilePath = errors.New("invalid file path")
	// ErrInvalidBaseRef indicates a base branch ref failed syntax or flag-smuggling safety checks.
	ErrInvalidBaseRef = errors.New("invalid git base ref")
	// ErrBaseRefNotFound indicates the requested base branch ref could not be resolved in the repo.
	ErrBaseRefNotFound = errors.New("git base ref not found")
)

// ValidateRepoPath verifies that repoPath stays strictly inside /home/bot and
// cannot smuggle git flags or path traversals.
func ValidateRepoPath(repoPath string) (string, error) {
	trimmed := strings.TrimSpace(repoPath)
	if trimmed == "" || hasControlOrNull(trimmed) {
		return "", ErrInvalidRepoPath
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = SandboxHomeDir + "/" + trimmed
	}
	cleaned := path.Clean(trimmed)
	if cleaned != SandboxHomeDir && !strings.HasPrefix(cleaned, SandboxHomeDir+"/") {
		return "", ErrInvalidRepoPath
	}
	for _, seg := range strings.Split(strings.TrimPrefix(cleaned, "/"), "/") {
		if seg == ".." || seg == ".git" || strings.HasPrefix(seg, "-") {
			return "", ErrInvalidRepoPath
		}
	}
	return cleaned, nil
}

// ValidateRelativeFilePath verifies that filePath is a safe repo-relative path
// without traversal, absolute prefixes, .git access, or leading dashes.
func ValidateRelativeFilePath(filePath string) (string, error) {
	trimmed := strings.TrimSpace(filePath)
	if trimmed == "" || hasControlOrNull(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "-") {
		return "", ErrInvalidFilePath
	}
	cleaned := path.Clean(strings.ReplaceAll(trimmed, "\\", "/"))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "-") {
		return "", ErrInvalidFilePath
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == ".." || seg == ".git" {
			return "", ErrInvalidFilePath
		}
	}
	return cleaned, nil
}

// ValidateGitRef verifies that a user-supplied branch or remote-tracking ref is
// syntactically safe for git commands and cannot smuggle flags or revision ranges.
func ValidateGitRef(ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || len(trimmed) > 256 || hasControlOrNull(trimmed) {
		return "", ErrInvalidBaseRef
	}
	if strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, ".") ||
		strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, ".") ||
		strings.Contains(trimmed, "..") || strings.Contains(trimmed, "//") ||
		strings.Contains(trimmed, "@{") || strings.HasSuffix(trimmed, ".lock") {
		return "", ErrInvalidBaseRef
	}
	for i := 0; i < len(trimmed); i++ {
		if !isAllowedRefByte(trimmed[i]) {
			return "", ErrInvalidBaseRef
		}
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return "", ErrInvalidBaseRef
		}
	}
	return trimmed, nil
}

// HardenedGitArgs wraps a git subcommand with repository scoping and config
// overrides that prevent untrusted .git/config files from running external tools.
func HardenedGitArgs(repoPath string, subcommandArgs ...string) []string {
	args := []string{
		"git",
		"-C", repoPath,
		"-c", "diff.external=",
		"-c", "core.fsmonitor=false",
		"-c", "core.pager=cat",
		"-c", "protocol.ext.allow=never",
	}
	return append(args, subcommandArgs...)
}

// RepoDisplayName returns a human-friendly repository name from its sandbox path.
func RepoDisplayName(repoPath string) string {
	cleaned := path.Clean(strings.TrimSpace(repoPath))
	if cleaned == "" || cleaned == SandboxHomeDir {
		return "home"
	}
	base := path.Base(cleaned)
	if base == "." || base == "/" {
		return "repo"
	}
	return base
}

func isAllowedRefByte(c byte) bool {
	return (c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') ||
		c == '.' || c == '_' || c == '/' || c == '-'
}

func hasControlOrNull(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 || s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
