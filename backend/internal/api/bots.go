// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"bytes"
	"errors"
	"net/http"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/roletemplates"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func validateBotGoogleCloudProject(provider string, requested *string, current string) (string, string) {
	project := current
	if provider != bots.AgyCloudProvider && requested == nil {
		project = ""
	}
	if requested != nil {
		project = strings.TrimSpace(*requested)
	}
	if provider == bots.AgyCloudProvider {
		if !bots.ValidGoogleCloudProject(project) {
			return "", "googleCloudProject must be a valid Google Cloud project ID (6-30 lowercase letters, digits, or hyphens)"
		}
		return project, ""
	}
	if project != "" {
		return "", "googleCloudProject is only allowed when llmProvider is google-cloud"
	}
	return "", ""
}

// botEndpointSettings holds the bot columns for a workspace LLM endpoint.
// Pi bots use it as their model server (ADR-0059); Claude Code, Codex and
// agy bots may route through it as an AI gateway (ADR-0064). The context
// window and image flag only describe Pi models.
type botEndpointSettings struct {
	endpointID    pgtype.UUID
	contextWindow pgtype.Int4
	imageInput    bool
}

// resolveBotEndpointSettings merges requested endpoint fields into current.
// Providers that cannot use an endpoint must not carry one, so a provider
// change clears it and an explicit value is a validation error. The endpoint
// must belong to the workspace, or it is reported as not found, and it must
// serve the protocol of the provider's runner.
func (s *server) resolveBotEndpointSettings(w http.ResponseWriter, r *http.Request, q *db.Queries, workspaceID pgtype.UUID, provider string, endpointID *uuid.UUID, clearEndpoint bool, contextWindow *int32, imageInput *bool, current botEndpointSettings) (botEndpointSettings, bool) {
	protocol := bots.GatewayProtocolFor(provider)
	if protocol == "" {
		if endpointID != nil || clearEndpoint || contextWindow != nil || imageInput != nil {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "llmEndpointId is only allowed for openai-compatible, Claude Code, Codex and agy (Gemini API key) bots")
			return botEndpointSettings{}, false
		}
		return botEndpointSettings{}, true
	}
	piEndpoint := provider == bots.OpenAICompatibleProvider
	if !piEndpoint && (contextWindow != nil || imageInput != nil) {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "llmContextWindow and llmImageInput are only allowed when llmProvider is openai-compatible")
		return botEndpointSettings{}, false
	}
	if clearEndpoint && endpointID != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "llmEndpointId and clearLlmEndpoint cannot be combined")
		return botEndpointSettings{}, false
	}
	next := current
	if !piEndpoint {
		next.contextWindow, next.imageInput = pgtype.Int4{}, false
	}
	if clearEndpoint {
		next.endpointID = pgtype.UUID{}
	}
	if endpointID != nil {
		next.endpointID = toPGUUID(*endpointID)
	}
	if !next.endpointID.Valid {
		if piEndpoint {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "llmEndpointId is required when llmProvider is openai-compatible")
			return botEndpointSettings{}, false
		}
		return botEndpointSettings{}, true
	}
	if contextWindow != nil {
		if !bots.ValidEndpointContextWindow(int(*contextWindow)) {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "llmContextWindow must be from 2048 to 2000000 tokens")
			return botEndpointSettings{}, false
		}
		next.contextWindow = pgtype.Int4{Int32: *contextWindow, Valid: true}
	}
	if imageInput != nil {
		next.imageInput = *imageInput
	}
	row, err := q.GetLLMEndpoint(r.Context(), db.GetLLMEndpointParams{WorkspaceID: workspaceID, ID: next.endpointID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, s.logger, http.StatusNotFound, "llm_endpoint.not_found", "LLM endpoint not found")
			return botEndpointSettings{}, false
		}
		s.logger.Error("load llm endpoint for bot", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to load LLM endpoint")
		return botEndpointSettings{}, false
	}
	protocols := llmEndpointGateway{anthropicBaseURL: row.AnthropicBaseUrl, geminiBaseURL: row.GeminiBaseUrl, openaiResponses: row.OpenaiResponses}.protocols(row.BaseUrl)
	if _, served := protocols.BaseURL(protocol); !served {
		writeError(w, s.logger, http.StatusBadRequest, "llm_endpoint.protocol_unsupported", "this LLM endpoint does not serve the protocol that the selected provider needs")
		return botEndpointSettings{}, false
	}
	return next, true
}

func (s *server) validateBotTurnTimeout(w http.ResponseWriter, minutes *api.BotTurnTimeoutMinutes) (pgtype.Int4, bool) {
	if minutes == nil {
		return pgtype.Int4{}, true
	}
	if !bots.ValidTurnTimeoutMinutes(*minutes) {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "turnTimeoutMinutes must be a whole number from 1 to 120")
		return pgtype.Int4{}, false
	}
	return pgtype.Int4{Int32: *minutes, Valid: true}, true
}

func (s *server) handleListBots(w http.ResponseWriter, r *http.Request) {
	wsRow, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}

	rows, err := s.queries.ListBotsByWorkspace(r.Context(), wsRow.ID)
	if err != nil {
		s.logger.Error("list bots", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to list bots")
		return
	}

	envRows, envErr := s.queries.ListEnvironmentsByWorkspace(r.Context(), wsRow.ID)
	envByBot := make(map[uuid.UUID]db.Environment, len(envRows))
	if envErr == nil {
		for _, env := range envRows {
			envByBot[fromPGUUID(env.BotID)] = env
		}
	}

	activities, activityErr := s.queries.ListRunningBotActivity(r.Context(), wsRow.ID)
	if activityErr != nil {
		s.chatFailure(w)
		return
	}
	activityByBot := make(map[uuid.UUID]string, len(activities))
	for _, a := range activities {
		activityByBot[fromPGUUID(a.BotID)] = a.Activity
	}
	unresolvedRows, unresolvedErr := s.queries.CountUnresolvedUsageByWorkspaceBots(r.Context(), wsRow.ID)
	if unresolvedErr != nil {
		s.chatFailure(w)
		return
	}
	unresolvedByBot := make(map[uuid.UUID]int, len(unresolvedRows))
	for _, row := range unresolvedRows {
		unresolvedByBot[fromPGUUID(row.BotID)] = int(max(row.UnresolvedCount, 0))
	}
	out := make([]api.Bot, 0, len(rows))
	for _, b := range rows {
		var envPtr *db.Environment
		if env, exists := envByBot[fromPGUUID(b.ID)]; exists {
			envCopy := env
			envPtr = &envCopy
		}
		converted := toAPIBotWithEnv(b, envPtr)
		unresolved := unresolvedByBot[fromPGUUID(b.ID)]
		converted.UnresolvedUsageCount = &unresolved
		if activity := activityByBot[fromPGUUID(b.ID)]; activity != "" {
			converted.Status = api.BotStatus(activity)
			converted.Mood = api.AvatarMood(activity)
		}
		out = append(out, converted)
	}
	writeJSON(w, s.logger, http.StatusOK, api.BotListResponse{Bots: out})
}

func (s *server) handleCreateBot(w http.ResponseWriter, r *http.Request) {
	wsRow, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionCreateBot)
	if !ok {
		return
	}

	var req api.CreateBotRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}

	name, nameOK := validateBotName(req.Name)
	if !nameOK {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "name must be 1..100 characters")
		return
	}
	if err := bots.ValidateAvatarSeed(req.AvatarSeed); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	if !req.LlmMode.Valid() {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid llmMode")
		return
	}
	provider := strings.TrimSpace(req.LlmProvider)
	if cli, _ := bots.RunnerForProvider(provider); cli == "" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "unsupported llmProvider")
		return
	}
	model, modelOK := validateNonEmptyMax(req.LlmModel, 100)
	if !modelOK {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "llmModel must be 1..100 characters")
		return
	}

	if provider == "openrouter" && !bots.ValidOpenRouterModel(model) {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "OpenRouter requires a provider/model identifier")
		return
	}
	if provider == bots.OpenAICompatibleProvider && !bots.ValidEndpointModel(model) {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "llmModel must not contain spaces or control characters")
		return
	}
	googleCloudProject, projErr := validateBotGoogleCloudProject(provider, req.GoogleCloudProject, "")
	if projErr != "" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", projErr)
		return
	}
	endpoint, ok := s.resolveBotEndpointSettings(w, r, s.queries, wsRow.ID, provider, req.LlmEndpointId, false, req.LlmContextWindow, req.LlmImageInput, botEndpointSettings{})
	if !ok {
		return
	}
	llmEffort, effortErr := resolveBotEffort(provider, req.LlmEffort, pgtype.Text{})
	if effortErr != "" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", effortErr)
		return
	}
	summary, summaryErr := resolveBotSummarySettings(provider, req.SummaryModel, req.SummaryEffort, botSummarySettings{})
	if summaryErr != "" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", summaryErr)
		return
	}

	driver := api.DriverType(wsRow.DefaultDriver)
	if req.DriverType != nil {
		if !req.DriverType.Valid() {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid driverType")
			return
		}
		driver = *req.DriverType
	}
	replyLang, langOK := validateLocale(req.ReplyLanguage, wsRow.DefaultLocale)
	if !langOK {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "replyLanguage must be at most 10 characters")
		return
	}
	turnTimeout, ok := s.validateBotTurnTimeout(w, req.TurnTimeoutMinutes)
	if !ok {
		return
	}
	var rawAskRules []api.AskBeforeRule
	if req.AskBefore != nil {
		rawAskRules = *req.AskBefore
	}
	askBefore, err := canonicalAskBefore(rawAskRules, false)
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.logger.Error("begin create bot tx", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to create bot")
		return
	}
	defer rollbackTx(r.Context(), tx)

	txq := s.queries.WithTx(tx)
	role, ok := s.resolveBotRole(w, r, txq, fromPGUUID(wsRow.ID), botRoleRequest{
		description: req.Description, templateID: req.RoleTemplateId, addition: req.RoleAddition,
	}, botRole{})
	if !ok {
		return
	}
	botRow, err := txq.CreateBot(r.Context(), db.CreateBotParams{
		WorkspaceID:        wsRow.ID,
		OwnerUserID:        toPGUUID(claims.Subject),
		Name:               name,
		Description:        role.description,
		RoleTemplateID:     role.templateID,
		RoleAddition:       role.addition,
		AvatarSeed:         req.AvatarSeed,
		LlmMode:            string(req.LlmMode),
		LlmProvider:        provider,
		LlmModel:           model,
		GoogleCloudProject: googleCloudProject,
		DriverType:         string(driver),
		ReplyLanguage:      replyLang,
		TurnTimeoutMinutes: turnTimeout,
		AskBefore:          askBefore,
		LlmEndpointID:      endpoint.endpointID,
		LlmContextWindow:   endpoint.contextWindow,
		LlmImageInput:      endpoint.imageInput,
		SummaryModel:       summary.model,
		SummaryEffort:      summary.effort,
		LlmEffort:          llmEffort,
	})
	if err != nil {
		if isForeignKeyViolation(err) {
			// The endpoint was deleted between validation and insert.
			writeError(w, s.logger, http.StatusNotFound, "llm_endpoint.not_found", "LLM endpoint not found")
			return
		}
		s.logger.Error("create bot", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to create bot")
		return
	}

	wsUUID := fromPGUUID(wsRow.ID)
	botUUID := fromPGUUID(botRow.ID)
	actorUUID := claims.Subject
	if err := recordAudit(r.Context(), txq, &wsUUID, &actorUUID, "bot.created", "bot", &botUUID, map[string]any{
		"name": name,
	}); err != nil {
		s.logger.Error("audit bot creation", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to record audit log")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		s.logger.Error("commit create bot", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to create bot")
		return
	}

	writeJSON(w, s.logger, http.StatusCreated, toAPIBot(botRow))
}

func (s *server) handleGetBot(w http.ResponseWriter, r *http.Request) {
	wsRow, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}

	botID, err := uuid.Parse(chi.URLParam(r, "botID"))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid bot identifier")
		return
	}

	botRow, err := s.queries.GetBotByWorkspaceAndID(r.Context(), db.GetBotByWorkspaceAndIDParams{
		WorkspaceID: wsRow.ID,
		ID:          toPGUUID(botID),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, s.logger, http.StatusNotFound, "bot.not_found", "bot not found")
			return
		}
		s.logger.Error("get bot", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to load bot")
		return
	}

	var envPtr *db.Environment
	if envRow, envErr := s.queries.GetEnvironmentByWorkspaceAndBot(r.Context(), db.GetEnvironmentByWorkspaceAndBotParams{
		WorkspaceID: wsRow.ID,
		ID:          botRow.ID,
	}); envErr == nil {
		envCopy := environmentFromRow(envRow)
		envPtr = &envCopy
	}

	missingPrice, err := missingEnvironmentModelPrice(r.Context(), s.queries, botRow)
	if err != nil {
		s.environmentFailure(w, err)
		return
	}
	converted := toAPIBotWithEnv(botRow, envPtr)
	converted.MissingModelPrice = missingPrice
	unresolvedCount, unresolvedErr := s.queries.CountUnresolvedUsageForBot(r.Context(), db.CountUnresolvedUsageForBotParams{
		WorkspaceID: wsRow.ID,
		BotID:       botRow.ID,
	})
	if unresolvedErr != nil {
		s.chatFailure(w)
		return
	}
	unresolved := int(max(unresolvedCount, 0))
	converted.UnresolvedUsageCount = &unresolved
	activities, activityErr := s.queries.ListRunningBotActivity(r.Context(), wsRow.ID)
	if activityErr != nil {
		s.chatFailure(w)
		return
	}
	for _, a := range activities {
		if a.BotID == botRow.ID {
			converted.Status = api.BotStatus(a.Activity)
			converted.Mood = api.AvatarMood(a.Activity)
		}
	}
	writeJSON(w, s.logger, http.StatusOK, converted)
}

func (s *server) handleUpdateBot(w http.ResponseWriter, r *http.Request) {
	wsRow, claims, actorRole, ok := s.loadWorkspaceMembership(w, r, "")
	if !ok {
		return
	}

	botID, err := uuid.Parse(chi.URLParam(r, "botID"))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid bot identifier")
		return
	}

	var req api.UpdateBotRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}

	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.logger.Error("begin update bot tx", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update bot")
		return
	}
	defer rollbackTx(r.Context(), tx)

	txq := s.queries.WithTx(tx)
	if req.RoleTemplateId != nil || req.RoleAddition != nil {
		// This lock must come before the bot lock, see roletemplates.Lock.
		if err := roletemplates.Lock(r.Context(), txq, fromPGUUID(wsRow.ID)); err != nil {
			s.writeRoleTemplateError(w, err)
			return
		}
	}
	existing, err := txq.LockBotByWorkspaceAndID(r.Context(), db.LockBotByWorkspaceAndIDParams{
		WorkspaceID: wsRow.ID,
		ID:          toPGUUID(botID),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, s.logger, http.StatusNotFound, "bot.not_found", "bot not found")
			return
		}
		s.logger.Error("load bot for update", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update bot")
		return
	}

	isBotOwner := existing.OwnerUserID.Valid && fromPGUUID(existing.OwnerUserID) == claims.Subject
	if !workspaces.Can(actorRole, workspaces.ActionManageBot, isBotOwner) {
		writeError(w, s.logger, http.StatusForbidden, "auth.forbidden", "insufficient permissions to update this bot")
		return
	}
	turnTimeout, ok := s.validateBotTurnTimeout(w, req.TurnTimeoutMinutes)
	if !ok {
		return
	}

	askBefore := existing.AskBefore
	if len(bytes.TrimSpace(askBefore)) == 0 {
		askBefore = []byte("[]")
	}
	if req.AskBefore != nil {
		var askErr error
		askBefore, askErr = canonicalAskBefore(*req.AskBefore, false)
		if askErr != nil {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", askErr.Error())
			return
		}
	}

	params := db.UpdateBotByWorkspaceAndIDParams{
		WorkspaceID:        wsRow.ID,
		ID:                 existing.ID,
		Name:               existing.Name,
		Description:        existing.Description,
		RoleTemplateID:     existing.RoleTemplateID,
		RoleAddition:       existing.RoleAddition,
		AvatarSeed:         existing.AvatarSeed,
		LlmMode:            existing.LlmMode,
		LlmProvider:        existing.LlmProvider,
		LlmModel:           existing.LlmModel,
		GoogleCloudProject: existing.GoogleCloudProject,
		DriverType:         existing.DriverType,
		ReplyLanguage:      existing.ReplyLanguage,
		TurnTimeoutMinutes: turnTimeout,
		AskBefore:          askBefore,
		LlmEndpointID:      existing.LlmEndpointID,
		LlmContextWindow:   existing.LlmContextWindow,
		LlmImageInput:      existing.LlmImageInput,
		SummaryModel:       existing.SummaryModel,
		SummaryEffort:      existing.SummaryEffort,
		LlmEffort:          existing.LlmEffort,
	}

	if req.Name != nil {
		name, nameOK := validateBotName(*req.Name)
		if !nameOK {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "name must be 1..100 characters")
			return
		}
		params.Name = name
	}
	role, ok := s.resolveBotRole(w, r, txq, fromPGUUID(wsRow.ID), botRoleRequest{
		description: req.Description, templateID: req.RoleTemplateId, addition: req.RoleAddition,
		clear: req.ClearRoleTemplate != nil && *req.ClearRoleTemplate,
	}, botRole{description: existing.Description, templateID: existing.RoleTemplateID, addition: existing.RoleAddition})
	if !ok {
		return
	}
	params.Description, params.RoleTemplateID, params.RoleAddition = role.description, role.templateID, role.addition
	if req.AvatarSeed != nil {
		if err := bots.ValidateAvatarSeed(*req.AvatarSeed); err != nil {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
		params.AvatarSeed = *req.AvatarSeed
	}
	if req.LlmMode != nil {
		if !req.LlmMode.Valid() {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid llmMode")
			return
		}
		params.LlmMode = string(*req.LlmMode)
	}
	if req.LlmProvider != nil {
		prov := strings.TrimSpace(*req.LlmProvider)
		if cli, _ := bots.RunnerForProvider(prov); cli == "" {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "unsupported llmProvider")
			return
		}
		params.LlmProvider = prov
	}
	if req.LlmModel != nil {
		model, modelOK := validateNonEmptyMax(*req.LlmModel, 100)
		if !modelOK {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "llmModel must be 1..100 characters")
			return
		}
		params.LlmModel = model
	}
	if (req.LlmProvider != nil || req.LlmModel != nil) && params.LlmProvider == "openrouter" && !bots.ValidOpenRouterModel(params.LlmModel) {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "OpenRouter requires a provider/model identifier")
		return
	}
	if (req.LlmProvider != nil || req.LlmModel != nil) && params.LlmProvider == bots.OpenAICompatibleProvider && !bots.ValidEndpointModel(params.LlmModel) {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "llmModel must not contain spaces or control characters")
		return
	}
	nextProject, projErr := validateBotGoogleCloudProject(params.LlmProvider, req.GoogleCloudProject, existing.GoogleCloudProject)
	if projErr != "" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", projErr)
		return
	}
	params.GoogleCloudProject = nextProject
	// A provider change keeps the binding only if the new runner can use the
	// endpoint; the protocol check below refuses one it cannot.
	currentEndpoint := botEndpointSettings{endpointID: existing.LlmEndpointID, contextWindow: existing.LlmContextWindow, imageInput: existing.LlmImageInput}
	clearEndpoint := req.ClearLlmEndpoint != nil && *req.ClearLlmEndpoint
	endpoint, ok := s.resolveBotEndpointSettings(w, r, txq, wsRow.ID, params.LlmProvider, req.LlmEndpointId, clearEndpoint, req.LlmContextWindow, req.LlmImageInput, currentEndpoint)
	if !ok {
		return
	}
	params.LlmEndpointID, params.LlmContextWindow, params.LlmImageInput = endpoint.endpointID, endpoint.contextWindow, endpoint.imageInput
	// Each provider's models support other levels, so an effort chosen for the
	// old provider could make every turn of the new one fail.
	currentEffort := existing.LlmEffort
	if params.LlmProvider != existing.LlmProvider {
		currentEffort = pgtype.Text{}
	}
	llmEffort, effortErr := resolveBotEffort(params.LlmProvider, req.LlmEffort, currentEffort)
	if effortErr != "" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", effortErr)
		return
	}
	params.LlmEffort = llmEffort
	// A summary model belongs to the provider. Switching the provider without
	// naming a new summary model turns summaries off instead of keeping a
	// model ID the new provider does not know.
	currentSummary := botSummarySettings{model: existing.SummaryModel, effort: existing.SummaryEffort}
	if params.LlmProvider != existing.LlmProvider && req.SummaryModel == nil {
		currentSummary = botSummarySettings{}
	}
	summary, summaryErr := resolveBotSummarySettings(params.LlmProvider, req.SummaryModel, req.SummaryEffort, currentSummary)
	if summaryErr != "" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", summaryErr)
		return
	}
	params.SummaryModel, params.SummaryEffort = summary.model, summary.effort
	if req.DriverType != nil {
		if !req.DriverType.Valid() {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid driverType")
			return
		}
		params.DriverType = string(*req.DriverType)
	}
	if req.ReplyLanguage != nil {
		lang, langOK := validateLocale(req.ReplyLanguage, existing.ReplyLanguage)
		if !langOK || strings.TrimSpace(*req.ReplyLanguage) == "" {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "replyLanguage must be 1..10 characters")
			return
		}
		params.ReplyLanguage = lang
	}

	updated, err := txq.UpdateBotByWorkspaceAndID(r.Context(), params)
	if err != nil {
		if isForeignKeyViolation(err) {
			writeError(w, s.logger, http.StatusNotFound, "llm_endpoint.not_found", "LLM endpoint not found")
			return
		}
		s.logger.Error("update bot", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update bot")
		return
	}

	missingPrice, err := missingEnvironmentModelPrice(r.Context(), txq, updated)
	if err != nil {
		s.environmentFailure(w, err)
		return
	}
	var envPtr *db.Environment
	envRow, envErr := txq.GetEnvironmentByWorkspaceAndBot(r.Context(), db.GetEnvironmentByWorkspaceAndBotParams{
		WorkspaceID: wsRow.ID,
		ID:          existing.ID,
	})
	switch {
	case envErr == nil:
		env := environmentFromRow(envRow)
		envPtr = &env
	case !errors.Is(envErr, pgx.ErrNoRows):
		s.environmentFailure(w, envErr)
		return
	}

	wsUUID := fromPGUUID(wsRow.ID)
	actorUUID := claims.Subject
	if err := recordAudit(r.Context(), txq, &wsUUID, &actorUUID, "bot.updated", "bot", &botID, map[string]any{
		"name": updated.Name,
	}); err != nil {
		s.logger.Error("audit bot update", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to record audit log")
		return
	}

	if missingPrice != nil && envPtr != nil && envPtr.Status == string(compute.StatusRunning) {
		stopped, err := stopEnvironment(r.Context(), txq, s.compute, updated, envPtr.EnvID, &actorUUID, "environment.stopped_missing_model_price")
		if err != nil {
			s.logger.Error("stop sandbox after model change", "bot_id", botID, "err", err)
			s.writeComputeError(w, err, "failed to stop sandbox for the unpriced model")
			return
		}
		envPtr = &stopped
	}

	if err := tx.Commit(r.Context()); err != nil {
		s.logger.Error("commit update bot", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update bot")
		return
	}

	unresolvedCount, unresolvedErr := s.queries.CountUnresolvedUsageForBot(r.Context(), db.CountUnresolvedUsageForBotParams{
		WorkspaceID: wsRow.ID,
		BotID:       updated.ID,
	})
	if unresolvedErr != nil {
		s.chatFailure(w)
		return
	}
	unresolved := int(max(unresolvedCount, 0))
	response := toAPIBotWithEnv(updated, envPtr)
	response.MissingModelPrice = missingPrice
	response.UnresolvedUsageCount = &unresolved
	writeJSON(w, s.logger, http.StatusOK, response)
}

func (s *server) handleDeleteBot(w http.ResponseWriter, r *http.Request) {
	wsRow, claims, actorRole, ok := s.loadWorkspaceMembership(w, r, "")
	if !ok {
		return
	}

	botID, err := uuid.Parse(chi.URLParam(r, "botID"))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid bot identifier")
		return
	}

	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.logger.Error("begin delete bot tx", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete bot")
		return
	}
	defer rollbackTx(r.Context(), tx)

	txq := s.queries.WithTx(tx)
	existing, err := txq.GetBotByWorkspaceAndID(r.Context(), db.GetBotByWorkspaceAndIDParams{
		WorkspaceID: wsRow.ID,
		ID:          toPGUUID(botID),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, s.logger, http.StatusNotFound, "bot.not_found", "bot not found")
			return
		}
		s.logger.Error("load bot for delete", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete bot")
		return
	}

	isBotOwner := existing.OwnerUserID.Valid && fromPGUUID(existing.OwnerUserID) == claims.Subject
	if !workspaces.Can(actorRole, workspaces.ActionManageBot, isBotOwner) {
		writeError(w, s.logger, http.StatusForbidden, "auth.forbidden", "insufficient permissions to delete this bot")
		return
	}

	if envRow, envErr := txq.GetEnvironmentByWorkspaceAndBot(r.Context(), db.GetEnvironmentByWorkspaceAndBotParams{
		WorkspaceID: wsRow.ID,
		ID:          existing.ID,
	}); envErr == nil && strings.TrimSpace(envRow.EnvID) != "" && s.compute != nil {
		if destroyErr := s.compute.DestroyEnvironment(r.Context(), compute.EnvID(envRow.EnvID)); destroyErr != nil && !errors.Is(destroyErr, compute.ErrEnvironmentNotFound) {
			s.logger.Warn("failed to destroy sandbox container during bot deletion", "err", destroyErr, "env_id", envRow.EnvID)
		}
	}

	touchingGrants, grantErr := txq.ListSandboxHTTPGrantsTouchingBot(r.Context(), db.ListSandboxHTTPGrantsTouchingBotParams{
		WorkspaceID: wsRow.ID,
		SourceBotID: existing.ID,
	})
	if grantErr != nil {
		s.logger.Error("list sandbox grants touching bot", "err", grantErr)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete bot")
		return
	}

	affected, err := txq.DeleteBotByWorkspaceAndID(r.Context(), db.DeleteBotByWorkspaceAndIDParams{
		WorkspaceID: wsRow.ID,
		ID:          existing.ID,
	})
	if err != nil {
		s.logger.Error("delete bot", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete bot")
		return
	}
	if affected == 0 {
		writeError(w, s.logger, http.StatusNotFound, "bot.not_found", "bot not found")
		return
	}

	wsUUID := fromPGUUID(wsRow.ID)
	actorUUID := claims.Subject
	if err := recordAudit(r.Context(), txq, &wsUUID, &actorUUID, "bot.deleted", "bot", &botID, map[string]any{
		"name": existing.Name,
	}); err != nil {
		s.logger.Error("audit bot deletion", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to record audit log")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		s.logger.Error("commit delete bot", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete bot")
		return
	}
	for _, g := range touchingGrants {
		s.revokeSandboxGrantStreams(r.Context(), wsUUID, fromPGUUID(g.SourceBotID), fromPGUUID(g.ID))
	}
	if s.sandboxStreams != nil {
		s.sandboxStreams.RevokeBot(wsUUID, botID)
	}
	if s.authBroker != nil {
		if bErr := s.authBroker.RevokeBotSessions(r.Context(), wsUUID, botID); bErr != nil {
			s.logger.Warn("failed to revoke isolated broker sessions during bot deletion", "err", bErr, "bot_id", botID.String())
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

func validateBotName(raw string) (string, bool) {
	return validateNonEmptyMax(raw, 100)
}

func validateNonEmptyMax(raw string, maxLen int) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 1 || len(trimmed) > maxLen {
		return "", false
	}
	return trimmed, true
}

// resolveBotEffort applies a requested turn effort on top of the current one
// and validates it for provider (ADR-0072). default is stored as NULL. It
// returns a validation message instead of an error, so handlers can answer 400.
func resolveBotEffort(provider string, effort *api.LlmEffort, current pgtype.Text) (pgtype.Text, string) {
	next := current
	if effort != nil {
		if !effort.Valid() {
			return current, "llmEffort must be default, low, medium, high, xhigh or max"
		}
		next = pgtype.Text{}
		if *effort != api.LlmEffort("default") {
			next = pgtype.Text{String: string(*effort), Valid: true}
		}
	}
	if next.Valid && !bots.EffortSupported(provider) {
		return current, "llmEffort is not available for this llmProvider"
	}
	return next, ""
}

// botSummarySettings are the stored summary model and effort of a bot.
type botSummarySettings struct {
	model, effort pgtype.Text
}

// resolveBotSummarySettings applies requested summary settings on top of the
// current ones and validates them for provider (ADR-0062). An empty model
// turns model summaries off and clears the effort. It returns a validation
// message instead of an error, so handlers can answer 400.
func resolveBotSummarySettings(provider string, model *string, effort *api.SummaryEffort, current botSummarySettings) (botSummarySettings, string) {
	next := current
	if model != nil {
		next.model = pgtype.Text{}
		if trimmed := strings.TrimSpace(*model); trimmed != "" {
			next.model = pgtype.Text{String: trimmed, Valid: true}
		}
	}
	if effort != nil {
		if !effort.Valid() {
			return next, "summaryEffort must be default, low, medium or high"
		}
		next.effort = pgtype.Text{}
		if *effort != api.SummaryEffort("default") {
			next.effort = pgtype.Text{String: string(*effort), Valid: true}
		}
	}
	if !next.model.Valid {
		if effort != nil && next.effort.Valid {
			return next, "summaryEffort requires summaryModel"
		}
		return botSummarySettings{}, ""
	}
	if !bots.SummarySupported(provider) {
		return next, "summaryModel is not available for this llmProvider"
	}
	if !bots.ValidSummaryModel(provider, next.model.String) {
		return next, "summaryModel must be a valid model identifier for this llmProvider"
	}
	if next.effort.Valid && !bots.SummaryEffortSupported(provider) {
		return next, "summaryEffort is not available for this llmProvider"
	}
	return next, ""
}
