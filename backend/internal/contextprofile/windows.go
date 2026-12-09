// SPDX-License-Identifier: AGPL-3.0-only

package contextprofile

import "strings"

// Context window sizes in tokens, matched by model ID prefix. Providers do
// not report the window, so this table needs an update when a model family
// changes it. Prefixes must not overlap; the first match wins.
var contextWindows = []struct {
	prefix string
	tokens int64
}{
	{"claude-", 200_000},
	{"gpt-5", 400_000},
	{"gpt-4.1", 1_047_576},
	{"gpt-4o", 128_000},
	{"o3", 200_000},
	{"o4-mini", 200_000},
	{"codex-", 200_000},
	{"gemini-2", 1_048_576},
	{"gemini-3", 1_048_576},
}

// extendedClaudeWindow applies when Claude Code opts in with the
// context-1m beta header.
const extendedClaudeWindow = 1_000_000

// ContextWindow returns the context window of a model, or false when the
// model is unknown. OpenRouter IDs carry a vendor prefix ("anthropic/…"),
// which is ignored.
func ContextWindow(model string, extended bool) (int64, bool) {
	name := strings.ToLower(model)
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	for _, entry := range contextWindows {
		if strings.HasPrefix(name, entry.prefix) {
			if extended && entry.prefix == "claude-" {
				return extendedClaudeWindow, true
			}
			return entry.tokens, true
		}
	}
	return 0, false
}
