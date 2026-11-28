// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/authbroker"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secretrequests"
	"github.com/dunkeltech/botbox/backend/internal/secrets/mitmproxy"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type gitInstanceRecord struct {
	Name   string
	Origin string
}

type gitInstanceOps struct {
	providerLabel                string
	manageAction                 workspaces.Action
	disallowOrigin               string
	conflictCode                 string
	notFoundCode                 string
	auditCreated                 string
	auditDeleted                 string
	auditBotUpdated              string
	removalContinuation          string
	fallbackAdapterLabel         string
	lockWorkspace                func(context.Context, *db.Queries, pgtype.UUID) (pgtype.UUID, error)
	listInstances                func(context.Context, *db.Queries, pgtype.UUID) ([]gitInstanceRecord, error)
	getInstance                  func(context.Context, *db.Queries, pgtype.UUID, string) (gitInstanceRecord, error)
	createInstance               func(context.Context, *db.Queries, pgtype.UUID, string, string) (gitInstanceRecord, error)
	deleteInstance               func(context.Context, *db.Queries, pgtype.UUID, string) (int64, error)
	listAssignedBots             func(context.Context, *db.Queries, pgtype.UUID, string) ([]pgtype.UUID, error)
	deleteInstanceBotCreds       func(context.Context, *db.Queries, pgtype.UUID, string) error
	deleteInstanceWorkspaceCreds func(context.Context, *db.Queries, pgtype.UUID, string) error
	revokeInstanceLeases         func(context.Context, *db.Queries, pgtype.UUID, string) error
	revokeInstanceSessions       func(context.Context, *db.Queries, pgtype.UUID, string) ([]pgtype.UUID, error)
	cancelInstanceRequests       func(context.Context, *db.Queries, pgtype.UUID, string) ([]db.SecretRequest, error)
	listBotInstances             func(context.Context, *db.Queries, pgtype.UUID, pgtype.UUID) ([]gitInstanceRecord, error)
	assignBotInstance            func(context.Context, *db.Queries, pgtype.UUID, pgtype.UUID, string) error
	removeBotInstance            func(context.Context, *db.Queries, pgtype.UUID, pgtype.UUID, string) error
	blockWorkspaceSecretsForBot  func(context.Context, *db.Queries, pgtype.UUID, pgtype.UUID, string) error
	deleteBotCreds               func(context.Context, *db.Queries, pgtype.UUID, pgtype.UUID, string) error
	revokeBotLeases              func(context.Context, *db.Queries, pgtype.UUID, pgtype.UUID, string) error
	revokeBotSessions            func(context.Context, *db.Queries, pgtype.UUID, pgtype.UUID, string) ([]pgtype.UUID, error)
	cancelBotRequests            func(context.Context, *db.Queries, pgtype.UUID, pgtype.UUID, string) ([]db.SecretRequest, error)
}

func (s *server) handleListGitInstances(w http.ResponseWriter, r *http.Request, ops gitInstanceOps, encode func([]gitInstanceRecord) any) {
	ws, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	rows, err := ops.listInstances(r.Context(), s.queries, ws.ID)
	if err != nil {
		s.chatFailure(w)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, encode(rows))
}

func (s *server) handleCreateGitInstance(w http.ResponseWriter, r *http.Request, ops gitInstanceOps, decode func(*http.Request) (string, string, bool), encode func(gitInstanceRecord) any) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, ops.manageAction)
	if !ok {
		return
	}
	rawName, rawOrigin, decoded := decode(r)
	if !decoded {
		return
	}
	origin, err := authbroker.StrictLoginOrigin(rawOrigin)
	name := strings.TrimSpace(rawName)
	if err != nil || (ops.disallowOrigin != "" && origin == ops.disallowOrigin) || len(name) == 0 || len(name) > 100 || strings.ContainsAny(name, "\r\n\x00") {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid "+ops.providerLabel+" instance name or HTTPS origin")
		return
	}
	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.chatFailure(w)
		return
	}
	defer rollbackTx(r.Context(), tx)
	q := s.queries.WithTx(tx)
	// Serialize the per-workspace quota with concurrent registration and removal.
	if _, err = ops.lockWorkspace(r.Context(), q, ws.ID); err != nil {
		s.chatFailure(w)
		return
	}
	row, err := ops.createInstance(r.Context(), q, ws.ID, origin, name)
	if isUniqueViolation(err) || errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusConflict, ops.conflictCode, "instance exists or limit reached")
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	wsID := fromPGUUID(ws.ID)
	actor := claims.Subject
	if err = recordAudit(r.Context(), q, &wsID, &actor, ops.auditCreated, "workspace", &wsID, map[string]any{"origin": origin}); err != nil {
		s.chatFailure(w)
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		s.chatFailure(w)
		return
	}
	writeJSON(w, s.logger, http.StatusCreated, encode(row))
}

func (s *server) handleDeleteGitInstance(w http.ResponseWriter, r *http.Request, ops gitInstanceOps, decode func(*http.Request) (string, bool)) {
	ws, claims, _, ok := s.loadWorkspaceMembership(w, r, ops.manageAction)
	if !ok {
		return
	}
	rawOrigin, decoded := decode(r)
	if !decoded {
		return
	}
	origin, err := authbroker.StrictLoginOrigin(rawOrigin)
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid "+ops.providerLabel+" origin")
		return
	}
	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.chatFailure(w)
		return
	}
	defer rollbackTx(r.Context(), tx)
	q := s.queries.WithTx(tx)
	if _, err = ops.lockWorkspace(r.Context(), q, ws.ID); err != nil {
		s.chatFailure(w)
		return
	}
	assignedBots, err := ops.listAssignedBots(r.Context(), q, ws.ID, origin)
	if err != nil {
		s.chatFailure(w)
		return
	}

	n, err := ops.deleteInstance(r.Context(), q, ws.ID, origin)
	if err != nil {
		s.chatFailure(w)
		return
	}
	if n == 0 {
		writeError(w, s.logger, http.StatusNotFound, ops.notFoundCode, ops.providerLabel+" instance not found")
		return
	}
	_, host, _, _ := mitmproxy.CanonicalHTTPSOrigin(origin)
	if err = ops.deleteInstanceBotCreds(r.Context(), q, ws.ID, host); err != nil {
		s.chatFailure(w)
		return
	}
	if err = ops.deleteInstanceWorkspaceCreds(r.Context(), q, ws.ID, host); err != nil {
		s.chatFailure(w)
		return
	}
	if err = ops.revokeInstanceLeases(r.Context(), q, ws.ID, host); err != nil {
		s.chatFailure(w)
		return
	}

	sessions, err := ops.revokeInstanceSessions(r.Context(), q, ws.ID, origin)
	if err != nil {
		s.chatFailure(w)
		return
	}
	cancelled, err := ops.cancelInstanceRequests(r.Context(), q, ws.ID, origin)
	if err != nil {
		s.chatFailure(w)
		return
	}
	if err = cancelInstanceCards(r.Context(), q, ws.ID, cancelled, ops.fallbackAdapterLabel, ops.removalContinuation); err != nil {
		s.chatFailure(w)
		return
	}
	wsID := fromPGUUID(ws.ID)
	actor := claims.Subject
	if err = recordAudit(r.Context(), q, &wsID, &actor, ops.auditDeleted, "workspace", &wsID, map[string]any{"origin": origin}); err != nil {
		s.chatFailure(w)
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		s.chatFailure(w)
		return
	}
	for _, bot := range assignedBots {
		s.invalidateGitHost(r.Context(), wsID, fromPGUUID(bot), host, ops.providerLabel)
	}

	for _, req := range cancelled {
		s.notifySecretContinuation(r.Context(), wsID, fromPGUUID(req.BotID), fromPGUUID(req.ConversationID), fromPGUUID(req.TurnID), "")
	}
	// Durable revocation is authoritative even when the remote broker is unavailable.
	if s.authBroker != nil {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		for _, session := range sessions {
			_ = s.authBroker.RevokeSession(cleanCtx, wsID, fromPGUUID(session))
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleListBotGitInstances(w http.ResponseWriter, r *http.Request, ops gitInstanceOps, encode func([]gitInstanceRecord) any) {
	ws, bot, _, ok := s.loadWorkspaceBotForSecret(w, r, false)
	if !ok {
		return
	}
	rows, err := ops.listBotInstances(r.Context(), s.queries, ws.ID, bot.ID)
	if err != nil {
		s.chatFailure(w)
		return
	}
	writeJSON(w, s.logger, http.StatusOK, encode(rows))
}

func (s *server) handleSetBotGitInstances(w http.ResponseWriter, r *http.Request, ops gitInstanceOps, decode func(*http.Request) ([]string, bool), encode func([]gitInstanceRecord) any) {
	ws, bot, actor, ok := s.loadWorkspaceBotForSecret(w, r, true)
	if !ok {
		return
	}
	origins, decoded := decode(r)
	if !decoded {
		return
	}
	if origins == nil || len(origins) > 20 {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "origins must be an array of at most 20 registered origins")
		return
	}
	desired := map[string]bool{}
	for _, raw := range origins {
		origin, err := authbroker.StrictLoginOrigin(raw)
		if err != nil || desired[origin] {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid or duplicate origin")
			return
		}
		desired[origin] = true
	}
	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.chatFailure(w)
		return
	}
	defer rollbackTx(r.Context(), tx)
	q := s.queries.WithTx(tx)
	if _, err = ops.lockWorkspace(r.Context(), q, ws.ID); err != nil {
		s.chatFailure(w)
		return
	}
	for origin := range desired {
		if _, err = ops.getInstance(r.Context(), q, ws.ID, origin); err != nil {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "origin must be registered in this workspace")
			return
		}
	}
	current, err := ops.listBotInstances(r.Context(), q, ws.ID, bot.ID)
	if err != nil {
		s.chatFailure(w)
		return
	}
	existing := map[string]bool{}
	sessions := []pgtype.UUID{}
	cancelled := []db.SecretRequest{}
	for _, row := range current {
		existing[row.Origin] = true
		if desired[row.Origin] {
			continue
		}
		if err = ops.removeBotInstance(r.Context(), q, ws.ID, bot.ID, row.Origin); err != nil {
			s.chatFailure(w)
			return
		}
		_, host, _, _ := mitmproxy.CanonicalHTTPSOrigin(row.Origin)
		if err = ops.blockWorkspaceSecretsForBot(r.Context(), q, ws.ID, bot.ID, host); err != nil {
			s.chatFailure(w)
			return
		}
		if err = ops.deleteBotCreds(r.Context(), q, ws.ID, bot.ID, host); err != nil {
			s.chatFailure(w)
			return
		}
		if err = ops.revokeBotLeases(r.Context(), q, ws.ID, bot.ID, host); err != nil {
			s.chatFailure(w)
			return
		}

		revoked, revokeErr := ops.revokeBotSessions(r.Context(), q, ws.ID, bot.ID, row.Origin)
		if revokeErr != nil {
			s.chatFailure(w)
			return
		}
		sessions = append(sessions, revoked...)
		requests, cancelErr := ops.cancelBotRequests(r.Context(), q, ws.ID, bot.ID, row.Origin)
		if cancelErr != nil {
			s.chatFailure(w)
			return
		}
		cancelled = append(cancelled, requests...)
	}
	for origin := range desired {
		if !existing[origin] {
			if err = ops.assignBotInstance(r.Context(), q, ws.ID, bot.ID, origin); err != nil {
				s.chatFailure(w)
				return
			}
		}
	}
	if err = cancelInstanceCards(r.Context(), q, ws.ID, cancelled, ops.fallbackAdapterLabel, ops.removalContinuation); err != nil {
		s.chatFailure(w)
		return
	}
	wsID, botID := fromPGUUID(ws.ID), fromPGUUID(bot.ID)
	if err = recordAudit(r.Context(), q, &wsID, &actor, ops.auditBotUpdated, "bot", &botID, map[string]any{"origins": origins}); err != nil {
		s.chatFailure(w)
		return
	}
	rows, err := ops.listBotInstances(r.Context(), q, ws.ID, bot.ID)
	if err != nil {
		s.chatFailure(w)
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		s.chatFailure(w)
		return
	}
	for _, row := range current {
		if !desired[row.Origin] {
			_, host, _, _ := mitmproxy.CanonicalHTTPSOrigin(row.Origin)
			s.invalidateGitHost(r.Context(), wsID, botID, host, ops.providerLabel)
		}
	}

	for _, req := range cancelled {
		s.notifySecretContinuation(r.Context(), wsID, botID, fromPGUUID(req.ConversationID), fromPGUUID(req.TurnID), "")
	}
	if s.authBroker != nil {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		for _, session := range sessions {
			_ = s.authBroker.RevokeSession(cleanCtx, wsID, fromPGUUID(session))
		}
	}
	writeJSON(w, s.logger, http.StatusOK, encode(rows))
}

func cancelInstanceCards(ctx context.Context, q *db.Queries, wsID pgtype.UUID, requests []db.SecretRequest, fallbackLabel, continuation string) error {
	for _, req := range requests {
		label := fallbackLabel
		if adapter, ok := mitmproxy.LookupAdapter(req.AdapterID); ok {
			label = adapter.Label
		}
		card, err := json.Marshal(secretrequests.CardPayload{
			SecretRequestID: fromPGUUID(req.ID).String(),
			Kind:            req.Kind,
			Status:          req.Status,
			AdapterID:       req.AdapterID,
			AdapterLabel:    label,
			TargetOrigin:    req.TargetOrigin,
			Reason:          req.Reason,
			ErrorCode:       req.ErrorCode,
		})
		if err != nil {
			return err
		}
		if req.MessageID.Valid {
			if err = q.UpdateSecretRequestMessageCard(ctx, db.UpdateSecretRequestMessageCardParams{WorkspaceID: wsID, ID: req.MessageID, Content: req.Reason, Metadata: card}); err != nil {
				return err
			}
		}
		if _, err = q.ClearSecretRequiredPause(ctx, db.ClearSecretRequiredPauseParams{WorkspaceID: wsID, ID: req.ConversationID}); err != nil {
			return err
		}
		if _, err = q.ResumeBotTurnFromSecret(ctx, db.ResumeBotTurnFromSecretParams{WorkspaceID: wsID, ID: req.TurnID, ContinuationPrompt: continuation}); err != nil {
			return err
		}
	}
	return nil
}

func (s *server) invalidateGitHost(ctx context.Context, workspaceID, botID uuid.UUID, host, providerLabel string) {
	if publisher, ok := s.turnQueue.(interface {
		PublishEgressInvalidate(context.Context, uuid.UUID, uuid.UUID, string) error
	}); ok {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := publisher.PublishEgressInvalidate(cleanCtx, workspaceID, botID, host); err != nil {
			s.logger.Warn(providerLabel+" egress invalidation unavailable", "workspace_id", workspaceID, "bot_id", botID)
		}
	}
}
