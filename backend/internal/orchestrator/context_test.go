// SPDX-License-Identifier: AGPL-3.0-only

package orchestrator

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestContextKeepsNewestMessagesWithinByteBudget(t *testing.T) {
	recent := []ContextMessage{{Speaker: "Old", Body: "oldest note that should be omitted"}}
	for i := range 12 {
		recent = append(recent, ContextMessage{Speaker: "Peer", Body: fmt.Sprintf("message-%02d %s", i, strings.Repeat("ä", 4000))})
	}
	text := BuildContext(ContextInput{Goal: "Current goal", Summary: strings.Repeat("old summary ", 2000), Recent: recent})
	if len(text) > groupContextBytes || !utf8.ValidString(text) {
		t.Fatalf("invalid bounded context: %d bytes", len(text))
	}
	if strings.Contains(text, "oldest note that should be omitted") || !strings.Contains(text, "message-11") || !strings.Contains(text, "Current goal") || !strings.HasSuffix(text, contextHandoff) {
		t.Fatal("lost context priority or routing guidance")
	}
	if !strings.Contains(text, contextOmission) {
		t.Fatal("truncation was not identified")
	}
}

func TestContextBoundsLargeMetadataAndSingleReply(t *testing.T) {
	for _, in := range []ContextInput{
		{},
		{Goal: strings.Repeat("👋", 100000), Members: []Member{{Name: "Yoda", Instructions: strings.Repeat("role", 100000)}}},
		{Recent: []ContextMessage{{Speaker: "Peer", Body: strings.Repeat("界", 100000) + "latest question?"}}},
		{Summary: strings.Repeat("summary", 100000)},
	} {
		text := BuildContext(in)
		if len(text) > groupContextBytes || !utf8.ValidString(text) || !strings.HasSuffix(text, contextHandoff) {
			t.Fatalf("invalid context: %d bytes", len(text))
		}
		if len(in.Recent) > 0 && !strings.Contains(text, "latest question?") {
			t.Fatal("oversized latest reply lost its question")
		}
	}
}

func TestContextSizesAddUpToBrief(t *testing.T) {
	long := []ContextMessage{{Speaker: "Peer", Body: strings.Repeat("p", 100000)}}
	for name, in := range map[string]ContextInput{
		"empty":            {},
		"roster and goal":  {Goal: "Goal", Members: []Member{{Kind: MemberBot, Name: "Nova", Instructions: "Role"}}},
		"summary only":     {Summary: "older"},
		"messages":         {Recent: []ContextMessage{{Speaker: "A", Body: "hi"}, {Speaker: "B", Body: "ünï"}}},
		"oversized":        {Summary: strings.Repeat("s ", 5000), Recent: long},
		"oversized header": {Goal: strings.Repeat("g", 40000)},
	} {
		text, sizes := BuildContextSized(in)
		if sizes.Header+sizes.Summary+sizes.Messages+sizes.Guidance != len(text) {
			t.Errorf("%s: sizes %+v do not add up to %d", name, sizes, len(text))
		}
		if text != BuildContext(in) {
			t.Errorf("%s: sized build differs", name)
		}
		if sizes.Guidance != len(contextHandoff) || !strings.HasSuffix(text, contextHandoff) {
			t.Errorf("%s: handoff guidance not last", name)
		}
	}
}
