// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"strings"
	"testing"
)

func TestReplyTextKeepsMessageBoundaries(t *testing.T) {
	for _, tt := range []struct {
		name   string
		events []Event
		want   string
	}{
		{
			name: "complete messages",
			events: []Event{
				{Kind: EventKindMessage, Text: "Checking baseline."},
				{Kind: EventKindMessage, Text: "Applying changes."},
			},
			want: "Checking baseline.\n\nApplying changes.",
		},
		{
			name: "deltas and snapshots around a tool call",
			events: []Event{
				{Kind: EventKindTextDelta, Text: "Checking "},
				{Kind: EventKindTextDelta, Text: "baseline."},
				{Kind: EventKindToolCall},
				{Kind: EventKindMessage, Text: "Checking baseline."},
				{Kind: EventKindToolResult, Text: "internal tool output"},
				{Kind: EventKindTextDelta, Text: "Applying "},
				{Kind: EventKindTextDelta, Text: "changes."},
				{Kind: EventKindMessage, Text: "Applying changes."},
			},
			want: "Checking baseline.\n\nApplying changes.",
		},
		{
			name: "tool completion while another message is streaming",
			events: []Event{
				{Kind: EventKindToolCall},
				{Kind: EventKindTextDelta, Text: "Checking "},
				{Kind: EventKindToolResult, Text: "internal tool output"},
				{Kind: EventKindTextDelta, Text: "baseline."},
				{Kind: EventKindMessage, Text: "Checking baseline."},
			},
			want: "Checking baseline.",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var reply replyText
			for _, event := range tt.events {
				if err := reply.Add(event); err != nil {
					t.Fatal(err)
				}
			}
			if got := reply.String(); got != tt.want {
				t.Fatalf("reply = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReplyTextCountsParagraphSeparatorAgainstLimit(t *testing.T) {
	var reply replyText
	initial := strings.Repeat("x", (1<<20)-2)
	if err := reply.Add(Event{Kind: EventKindMessage, Text: initial}); err != nil {
		t.Fatal(err)
	}
	if err := reply.Add(Event{Kind: EventKindTextDelta, Text: "x"}); err == nil {
		t.Fatal("expected the new paragraph to exceed the limit")
	}
	if reply.String() != initial {
		t.Fatal("the oversized paragraph changed the reply")
	}
}
