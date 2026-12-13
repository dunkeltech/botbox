// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/llmendpoints"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	maxLLMEndpointKeyBytes = 4096
	// llmEndpointModelsTimeout keeps the bot editor responsive when a local
	// model server is down or busy loading a model.
	llmEndpointModelsTimeout = 5 * time.Second
)

type llmEndpointRow struct {
	db.LlmEndpoint
	BotCount int32
}

func toAPILLMEndpoint(row llmEndpointRow) api.LLMEndpoint {
	hasKey := len(row.EncryptedValue) > 0
	out := api.LLMEndpoint{
		Id:              fromPGUUID(row.ID),
		WorkspaceId:     fromPGUUID(row.WorkspaceID),
		Name:            row.Name,
		BaseUrl:         row.BaseUrl,
		HasApiKey:       hasKey,
		OpenaiResponses: row.OpenaiResponses,
		AuthHeader:      row.AuthHeader,
		BotCount:        row.BotCount,
		CreatedAt:       row.CreatedAt.Time,
		UpdatedAt:       row.UpdatedAt.Time,
	}
	if row.AnthropicBaseUrl.Valid {
		out.AnthropicBaseUrl = &row.AnthropicBaseUrl.String
	}
	if row.GeminiBaseUrl.Valid {
		out.GeminiBaseUrl = &row.GeminiBaseUrl.String
	}
	if row.AnthropicSubscriptionHeader.Valid {
		out.AnthropicSubscriptionHeader = &row.AnthropicSubscriptionHeader.String
	}
	var expires time.Time
	if row.TokenExpiresAt.Valid {
		expires = row.TokenExpiresAt.Time
		out.TokenExpiresAt = &expires
	}
	out.TokenStatus = api.LLMEndpointTokenStatus(llmendpoints.TokenStatus(hasKey, expires, time.Now()))
	return out
}

// llmEndpointGateway holds the AI gateway columns of an endpoint (ADR-0064).
type llmEndpointGateway struct {
	anthropicBaseURL pgtype.Text
	geminiBaseURL    pgtype.Text
	openaiResponses  bool
	authHeader       string
	tokenExpiresAt   pgtype.Timestamptz
	// subscriptionHeader carries the gateway token next to a Claude
	// subscription; unset means subscriptions do not use this gateway.
	subscriptionHeader pgtype.Text
}

// gatewayInput is the optional gateway part of a create or update request.
// A nil field keeps the current value; an empty base URL removes it.
type gatewayInput struct {
	anthropicBaseURL *string
	geminiBaseURL    *string
	openaiResponses  *bool
	authHeader       *string
	tokenExpiresAt   *time.Time
	clearExpiry      bool
	// subscriptionHeader is empty to stop subscriptions through the gateway.
	subscriptionHeader *string
}

// applyGatewayInput validates in and merges it into current. The returned
// message is safe to show; it never contains a token.
func applyGatewayInput(current llmEndpointGateway, in gatewayInput) (llmEndpointGateway, string) {
	next := current
	optionalURL := func(raw *string, field string, dst *pgtype.Text) string {
		if raw == nil {
			return ""
		}
		if strings.TrimSpace(*raw) == "" {
			*dst = pgtype.Text{}
			return ""
		}
		normalized, err := llmendpoints.NormalizeBaseURL(*raw)
		if err != nil {
			return field + " must be an http or https URL without credentials, query, or fragment"
		}
		*dst = pgtype.Text{String: normalized, Valid: true}
		return ""
	}
	if msg := optionalURL(in.anthropicBaseURL, "anthropicBaseUrl", &next.anthropicBaseURL); msg != "" {
		return next, msg
	}
	if msg := optionalURL(in.geminiBaseURL, "geminiBaseUrl", &next.geminiBaseURL); msg != "" {
		return next, msg
	}
	if in.openaiResponses != nil {
		next.openaiResponses = *in.openaiResponses
	}
	if in.authHeader != nil {
		header, ok := llmendpoints.NormalizeAuthHeader(*in.authHeader)
		if !ok {
			return next, "authHeader must be a header name such as authorization or x-gateway-key; framing, proxy and provider protocol headers are not allowed"
		}
		next.authHeader = header
	}
	if in.clearExpiry && in.tokenExpiresAt != nil {
		return next, "tokenExpiresAt and clearTokenExpiresAt cannot be combined"
	}
	if in.clearExpiry {
		next.tokenExpiresAt = pgtype.Timestamptz{}
	}
	if in.tokenExpiresAt != nil {
		next.tokenExpiresAt = pgtype.Timestamptz{Time: in.tokenExpiresAt.UTC(), Valid: true}
	}
	if next.authHeader == "" {
		next.authHeader = llmendpoints.DefaultAuthHeader
	}
	if in.subscriptionHeader != nil {
		if strings.TrimSpace(*in.subscriptionHeader) == "" {
			next.subscriptionHeader = pgtype.Text{}
		} else {
			header, ok := llmendpoints.NormalizeAuthHeader(*in.subscriptionHeader)
			// The subscription token needs Authorization for itself.
			if !ok || header == llmendpoints.DefaultAuthHeader {
				return next, "anthropicSubscriptionHeader must be a header name other than authorization, such as x-gateway-key"
			}
			next.subscriptionHeader = pgtype.Text{String: header, Valid: true}
		}
	}
	if next.subscriptionHeader.Valid && !next.anthropicBaseURL.Valid {
		return next, "anthropicSubscriptionHeader requires anthropicBaseUrl"
	}
	return next, ""
}

func (g llmEndpointGateway) protocols(baseURL string) llmendpoints.Protocols {
	return llmendpoints.Protocols{
		ChatBaseURL:      baseURL,
		AnthropicBaseURL: g.anthropicBaseURL.String,
		GeminiBaseURL:    g.geminiBaseURL.String,
		Responses:        g.openaiResponses,
	}
}

func validLLMEndpointName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	return name, name != "" && len(name) <= 100 && !strings.ContainsAny(name, "\r\n\x00")
}

// validLLMEndpointKey rejects keys that could split the Authorization header.
func validLLMEndpointKey(key string) bool {
	if key == "" || len(key) > maxLLMEndpointKeyBytes {
		return false
	}
	for _, r := range key {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

func (s *server) encryptLLMEndpointKey(workspaceID, endpointID uuid.UUID, key string) (secrets.EnvelopeCiphertext, error) {
	if s.keyRing == nil {
		return secrets.EnvelopeCiphertext{}, errors.New("secret encryption unavailable")
	}
	return s.keyRing.Encrypt([]byte(key), secrets.SecretAAD(workspaceID, secrets.LLMEndpointAADScope, endpointID))
}

func (s *server) handleListLLMEndpoints(w http.ResponseWriter, r *http.Request) {
	ws, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	rows, err := s.queries.ListLLMEndpoints(r.Context(), ws.ID)
	if err != nil {
		s.logger.Error("list llm endpoints", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to list LLM endpoints")
		return
	}
	out := api.LLMEndpointList{Endpoints: make([]api.LLMEndpoint, 0, len(rows))}
	for _, row := range rows {
		out.Endpoints = append(out.Endpoints, toAPILLMEndpoint(llmEndpointRow{
			LlmEndpoint: db.LlmEndpoint{
				ID: row.ID, WorkspaceID: row.WorkspaceID, Name: row.Name, BaseUrl: row.BaseUrl,
				EncryptedValue: row.EncryptedValue, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
				AnthropicBaseUrl: row.AnthropicBaseUrl, GeminiBaseUrl: row.GeminiBaseUrl, OpenaiResponses: row.OpenaiResponses,
				AuthHeader: row.AuthHeader, TokenExpiresAt: row.TokenExpiresAt, AnthropicSubscriptionHeader: row.AnthropicSubscriptionHeader,
			},
			BotCount: row.BotCount,
		}))
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

func (s *server) handleCreateLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionManageLLMEndpoints)
	if !ok {
		return
	}
	var req api.CreateLLMEndpointRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}
	name, nameOK := validLLMEndpointName(req.Name)
	if !nameOK {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "name must be 1..100 characters")
		return
	}
	baseURL, err := llmendpoints.NormalizeBaseURL(req.BaseUrl)
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	gateway, msg := applyGatewayInput(llmEndpointGateway{authHeader: llmendpoints.DefaultAuthHeader}, gatewayInput{
		anthropicBaseURL: req.AnthropicBaseUrl, geminiBaseURL: req.GeminiBaseUrl, openaiResponses: req.OpenaiResponses,
		authHeader: req.AuthHeader, tokenExpiresAt: req.TokenExpiresAt, subscriptionHeader: req.AnthropicSubscriptionHeader,
	})
	if msg != "" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", msg)
		return
	}
	wsID := fromPGUUID(ws.ID)
	endpointID := uuid.New()
	var envelope secrets.EnvelopeCiphertext
	if req.ApiKey != nil {
		if !validLLMEndpointKey(*req.ApiKey) {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "apiKey must be 1..4096 printable characters")
			return
		}
		if envelope, err = s.encryptLLMEndpointKey(wsID, endpointID, *req.ApiKey); err != nil {
			s.logger.Error("encrypt llm endpoint key")
			writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to encrypt API key")
			return
		}
	}

	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.logger.Error("begin create llm endpoint", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to register LLM endpoint")
		return
	}
	defer rollbackTx(r.Context(), tx)
	q := s.queries.WithTx(tx)
	row, err := q.CreateLLMEndpoint(r.Context(), db.CreateLLMEndpointParams{
		ID: toPGUUID(endpointID), WorkspaceID: ws.ID, Name: name, BaseUrl: baseURL,
		KekID: envelope.KeyID, WrappedDek: envelope.WrappedDEK, EncryptedValue: envelope.Ciphertext,
		AnthropicBaseUrl: gateway.anthropicBaseURL, GeminiBaseUrl: gateway.geminiBaseURL, OpenaiResponses: gateway.openaiResponses,
		AuthHeader: gateway.authHeader, TokenExpiresAt: gateway.tokenExpiresAt, AnthropicSubscriptionHeader: gateway.subscriptionHeader,
	})
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, s.logger, http.StatusConflict, "llm_endpoint.conflict", "an LLM endpoint with this name already exists")
			return
		}
		s.logger.Error("create llm endpoint", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to register LLM endpoint")
		return
	}
	if err := recordAudit(r.Context(), q, &wsID, &claims.Subject, "llm_endpoint.created", "llm_endpoint", &endpointID, map[string]any{
		"name": name, "base_url": baseURL, "has_api_key": req.ApiKey != nil,
		"anthropic_base_url": gateway.anthropicBaseURL.String, "gemini_base_url": gateway.geminiBaseURL.String,
		"openai_responses": gateway.openaiResponses, "auth_header": gateway.authHeader, "anthropic_subscription_header": gateway.subscriptionHeader.String,
	}); err != nil {
		s.logger.Error("audit llm endpoint creation", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to record audit log")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		s.logger.Error("commit create llm endpoint", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to register LLM endpoint")
		return
	}
	writeJSON(w, s.logger, http.StatusCreated, toAPILLMEndpoint(llmEndpointRow{LlmEndpoint: row}))
}

func (s *server) llmEndpointIDParam(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "endpointID"))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid LLM endpoint identifier")
		return uuid.Nil, false
	}
	return id, true
}

func (s *server) handleUpdateLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionManageLLMEndpoints)
	if !ok {
		return
	}
	endpointID, ok := s.llmEndpointIDParam(w, r)
	if !ok {
		return
	}
	var req api.UpdateLLMEndpointRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}
	clearKey := req.ClearApiKey != nil && *req.ClearApiKey
	if clearKey && req.ApiKey != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "apiKey and clearApiKey cannot be combined")
		return
	}
	if req.ApiKey != nil && !validLLMEndpointKey(*req.ApiKey) {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "apiKey must be 1..4096 printable characters")
		return
	}

	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.logger.Error("begin update llm endpoint", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update LLM endpoint")
		return
	}
	defer rollbackTx(r.Context(), tx)
	q := s.queries.WithTx(tx)
	existing, err := q.GetLLMEndpointForUpdate(r.Context(), db.GetLLMEndpointForUpdateParams{WorkspaceID: ws.ID, ID: toPGUUID(endpointID)})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "llm_endpoint.not_found", "LLM endpoint not found")
		return
	}
	if err != nil {
		s.logger.Error("load llm endpoint for update", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update LLM endpoint")
		return
	}
	params := db.UpdateLLMEndpointParams{
		WorkspaceID: ws.ID, ID: existing.ID, Name: existing.Name, BaseUrl: existing.BaseUrl,
		KekID: existing.KekID, WrappedDek: existing.WrappedDek, EncryptedValue: existing.EncryptedValue,
	}
	gateway, msg := applyGatewayInput(llmEndpointGateway{
		anthropicBaseURL: existing.AnthropicBaseUrl, geminiBaseURL: existing.GeminiBaseUrl, openaiResponses: existing.OpenaiResponses,
		authHeader: existing.AuthHeader, tokenExpiresAt: existing.TokenExpiresAt, subscriptionHeader: existing.AnthropicSubscriptionHeader,
	}, gatewayInput{
		anthropicBaseURL: req.AnthropicBaseUrl, geminiBaseURL: req.GeminiBaseUrl, openaiResponses: req.OpenaiResponses,
		authHeader: req.AuthHeader, tokenExpiresAt: req.TokenExpiresAt, clearExpiry: req.ClearTokenExpiresAt != nil && *req.ClearTokenExpiresAt,
		subscriptionHeader: req.AnthropicSubscriptionHeader,
	})
	// The old expiry belongs to the old token. A replaced token without a
	// new expiry, or a removed token, must not inherit it.
	if msg == "" && req.TokenExpiresAt == nil && (clearKey || req.ApiKey != nil) {
		gateway.tokenExpiresAt = pgtype.Timestamptz{}
	}
	if msg != "" {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", msg)
		return
	}
	params.AnthropicBaseUrl, params.GeminiBaseUrl, params.OpenaiResponses = gateway.anthropicBaseURL, gateway.geminiBaseURL, gateway.openaiResponses
	params.AuthHeader, params.TokenExpiresAt, params.AnthropicSubscriptionHeader = gateway.authHeader, gateway.tokenExpiresAt, gateway.subscriptionHeader
	if req.Name != nil {
		name, nameOK := validLLMEndpointName(*req.Name)
		if !nameOK {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "name must be 1..100 characters")
			return
		}
		params.Name = name
	}
	if req.BaseUrl != nil {
		baseURL, urlErr := llmendpoints.NormalizeBaseURL(*req.BaseUrl)
		if urlErr != nil {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", urlErr.Error())
			return
		}
		params.BaseUrl = baseURL
	}
	// Bound bots would fail closed on their next request, so the endpoint
	// must keep serving their protocols until they are moved.
	providers, err := q.ListBotProvidersUsingLLMEndpoint(r.Context(), db.ListBotProvidersUsingLLMEndpointParams{WorkspaceID: ws.ID, LlmEndpointID: existing.ID})
	if err != nil {
		s.logger.Error("list llm endpoint bot providers", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update LLM endpoint")
		return
	}
	for _, provider := range providers {
		if _, served := gateway.protocols(params.BaseUrl).BaseURL(bots.GatewayProtocolFor(provider)); !served {
			writeError(w, s.logger, http.StatusConflict, "llm_endpoint.in_use", "bots still use a protocol that this change removes")
			return
		}
	}
	wsID := fromPGUUID(ws.ID)
	switch {
	case clearKey:
		params.KekID, params.WrappedDek, params.EncryptedValue = "", nil, nil
	case req.ApiKey != nil:
		envelope, encErr := s.encryptLLMEndpointKey(wsID, endpointID, *req.ApiKey)
		if encErr != nil {
			s.logger.Error("encrypt llm endpoint key")
			writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to encrypt API key")
			return
		}
		params.KekID, params.WrappedDek, params.EncryptedValue = envelope.KeyID, envelope.WrappedDEK, envelope.Ciphertext
	}
	row, err := q.UpdateLLMEndpoint(r.Context(), params)
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, s.logger, http.StatusConflict, "llm_endpoint.conflict", "an LLM endpoint with this name already exists")
			return
		}
		s.logger.Error("update llm endpoint", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update LLM endpoint")
		return
	}
	count, err := q.CountBotsUsingLLMEndpoint(r.Context(), db.CountBotsUsingLLMEndpointParams{WorkspaceID: ws.ID, LlmEndpointID: row.ID})
	if err != nil {
		s.logger.Error("count llm endpoint bots", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update LLM endpoint")
		return
	}
	keyChange := "kept"
	if clearKey {
		keyChange = "cleared"
	} else if req.ApiKey != nil {
		keyChange = "replaced"
	}
	if err := recordAudit(r.Context(), q, &wsID, &claims.Subject, "llm_endpoint.updated", "llm_endpoint", &endpointID, map[string]any{
		"name": row.Name, "base_url": row.BaseUrl, "api_key": keyChange,
		"anthropic_base_url": row.AnthropicBaseUrl.String, "gemini_base_url": row.GeminiBaseUrl.String,
		"openai_responses": row.OpenaiResponses, "auth_header": row.AuthHeader, "anthropic_subscription_header": row.AnthropicSubscriptionHeader.String,
	}); err != nil {
		s.logger.Error("audit llm endpoint update", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to record audit log")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		s.logger.Error("commit update llm endpoint", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to update LLM endpoint")
		return
	}
	writeJSON(w, s.logger, http.StatusOK, toAPILLMEndpoint(llmEndpointRow{LlmEndpoint: row, BotCount: count}))
}

func (s *server) handleDeleteLLMEndpoint(w http.ResponseWriter, r *http.Request) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionManageLLMEndpoints)
	if !ok {
		return
	}
	endpointID, ok := s.llmEndpointIDParam(w, r)
	if !ok {
		return
	}
	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.logger.Error("begin delete llm endpoint", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete LLM endpoint")
		return
	}
	defer rollbackTx(r.Context(), tx)
	q := s.queries.WithTx(tx)
	id := toPGUUID(endpointID)
	existing, err := q.GetLLMEndpointForUpdate(r.Context(), db.GetLLMEndpointForUpdateParams{WorkspaceID: ws.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "llm_endpoint.not_found", "LLM endpoint not found")
		return
	}
	if err != nil {
		s.logger.Error("load llm endpoint for delete", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete LLM endpoint")
		return
	}
	// Bots keep a foreign key to the endpoint, so a removal would otherwise
	// leave them without a model; they must be switched to another endpoint first.
	count, err := q.CountBotsUsingLLMEndpoint(r.Context(), db.CountBotsUsingLLMEndpointParams{WorkspaceID: ws.ID, LlmEndpointID: id})
	if err != nil {
		s.logger.Error("count llm endpoint bots", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete LLM endpoint")
		return
	}
	if count > 0 {
		writeError(w, s.logger, http.StatusConflict, "llm_endpoint.in_use", "bots still use this LLM endpoint")
		return
	}
	if _, err := q.DeleteLLMEndpoint(r.Context(), db.DeleteLLMEndpointParams{WorkspaceID: ws.ID, ID: id}); err != nil {
		if isForeignKeyViolation(err) {
			writeError(w, s.logger, http.StatusConflict, "llm_endpoint.in_use", "bots still use this LLM endpoint")
			return
		}
		s.logger.Error("delete llm endpoint", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete LLM endpoint")
		return
	}
	wsID := fromPGUUID(ws.ID)
	if err := recordAudit(r.Context(), q, &wsID, &claims.Subject, "llm_endpoint.deleted", "llm_endpoint", &endpointID, map[string]any{
		"name": existing.Name,
	}); err != nil {
		s.logger.Error("audit llm endpoint deletion", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to record audit log")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		if isForeignKeyViolation(err) {
			writeError(w, s.logger, http.StatusConflict, "llm_endpoint.in_use", "bots still use this LLM endpoint")
			return
		}
		s.logger.Error("commit delete llm endpoint", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to delete LLM endpoint")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleListLLMEndpointModels(w http.ResponseWriter, r *http.Request) {
	// Members pick models for their own bots; viewers cannot create bots.
	ws, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionCreateBot)
	if !ok {
		return
	}
	endpointID, ok := s.llmEndpointIDParam(w, r)
	if !ok {
		return
	}
	row, err := s.queries.GetLLMEndpoint(r.Context(), db.GetLLMEndpointParams{WorkspaceID: ws.ID, ID: toPGUUID(endpointID)})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "llm_endpoint.not_found", "LLM endpoint not found")
		return
	}
	if err != nil {
		s.logger.Error("load llm endpoint for models", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to load LLM endpoint")
		return
	}
	key, err := s.llmEndpointKey(row)
	if err != nil {
		s.logger.Error("decrypt llm endpoint key", "endpoint_id", endpointID)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to read LLM endpoint credentials")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), llmEndpointModelsTimeout)
	defer cancel()
	baseURL := llmendpoints.TranslateLoopback(row.BaseUrl, s.llmEndpointLoopbackAlias)
	models, err := llmendpoints.ListModels(ctx, s.llmEndpointClient, baseURL, key, row.AuthHeader)
	if err != nil {
		// Upstream bodies and transport errors can echo the key or internal
		// addresses, so only the endpoint ID is logged.
		s.logger.Warn("llm endpoint model list failed", "endpoint_id", endpointID)
		writeError(w, s.logger, http.StatusBadGateway, "llm_endpoint.unreachable", "the LLM endpoint did not return a model list")
		return
	}
	writeJSON(w, s.logger, http.StatusOK, api.LLMEndpointModelList{Models: models})
}

func (s *server) llmEndpointKey(row db.LlmEndpoint) (string, error) {
	if len(row.EncryptedValue) == 0 {
		return "", nil
	}
	if s.keyRing == nil {
		return "", errors.New("secret encryption unavailable")
	}
	plain, err := s.keyRing.Decrypt(secrets.EnvelopeCiphertext{
		KeyID: row.KekID, WrappedDEK: row.WrappedDek, Ciphertext: row.EncryptedValue,
	}, secrets.SecretAAD(fromPGUUID(row.WorkspaceID), secrets.LLMEndpointAADScope, fromPGUUID(row.ID)))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
