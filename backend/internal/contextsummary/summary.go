// SPDX-License-Identifier: AGPL-3.0-only

// Package contextsummary describes a model summary of older group messages
// for one bot (ADR-0062). The bot's own CLI writes the summary in its
// computer, so every model call leaves through the bot's egress worker.
package contextsummary

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
)

// MaxSummaryBytes matches the bot_conversation_summaries check constraint.
const MaxSummaryBytes = 8192

// ErrUnsupported means no summary runner is available, so the caller keeps
// the copied summary.
var ErrUnsupported = errors.New("summary runner is unavailable")

// ErrEmpty means the model returned no summary text.
var ErrEmpty = errors.New("summary model returned no text")

// Failure is a failed summary run. Reason is a fixed code, safe to log; the
// wrapped error may describe the provider or CLI and stays out of logs.
type Failure struct {
	Reason string
	Err    error
}

func (f *Failure) Error() string { return "summary run failed: " + f.Reason }

func (f *Failure) Unwrap() error { return f.Err }

// Line is one group message in the summary input.
type Line struct {
	Speaker string
	Body    string
}

// Request is one summary update for a bot in a group.
type Request struct {
	WorkspaceID, BotID, ConversationID uuid.UUID
	// TurnID is the running turn that needs the summary. Its usage and the
	// group budget cover the summary run.
	TurnID uuid.UUID
	// Bot is the bot's saved configuration; its CLI runs the summary.
	Bot   db.Bot
	Model string
	// Effort is low, medium, high or empty for the CLI's default.
	Effort  string
	BotName string
	// BotRole is the bot's role, so the model can keep what matters to it.
	BotRole string
	// Previous is the summary to update, empty for the first one.
	Previous string
	// Lines are the new messages, oldest first.
	Lines []Line
	// Skipped counts older new messages that did not fit the input budget.
	Skipped int
}

// Clip trims text and keeps its start within MaxSummaryBytes on a rune
// boundary.
func Clip(text string) string {
	text = strings.TrimSpace(text)
	limit := MaxSummaryBytes
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return strings.TrimSpace(text[:limit])
}
