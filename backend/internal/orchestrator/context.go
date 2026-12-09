// SPDX-License-Identifier: AGPL-3.0-only

package orchestrator

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Group context must leave room for the complete current message, the bot's
// identity and desktop guidance within the agent's 64 KiB CLI input contract.
const groupContextBytes = 48 * 1024

const contextOmission = "[Earlier context omitted to fit the input limit.]\n"
const contextHandoff = "When bot_talk is true and you need input from other bots, write the actual question in your reply, then put a control line at the very end: Request input: [\"Exact Bot Name\", \"Another Bot Name\"]. Use Request required input: with the same list if missing input must block the task. Use up to eight other bots. The list [\"@all\"] requests input from all other bots if they fit within the limit. Chat mentions are references. After requesting input, end your turn. The group will bring replies back together. If you are answering an input request, give your own answer and finish that turn. Once you receive the collected replies, synthesize them for the human. Request more input only for a concrete unresolved question. Check human members' roles in the roster when a task needs human review or action. To assign work or request a review from a human member of this group, @mention them by name with a clear request, put a control line at the very end: Handoff to human: [\"<exact-user-id>\"] using their roster id, and end your turn so they can respond.\n"

// ContextSizes are the byte sizes of a group brief's parts. They add up to the
// brief's length, so the context usage view can show what the brief costs
// without storing its text (ADR-0060).
type ContextSizes struct {
	// Header covers identity, goal, rules, roster and the omission marker.
	Header   int
	Summary  int
	Messages int
	// Guidance is the fixed input-request and handoff guidance.
	Guidance int
}

// Labels of the message block. A resumed CLI session already holds every
// earlier brief, so a delta brief names its messages as new (ADR-0061).
const (
	recentLabel = "Recent messages:\n"
	deltaLabel  = "New messages since your last turn:\n"
)

func boundedContext(header string, headerTrimmed bool, in ContextInput) (string, ContextSizes) {
	summary, recent := in.Summary, in.Recent
	label := recentLabel
	if in.Delta {
		// The resumed session already contains the earlier context.
		summary, label = "", deltaLabel
	}
	// Very large rosters must not consume the entire context. The responding
	// bot's full responsibility is also sent separately with its identity.
	omitted := headerTrimmed || in.RecentTrimmed || len(header) > groupContextBytes/2
	header = contextPrefix(header, groupContextBytes/2)
	remaining := groupContextBytes - len(header) - len(contextHandoff) - len(contextOmission) - len(label)
	var selected []string
	for i := len(recent) - 1; i >= 0; i-- {
		line := fmt.Sprintf("%s: %s\n", recent[i].Speaker, recent[i].Body)
		if len(line) > remaining {
			omitted = true
			if len(selected) == 0 {
				speaker := contextPrefix(recent[i].Speaker+": ", remaining-1)
				selected = append(selected, speaker+contextTail(recent[i].Body, remaining-len(speaker)-1)+"\n")
				remaining = 0
			}
			break
		}
		selected = append(selected, line)
		remaining -= len(line)
	}
	var older string
	if strings.TrimSpace(summary) != "" {
		const label = "Earlier summary:\n"
		if remaining > len(label)+1 {
			text := contextPrefix(summary, remaining-len(label)-1)
			older = label + text + "\n"
			omitted = omitted || len(text) < len(summary)
		} else {
			omitted = true
		}
	}
	var out strings.Builder
	var sizes ContextSizes
	out.WriteString(header)
	if omitted {
		out.WriteString(contextOmission)
	}
	sizes.Header = out.Len()
	out.WriteString(older)
	sizes.Summary = len(older)
	if len(selected) > 0 {
		out.WriteString(label)
		for i := len(selected) - 1; i >= 0; i-- {
			out.WriteString(selected[i])
		}
	}
	sizes.Messages = out.Len() - sizes.Header - sizes.Summary
	out.WriteString(contextHandoff)
	sizes.Guidance = len(contextHandoff)
	return out.String(), sizes
}

func contextPrefix(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func contextTail(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(text) <= limit {
		return text
	}
	start := len(text) - limit
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}
