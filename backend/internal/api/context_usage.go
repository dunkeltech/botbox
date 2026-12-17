// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/contextprofile"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// promptSectionKeys allow-lists stored section keys, so a stored value can
// never reach the response outside the documented enum.
var promptSectionKeys = map[string]bool{
	contextprofile.SectionIdentity:         true,
	contextprofile.SectionDesktopGuidance:  true,
	contextprofile.SectionMCPTools:         true,
	contextprofile.SectionTeamGuidance:     true,
	contextprofile.SectionAskBefore:        true,
	contextprofile.SectionMemory:           true,
	contextprofile.SectionKnowledge:        true,
	contextprofile.SectionChatInstructions: true,
	contextprofile.SectionGroupHeader:      true,
	contextprofile.SectionGroupSummary:     true,
	contextprofile.SectionGroupMessages:    true,
	contextprofile.SectionGroupGuidance:    true,
	contextprofile.SectionThreadHistory:    true,
	contextprofile.SectionMessage:          true,
	contextprofile.SectionContinuation:     true,
}

// handleContextUsage shows how one bot's model context in a chat is used
// (ADR-0060). Anyone who can read the chat may see it: the response holds
// only sizes, token counts and tool names, never prompt text.
func (s *server) handleContextUsage(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	conversationID, conversationErr := uuid.Parse(chi.URLParam(r, "conversationID"))
	botID, botErr := uuid.Parse(chi.URLParam(r, "botID"))
	if conversationErr != nil || conversationID == uuid.Nil || botErr != nil || botID == uuid.Nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "valid conversation and bot identifiers are required")
		return
	}
	threadRoot, threadOK := optionalUUIDQuery(r, "threadRootId")
	requestID, requestOK := optionalUUIDQuery(r, "requestId")
	if !threadOK || !requestOK {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid thread or request identifier")
		return
	}
	ctx := r.Context()
	conv, bot := toPGUUID(conversationID), toPGUUID(botID)
	target, err := s.queries.GetContextUsageTarget(ctx, db.GetContextUsageTargetParams{
		WorkspaceID: ws.ID, ConversationID: conv, BotID: bot, ActorID: toPGUUID(claims.Subject),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "chat.not_found", "bot not found in conversation")
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	if threadRoot.Valid {
		exists, err := s.queries.ThreadRootExists(ctx, db.ThreadRootExistsParams{WorkspaceID: ws.ID, ConversationID: conv, ID: threadRoot})
		if err != nil {
			s.chatFailure(w)
			return
		}
		if !exists {
			writeError(w, s.logger, http.StatusNotFound, "chat.not_found", "thread not found in conversation")
			return
		}
	}
	rows, err := s.queries.ListContextUsageRequests(ctx, db.ListContextUsageRequestsParams{
		WorkspaceID: ws.ID, ConversationID: conv, BotID: bot, ThreadRootID: threadRoot,
	})
	if err != nil {
		s.chatFailure(w)
		return
	}
	out := apigen.ContextUsage{
		BotId:    botID,
		Provider: target.LlmProvider,
		Model:    target.LlmModel,
		Timeline: make([]apigen.ContextUsageTimelineEntry, 0, len(rows)),
	}
	// Rows come newest first; the timeline reads oldest first.
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		out.Timeline = append(out.Timeline, apigen.ContextUsageTimelineEntry{
			RequestId:        fromPGUUID(row.RequestID),
			TurnId:           fromPGUUID(row.TurnID),
			CreatedAt:        row.CreatedAt.Time,
			Model:            row.Model,
			InputTokens:      row.InputTokens,
			OutputTokens:     row.OutputTokens,
			CacheReadTokens:  row.CacheTokens,
			CacheWriteTokens: row.CacheWriteTokens,
			UsageKnown:       row.UsageKnown.Valid && row.UsageKnown.Bool,
			Primary:          row.ToolCount > 0,
		})
	}
	selected := requestID
	if !selected.Valid {
		selected = defaultContextRequest(rows)
	}
	extended := false
	if selected.Valid {
		detail, err := s.queries.GetContextUsageRequest(ctx, db.GetContextUsageRequestParams{
			WorkspaceID: ws.ID, RequestID: selected, ConversationID: conv, BotID: bot, ThreadRootID: threadRoot,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, s.logger, http.StatusNotFound, "chat.not_found", "request not found in this chat")
			return
		}
		if err != nil {
			s.chatFailure(w)
			return
		}
		request := contextUsageRequest(detail)
		out.Selected = &request
		out.Model = detail.Model
		extended = detail.ExtendedContext
	}
	if target.LlmProvider == bots.OpenAICompatibleProvider && target.LlmContextWindow.Valid && target.LlmContextWindow.Int32 > 0 {
		window := int64(target.LlmContextWindow.Int32)
		source := apigen.ContextUsageContextWindowSource("bot_setting")
		out.ContextWindow, out.ContextWindowSource = &window, &source
	} else if window, known := contextprofile.ContextWindow(out.Model, extended); known {
		source := apigen.ContextUsageContextWindowSource("model_table")
		out.ContextWindow, out.ContextWindowSource = &window, &source
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

// defaultContextRequest picks the newest request of the latest turn that
// carried tool definitions. CLIs also make side calls without tools, such as
// title generation, which say little about the working context.
func defaultContextRequest(rows []db.ListContextUsageRequestsRow) pgtype.UUID {
	if len(rows) == 0 {
		return pgtype.UUID{}
	}
	latestTurn := rows[0].TurnID
	for _, row := range rows {
		if row.TurnID != latestTurn {
			break
		}
		if row.ToolCount > 0 {
			return row.RequestID
		}
	}
	return rows[0].RequestID
}

func contextUsageRequest(row db.GetContextUsageRequestRow) apigen.ContextUsageRequest {
	var profile contextprofile.Profile
	// A profile from another version or a damaged row shows totals only.
	if json.Unmarshal(row.Profile, &profile) != nil || profile.Version != contextprofile.Version {
		profile = contextprofile.Profile{Protocol: row.Protocol}
	}
	known := row.UsageKnown.Valid && row.UsageKnown.Bool
	scale := contextprofile.NewScale(profile, row.InputTokens, known)
	out := apigen.ContextUsageRequest{
		RequestId:          fromPGUUID(row.RequestID),
		TurnId:             fromPGUUID(row.TurnID),
		CreatedAt:          row.CreatedAt.Time,
		Model:              row.Model,
		Protocol:           apigen.ContextUsageRequestProtocol(row.Protocol),
		ExtendedContext:    row.ExtendedContext,
		MessageCount:       int(row.MessageCount),
		ToolCount:          int(row.ToolCount),
		InputTokens:        row.InputTokens,
		OutputTokens:       row.OutputTokens,
		CacheReadTokens:    row.CacheTokens,
		CacheWriteTokens:   row.CacheWriteTokens,
		UsageKnown:         known,
		Estimated:          !scale.Reported,
		ProviderState:      profile.ProviderState,
		Categories:         []apigen.ContextUsageCategory{},
		Tools:              make([]apigen.ContextUsageTool, 0, len(profile.Tools)),
		ToolsOmitted:       profile.ToolsOmitted,
		ToolResults:        make([]apigen.ContextUsageToolResult, 0, len(profile.ToolResults)),
		ToolResultsOmitted: profile.ToolResultsOmitted,
		Images: apigen.ContextUsageImages{
			Count:       profile.Images.Count,
			Tokens:      scale.Tokens(profile.Images.EstimatedTokens),
			Unestimated: profile.Images.Unestimated,
		},
		PromptSections: []apigen.ContextUsagePromptSection{},
	}
	for _, row := range contextprofile.Breakdown(profile, scale, row.InputTokens) {
		out.Categories = append(out.Categories, apigen.ContextUsageCategory{
			Category: apigen.ContextUsageCategoryCategory(row.Category), Bytes: row.Bytes, Tokens: row.Tokens,
		})
	}
	for _, tool := range profile.Tools {
		out.Tools = append(out.Tools, apigen.ContextUsageTool{Name: tool.Name, Bytes: tool.Bytes, Tokens: scale.Bytes(tool.Bytes)})
	}
	for _, result := range profile.ToolResults {
		out.ToolResults = append(out.ToolResults, apigen.ContextUsageToolResult{
			Name: result.Name, Count: result.Count, Bytes: result.Bytes, Images: result.Images,
			Tokens: scale.Bytes(result.Bytes) + scale.Tokens(result.ImageTokens),
		})
	}
	var sections contextprofile.PromptSections
	if len(row.PromptSections) > 0 && json.Unmarshal(row.PromptSections, &sections) == nil && sections.Version == contextprofile.Version {
		resumed := sections.Resumed
		out.Resumed = &resumed
		for _, section := range sections.Sections {
			if !promptSectionKeys[section.Key] || section.Bytes < 0 {
				continue
			}
			bytes := int64(section.Bytes)
			out.PromptSections = append(out.PromptSections, apigen.ContextUsagePromptSection{
				Section: apigen.ContextUsagePromptSectionSection(section.Key), Bytes: bytes, Tokens: scale.Bytes(bytes),
			})
		}
	}
	return out
}

// optionalUUIDQuery parses an optional UUID query parameter. An empty value
// means absent; anything else must be a valid, non-nil UUID.
func optionalUUIDQuery(r *http.Request, name string) (pgtype.UUID, bool) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return pgtype.UUID{}, true
	}
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		return pgtype.UUID{}, false
	}
	return toPGUUID(id), true
}
