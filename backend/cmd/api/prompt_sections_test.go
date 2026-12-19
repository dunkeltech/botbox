// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/contextprofile"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/orchestrator"
	"github.com/google/uuid"
)

// legacyCLITurnPrompt is the prompt assembly before it was split into parts.
// The split must not change a single byte the CLI receives.
func legacyCLITurnPrompt(s engine.Session, external, guidance string) string {
	prompt := s.Messages[0].Content
	if s.ContinuationPrompt != "" {
		prompt = s.ContinuationPrompt
	}
	if external == "" && s.ContinuationPrompt == "" {
		prompt = "User message: " + prompt
	}
	if s.ThreadRootID != uuid.Nil {
		prompt = threadHistoryPrompt(s.Messages[1:]) + "\n" + prompt
	}
	if s.Preface != "" {
		prompt = s.Preface + "\n" + prompt
	}
	if s.TeamTool != nil {
		if s.Preface != "" && s.ThreadRootID == uuid.Nil {
			guidance += "\n" + teamToolGuidance
		}
		guidance += "\n" + sandboxAccessToolGuidance + "\n" + egressExplanationGuidance + " Use the botbox-team tools with turn_id " + s.TurnID.String() + "."
	}
	if s.AskBeforePrompt != "" {
		guidance += "\n" + s.AskBeforePrompt
	}
	if s.MemoryPrompt != "" {
		guidance += "\n" + s.MemoryPrompt
	}
	if s.KnowledgePrompt != "" {
		guidance += "\n" + s.KnowledgePrompt
	}
	if s.ChatInstructions != nil {
		current := "None."
		if *s.ChatInstructions != "" {
			current = *s.ChatInstructions
		}
		prompt = "Current user instructions for this chat (replace earlier chat instructions):\n" + current +
			"\n\nRespond to the following chat input:\n" + prompt
	}
	return botIdentityPrompt(s) + "\n" + guidance + "\n" + prompt
}

func promptVariants() map[string]engine.Session {
	team := func(context.Context, string, json.RawMessage) (string, error) { return "", nil }
	empty, custom := "", "Answer in bullet points."
	brief, sizes := orchestrator.BuildContextSized(orchestrator.ContextInput{
		Goal:    "Ship the release",
		Members: []orchestrator.Member{{Kind: orchestrator.MemberBot, ID: uuid.New(), Name: "Nova", Instructions: "Reviews"}},
		Summary: "Earlier we agreed on the plan.",
		Recent:  []orchestrator.ContextMessage{{Speaker: "Human", Body: "Status?"}, {Speaker: "Nova", Body: "Working on it — ünïcode"}},
	})
	bot := db.Bot{Name: "Yoda", Description: "Reviews proposals.", ReplyLanguage: "de"}
	thread := []db.Message{{Content: "reply in thread"}, {Content: "older reply", SenderType: "bot"}, {Content: "root", SenderType: "user"}}
	return map[string]engine.Session{
		"dm":                      {Bot: bot, Messages: []db.Message{{Content: "hello"}}},
		"dm with instructions":    {Bot: bot, Messages: []db.Message{{Content: "hello"}}, ChatInstructions: &custom, AskBeforePrompt: "Ask before deploying.", MemoryPrompt: "Memory: likes rooibos."},
		"dm cleared instructions": {Bot: bot, Messages: []db.Message{{Content: "hello"}}, ChatInstructions: &empty},
		"dm thread":               {Bot: bot, Messages: thread, ThreadRootID: uuid.New(), TeamTool: team, TurnID: uuid.New()},
		"group":                   {Bot: bot, Messages: []db.Message{{Content: "@Yoda go"}}, Preface: brief, PrefaceSizes: sizes, TeamTool: team, TurnID: uuid.New(), MemoryPrompt: "Memory.", KnowledgePrompt: "Knowledge: deploy on Tuesday."},
		"group thread":            {Bot: bot, Messages: thread, Preface: brief, PrefaceSizes: sizes, ThreadRootID: uuid.New(), TeamTool: team, TurnID: uuid.New()},
		"group without sizes":     {Bot: bot, Messages: []db.Message{{Content: "@Yoda go"}}, Preface: "Legacy brief."},
		"continuation":            {Bot: bot, Messages: []db.Message{{Content: "original"}}, ContinuationPrompt: "Collected replies: …", Preface: brief, PrefaceSizes: sizes},
	}
}

func TestPromptPartsMatchLegacyPrompt(t *testing.T) {
	for name, session := range promptVariants() {
		for _, external := range []string{"", "saved-session"} {
			for _, guidance := range []string{"Desktop guidance", ""} {
				want := legacyCLITurnPrompt(session, external, guidance)
				if got := cliTurnPrompt(session, external, guidance); got != want {
					t.Fatalf("%s external=%q guidance=%q changed the prompt:\n got %q\nwant %q", name, external, guidance, got, want)
				}
			}
		}
	}
	// The executor passes MCP tools as a separate part after the desktop guidance.
	session := promptVariants()["group"]
	parts := cliTurnPromptParts(session, "", promptPart{contextprofile.SectionDesktopGuidance, "Desktop"}, promptPart{contextprofile.SectionMCPTools, "MCP tools"})
	if got, want := joinPromptParts(parts), legacyCLITurnPrompt(session, "", "Desktop\nMCP tools"); got != want {
		t.Fatalf("MCP guidance part changed the prompt:\n got %q\nwant %q", got, want)
	}
}

func TestPromptSectionsAddUpAndCarryNoText(t *testing.T) {
	for name, session := range promptVariants() {
		parts := cliTurnPromptParts(session, "", promptPart{contextprofile.SectionDesktopGuidance, "Desktop"})
		prompt := joinPromptParts(parts)
		raw, err := promptSectionsJSON(parts, true)
		if err != nil {
			t.Fatal(err)
		}
		var sections contextprofile.PromptSections
		if err := json.Unmarshal(raw, &sections); err != nil {
			t.Fatal(err)
		}
		total := 0
		seen := map[string]bool{}
		for _, section := range sections.Sections {
			total += section.Bytes
			if seen[section.Key] {
				t.Errorf("%s: duplicate section %q", name, section.Key)
			}
			seen[section.Key] = true
		}
		if total != len(prompt) || !sections.Resumed || sections.Version != contextprofile.Version {
			t.Errorf("%s: sections=%+v sum=%d prompt=%d", name, sections, total, len(prompt))
		}
		if len(raw) > 4096 {
			t.Errorf("%s: sections exceed the column bound: %d bytes", name, len(raw))
		}
		for _, text := range []string{"hello", "Yoda", "Reviews", "Status?", "rooibos", "Tuesday", "bullet"} {
			if strings.Contains(string(raw), text) {
				t.Errorf("%s: sections leak prompt text %q: %s", name, text, raw)
			}
		}
	}
	group := cliTurnPromptParts(promptVariants()["group"], "", promptPart{contextprofile.SectionDesktopGuidance, "Desktop"})
	keys := make([]string, 0, len(group))
	for _, part := range group {
		keys = append(keys, part.key)
	}
	want := "identity,desktop_guidance,team_guidance,memory,knowledge,group_header,group_summary,group_messages,group_guidance,message"
	if strings.Join(keys, ",") != want {
		t.Errorf("group sections = %v, want %s", keys, want)
	}
}

func TestGroupBriefWithMismatchedSizesStaysWhole(t *testing.T) {
	parts := groupBriefParts("brief", orchestrator.ContextSizes{Header: 2, Guidance: 1})
	if len(parts) != 1 || parts[0].text != "brief\n" {
		t.Fatalf("parts = %+v", parts)
	}
}
