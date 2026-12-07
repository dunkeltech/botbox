// SPDX-License-Identifier: AGPL-3.0-only

package gitdiff

import (
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

type statusEntry struct {
	Code    string
	Path    string
	OldPath string
}

// parsePorcelainZ parses `git status --porcelain=v1 -z` output.
func parsePorcelainZ(raw string) []statusEntry {
	tokens := strings.Split(raw, "\x00")
	entries := make([]statusEntry, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if len(tok) < 4 {
			continue
		}
		xy := tok[:2]
		filePath := tok[3:]
		var oldPath string
		// Renames and copies in -z format emit the original path in the next NUL token.
		if (xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C') && i+1 < len(tokens) {
			oldPath = tokens[i+1]
			i++
		}
		entries = append(entries, statusEntry{
			Code:    xy,
			Path:    filePath,
			OldPath: oldPath,
		})
	}
	return entries
}

type numstatEntry struct {
	Path      string
	OldPath   string
	Additions int
	Deletions int
	Binary    bool
}

// parseNumstatZ parses `git diff --numstat -z` output.
func parseNumstatZ(raw string) []numstatEntry {
	tokens := strings.Split(raw, "\x00")
	entries := make([]numstatEntry, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "" {
			continue
		}
		parts := strings.SplitN(tok, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		addStr, delStr, p := parts[0], parts[1], parts[2]
		var oldPath string
		// Rename/copy numstat -z entries have empty third tab field followed by old\0new\0.
		if p == "" && i+2 < len(tokens) {
			oldPath = tokens[i+1]
			p = tokens[i+2]
			i += 2
		}
		entry := numstatEntry{
			Path:    p,
			OldPath: oldPath,
		}
		if addStr == "-" || delStr == "-" {
			entry.Binary = true
		} else {
			entry.Additions, _ = strconv.Atoi(addStr)
			entry.Deletions, _ = strconv.Atoi(delStr)
		}
		entries = append(entries, entry)
	}
	return entries
}

type nameStatusEntry struct {
	Status  FileStatus
	Path    string
	OldPath string
}

// parseNameStatusZ parses `git diff --name-status -z` output.
func parseNameStatusZ(raw string) []nameStatusEntry {
	tokens := strings.Split(raw, "\x00")
	entries := make([]nameStatusEntry, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		code := tokens[i]
		if code == "" {
			continue
		}
		kind := code[0]
		if (kind == 'R' || kind == 'C') && i+2 < len(tokens) {
			entries = append(entries, nameStatusEntry{
				Status:  StatusRenamed,
				OldPath: tokens[i+1],
				Path:    tokens[i+2],
			})
			i += 2
			continue
		}
		if i+1 >= len(tokens) {
			break
		}
		entries = append(entries, nameStatusEntry{
			Status: mapGitStatusLetter(kind),
			Path:   tokens[i+1],
		})
		i++
	}
	return entries
}

func mapGitStatusLetter(kind byte) FileStatus {
	switch kind {
	case 'A':
		return StatusAdded
	case 'D':
		return StatusDeleted
	case 'R', 'C':
		return StatusRenamed
	default:
		return StatusModified
	}
}

type diffSection struct {
	Path string
	Text string
}

// SplitDiffByFile splits unified git diff output into per-file sections.
func SplitDiffByFile(diffText string) []diffSection {
	if strings.TrimSpace(diffText) == "" {
		return nil
	}
	lines := strings.SplitAfter(diffText, "\n")
	var sections []diffSection
	var currentPath string
	var buf strings.Builder

	flush := func() {
		if buf.Len() == 0 {
			return
		}
		sections = append(sections, diffSection{
			Path: currentPath,
			Text: buf.String(),
		})
		buf.Reset()
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			currentPath = extractPathFromDiffHeader(strings.TrimSuffix(line, "\n"))
		}
		if strings.HasPrefix(line, "+++ b/") {
			currentPath = strings.TrimPrefix(strings.TrimSuffix(line, "\n"), "+++ b/")
		}
		buf.WriteString(line)
	}
	flush()
	return sections
}

func extractPathFromDiffHeader(header string) string {
	// Format: diff --git a/<old> b/<new>
	idx := strings.LastIndex(header, " b/")
	if idx >= 0 {
		return strings.TrimSpace(header[idx+3:])
	}
	return ""
}

// FilterDiffForFile extracts only the unified diff section matching filePath.
func FilterDiffForFile(diffText, filePath string) string {
	if filePath == "" {
		return diffText
	}
	cleanTarget := path.Clean(filePath)
	for _, sec := range SplitDiffByFile(diffText) {
		if path.Clean(sec.Path) == cleanTarget {
			return sec.Text
		}
	}
	return ""
}

// boundDiffSections caps per-file and total diff size cleanly on UTF-8 boundaries,
// updating FileSummary.Truncated flags and returning whether any truncation occurred.
func boundDiffSections(sections []diffSection, files []FileSummary) (string, bool) {
	byPath := make(map[string]string, len(sections))
	for _, sec := range sections {
		byPath[path.Clean(sec.Path)] = sec.Text
	}

	var out strings.Builder
	truncatedAny := false

	appendSection := func(secText string, fileIdx int) {
		if secText == "" {
			return
		}
		if len(secText) > MaxFileDiffBytes {
			secText = truncateUTF8(secText, MaxFileDiffBytes) + "\n... diff truncated ...\n"
			if fileIdx >= 0 && fileIdx < len(files) {
				files[fileIdx].Truncated = true
			}
			truncatedAny = true
		}
		remaining := MaxTotalDiffBytes - out.Len()
		if remaining <= 0 {
			if fileIdx >= 0 && fileIdx < len(files) {
				files[fileIdx].Truncated = true
			}
			truncatedAny = true
			return
		}
		if len(secText) > remaining {
			out.WriteString(truncateUTF8(secText, remaining))
			out.WriteString("\n... diff truncated ...\n")
			if fileIdx >= 0 && fileIdx < len(files) {
				files[fileIdx].Truncated = true
			}
			truncatedAny = true
			return
		}
		if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
		out.WriteString(secText)
	}

	used := make(map[string]bool, len(files))
	for i := range files {
		key := path.Clean(files[i].Path)
		if sec, ok := byPath[key]; ok {
			used[key] = true
			appendSection(sec, i)
		}
	}
	for _, sec := range sections {
		key := path.Clean(sec.Path)
		if !used[key] {
			appendSection(sec.Text, -1)
		}
	}

	return out.String(), truncatedAny
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

// countDiffFileLines parses additions/deletions from a single-file unified diff
// (used for --no-index untracked file diffs where numstat is not combined).
func countDiffFileLines(sectionText string) (additions, deletions int, binary bool) {
	if strings.Contains(sectionText, "Binary files ") || strings.Contains(sectionText, "GIT binary patch") {
		return 0, 0, true
	}
	for _, line := range strings.Split(sectionText, "\n") {
		if strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- ") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			additions++
		} else if strings.HasPrefix(line, "-") {
			deletions++
		}
	}
	return additions, deletions, false
}
