// SPDX-License-Identifier: AGPL-3.0-only

package contextprofile

// Sections of the prompt bot.Box sends to a CLI on every turn. The CLI keeps
// each prompt in its session history, so repeated sections add up until the
// CLI compacts its context. A resumed group session receives only unseen
// group messages (ADR-0061).
const (
	SectionIdentity         = "identity"
	SectionDesktopGuidance  = "desktop_guidance"
	SectionMCPTools         = "mcp_tools"
	SectionTeamGuidance     = "team_guidance"
	SectionAskBefore        = "ask_before"
	SectionMemory           = "memory"
	SectionKnowledge        = "knowledge"
	SectionChatInstructions = "chat_instructions"
	SectionGroupHeader      = "group_header"
	SectionGroupSummary     = "group_summary"
	SectionGroupMessages    = "group_messages"
	SectionGroupGuidance    = "group_guidance"
	SectionThreadHistory    = "thread_history"
	SectionMessage          = "message"
	SectionContinuation     = "continuation"
)

// PromptSections is the stored layout of a turn's prompt: byte sizes in
// prompt order, adding up to the prompt length. It never holds text.
type PromptSections struct {
	Version int `json:"version"`
	// Resumed is true when the CLI continued its saved session, so earlier
	// turns are already part of its context.
	Resumed  bool          `json:"resumed"`
	Sections []SectionSize `json:"sections"`
}

// SectionSize is the size of one prompt section.
type SectionSize struct {
	Key   string `json:"key"`
	Bytes int    `json:"bytes"`
}
