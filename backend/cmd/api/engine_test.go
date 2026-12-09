// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/groups"
	"github.com/dunkeltech/botbox/backend/internal/orchestrator"
	"github.com/google/uuid"
)

func TestLargeGroupPromptFitsAgentInputLimit(t *testing.T) {
	var members []orchestrator.Member
	for _, name := range []string{"Yoda", "Nova", "Atlas", "Mace"} {
		members = append(members, orchestrator.Member{Kind: orchestrator.MemberBot, Name: name, Instructions: strings.Repeat("role ", 700)})
	}
	var recent []orchestrator.ContextMessage
	for range 4 {
		recent = append(recent, orchestrator.ContextMessage{Speaker: "Nova", Body: strings.Repeat("older planning ", 1100)})
	}
	current := "@Yoda my answer: " + strings.Repeat("ä", 4000)
	recent = append(recent, orchestrator.ContextMessage{Speaker: "Human", Body: current})
	session := engine.Session{Bot: db.Bot{Name: "Yoda", Description: strings.Repeat("role ", 740), ReplyLanguage: "de"}, Messages: []db.Message{{Content: current}}, Preface: orchestrator.BuildContext(orchestrator.ContextInput{Members: members, Recent: recent}), TurnID: uuid.New()}
	session.TeamTool = func(context.Context, string, json.RawMessage) (string, error) { return "", nil }
	for _, external := range []string{"", "saved-session"} {
		prompt := cliTurnPrompt(session, external, engine.DesktopGuidanceFor(true))
		if len(prompt) > 65536 {
			t.Fatalf("group prompt is %d bytes; agent accepts 65536", len(prompt))
		}
		if !strings.HasSuffix(prompt, current) {
			t.Fatal("current human message was truncated")
		}
		if !strings.Contains(prompt, groups.TeamStatusTool) || !strings.Contains(prompt, "turn_id "+session.TurnID.String()) {
			t.Fatal("CLI prompt omits team tools or active turn ID")
		}
	}
}

func TestGroupPromptFitsWithLargestAcceptedMessageAndRole(t *testing.T) {
	session := engine.Session{Bot: db.Bot{Name: strings.Repeat("n", 100), Description: strings.Repeat("r", 4000), ReplyLanguage: strings.Repeat("e", 10)}, Messages: []db.Message{{Content: strings.Repeat("m", 8192)}}, Preface: orchestrator.BuildContext(orchestrator.ContextInput{Recent: []orchestrator.ContextMessage{{Speaker: "Peer", Body: strings.Repeat("p", 100000)}}})}
	if prompt := cliTurnPrompt(session, "resumed", engine.DesktopGuidanceFor(true)); len(prompt) > 65536 {
		t.Fatalf("valid fields exceeded agent input limit: %d", len(prompt))
	}
}

func TestCLITurnRefreshesGroupContext(t *testing.T) {
	for _, external := range []string{"", "resumed-session"} {
		for _, continuation := range []string{"", "Continue after approval"} {
			s := engine.Session{Bot: db.Bot{Name: "Yoda", Description: "Review every proposal for GDPR compliance.", ReplyLanguage: "de"}, Messages: []db.Message{{Content: "@all review"}}, Preface: "Current group transcript.", ContinuationPrompt: continuation}
			prompt := cliTurnPrompt(s, external, "Desktop guidance")
			for _, want := range []string{s.Preface, "Desktop guidance", "You are Yoda", s.Bot.Description, "Reply language: de", "Do not mention yourself"} {
				if !strings.Contains(prompt, want) || strings.Count(prompt, s.Preface) != 1 {
					t.Errorf("resume=%q continuation=%q missing or duplicated %q in %q", external, continuation, want, prompt)
				}
			}
			if continuation != "" && !strings.Contains(prompt, continuation) {
				t.Fatalf("missing continuation in %q", prompt)
			}
		}
	}
}

func TestCLIDirectMessageKeepsGlobalRoleOnResume(t *testing.T) {
	s := engine.Session{Bot: db.Bot{Name: "Mace Windu", Description: "Keep the system architecture understandable."}, Messages: []db.Message{{Content: "Review the design"}}}
	for _, external := range []string{"", "resumed"} {
		prompt := cliTurnPrompt(s, external, "Desktop guidance")
		if !strings.Contains(prompt, s.Bot.Description) || !strings.Contains(prompt, "You are Mace Windu") {
			t.Fatalf("missing global role in %q", prompt)
		}
	}
}

func TestCLIMemoryPrompt(t *testing.T) {
	s := engine.Session{
		Bot:          db.Bot{Name: "Atlas"},
		MemoryPrompt: "## Bot Knowledge Base\nAlways run tests cleanly.",
		Messages:     []db.Message{{Content: "Hello"}},
	}
	prompt := cliTurnPrompt(s, "", "Desktop guidance")
	if !strings.Contains(prompt, s.MemoryPrompt) {
		t.Fatalf("cliTurnPrompt omitted MemoryPrompt: %q", prompt)
	}
}

func TestCLIAskBeforePrompt(t *testing.T) {
	s := engine.Session{
		Bot:             db.Bot{Name: "Atlas"},
		AskBeforePrompt: "Ask before: new_host, delete the database",
		Messages:        []db.Message{{Content: "Hello"}},
	}
	prompt := cliTurnPrompt(s, "", "Desktop guidance")
	if !strings.Contains(prompt, s.AskBeforePrompt) {
		t.Fatalf("cliTurnPrompt omitted AskBeforePrompt: %q", prompt)
	}
}

func TestCLIOnSimulatedComputerHasActionableFailure(t *testing.T) {
	driver, err := compute.NewMemoryDriver()
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close()
	err = runCLITurn(context.Background(), nil, nil, nil, driver, engine.Session{}, func(engine.Event) error { return nil })
	if engine.TurnFailureCode(err) != engine.FailureCLIUnavailable {
		t.Fatalf("failure code=%s", engine.TurnFailureCode(err))
	}
}

func TestCLIUsesCurrentPrivateChatInstructionsOnResume(t *testing.T) {
	instructions := "Use a customer-facing tone."
	session := engine.Session{
		Bot:              db.Bot{Name: "Atlas", Description: "Review for accuracy."},
		Messages:         []db.Message{{Content: "Draft the release notes."}},
		AskBeforePrompt:  "Ask before publishing.",
		MemoryPrompt:     "Shared glossary.",
		ChatInstructions: &instructions,
	}
	for _, external := range []string{"", "saved-session"} {
		prompt := cliTurnPrompt(session, external, "Desktop guidance")
		for _, want := range []string{instructions, session.Bot.Description, session.AskBeforePrompt, session.MemoryPrompt, session.Messages[0].Content} {
			if !strings.Contains(prompt, want) {
				t.Errorf("resume=%q omitted %q", external, want)
			}
		}
	}
	instructions = ""
	if prompt := cliTurnPrompt(session, "saved-session", ""); !strings.Contains(prompt, "replace earlier chat instructions):\nNone.") {
		t.Fatal("resumed prompt did not explicitly clear earlier chat instructions")
	}
}

func TestSavedBriefPosition(t *testing.T) {
	tests := []struct {
		name     string
		session  engine.Session
		resumed  string
		reported string
		want     int64
	}{
		{name: "full brief in a new session", session: engine.Session{BriefThrough: 40}, reported: "new", want: 40},
		{name: "full brief after a failed resume", session: engine.Session{BriefThrough: 40}, resumed: "old", reported: "new", want: 40},
		{name: "delta in the resumed session", session: engine.Session{BriefThrough: 40, BriefDelta: true}, resumed: "same", reported: "same", want: 40},
		{name: "delta but the CLI started another session", session: engine.Session{BriefThrough: 40, BriefDelta: true}, resumed: "old", reported: "new", want: 0},
		{name: "delta without a session to resume", session: engine.Session{BriefThrough: 40, BriefDelta: true}, reported: "new", want: 0},
		{name: "direct message", session: engine.Session{}, reported: "dm", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := savedBriefPosition(tt.session, tt.resumed, tt.reported); got != tt.want {
				t.Fatalf("savedBriefPosition=%d, want %d", got, tt.want)
			}
		})
	}
}
