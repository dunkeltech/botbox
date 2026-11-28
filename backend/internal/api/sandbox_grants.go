// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/sandboxaccess"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SandboxGrantEvents notifies running per-bot egress workers to abort streams
// belonging to a revoked inter-sandbox HTTP grant.
type SandboxGrantEvents interface {
	PublishSandboxGrantRevoke(ctx context.Context, ws, sourceBot, grantID uuid.UUID) error
}

func (s *server) handleListSandboxHTTPGrants(w http.ResponseWriter, r *http.Request) {
	wsRow, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionManageSandboxGrants)
	if !ok {
		return
	}
	rows, err := s.queries.ListSandboxHTTPGrantsByWorkspace(r.Context(), wsRow.ID)
	if err != nil {
		s.logger.Error("list sandbox http grants", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to list sandbox HTTP grants")
		return
	}
	out := apigen.SandboxHTTPGrantList{
		Grants: make([]apigen.SandboxHTTPGrant, 0, len(rows)),
	}
	for _, row := range rows {
		out.Grants = append(out.Grants, presentSandboxHTTPGrant(row))
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

func (s *server) handleCreateSandboxHTTPGrant(w http.ResponseWriter, r *http.Request) {
	wsRow, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionManageSandboxGrants)
	if !ok {
		return
	}
	var req apigen.CreateSandboxHTTPGrantRequest
	if !decodeJSON(w, r, s.logger, &req) {
		return
	}

	sourceBotID := uuid.UUID(req.SourceBotId)
	destBotID := uuid.UUID(req.DestinationBotId)
	if sourceBotID == uuid.Nil || destBotID == uuid.Nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "sourceBotId and destinationBotId are required")
		return
	}
	if sourceBotID == destBotID {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "source and destination bots must be different")
		return
	}
	if err := sandboxaccess.ValidatePort(req.DestinationPort); err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	protoInput := ""
	if req.Protocol != nil {
		protoInput = string(*req.Protocol)
	}
	protocol, err := sandboxaccess.ValidateProtocol(protoInput)
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.logger.Error("begin create sandbox grant tx", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to create sandbox HTTP grant")
		return
	}
	defer rollbackTx(r.Context(), tx)
	txq := s.queries.WithTx(tx)

	sourceBot, err := txq.GetBotByWorkspaceAndID(r.Context(), db.GetBotByWorkspaceAndIDParams{
		WorkspaceID: wsRow.ID,
		ID:          toPGUUID(sourceBotID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "bot.not_found", "source bot not found")
		return
	}
	if err != nil {
		s.logger.Error("load source bot for sandbox grant", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to create sandbox HTTP grant")
		return
	}

	destBot, err := txq.GetBotByWorkspaceAndID(r.Context(), db.GetBotByWorkspaceAndIDParams{
		WorkspaceID: wsRow.ID,
		ID:          toPGUUID(destBotID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "bot.not_found", "destination bot not found")
		return
	}
	if err != nil {
		s.logger.Error("load destination bot for sandbox grant", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to create sandbox HTTP grant")
		return
	}

	destStatus := string(compute.StatusStopped)
	if envRow, envErr := txq.GetEnvironmentByWorkspaceAndBot(r.Context(), db.GetEnvironmentByWorkspaceAndBotParams{
		WorkspaceID: wsRow.ID,
		ID:          destBot.ID,
	}); envErr == nil && envRow.Status != "" {
		destStatus = envRow.Status
	}

	created, err := txq.CreateSandboxHTTPGrant(r.Context(), db.CreateSandboxHTTPGrantParams{
		WorkspaceID:      wsRow.ID,
		SourceBotID:      sourceBot.ID,
		DestinationBotID: destBot.ID,
		DestinationPort:  int32(req.DestinationPort), // #nosec G115 -- ValidatePort bounds port to 1..65535
		Protocol:         protocol,
		CreatedBy:        toPGUUID(claims.Subject),
	})
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, s.logger, http.StatusConflict, "sandbox_grant.duplicate", "an identical sandbox HTTP grant already exists")
			return
		}
		s.logger.Error("create sandbox http grant", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to create sandbox HTTP grant")
		return
	}

	wsUUID := fromPGUUID(wsRow.ID)
	actorUUID := claims.Subject
	grantUUID := fromPGUUID(created.ID)
	if err := recordAudit(r.Context(), txq, &wsUUID, &actorUUID, "sandbox_grant.created", "sandbox_grant", &grantUUID, map[string]any{
		"sourceBotId":      sourceBotID.String(),
		"destinationBotId": destBotID.String(),
		"destinationPort":  req.DestinationPort,
		"protocol":         protocol,
	}); err != nil {
		s.logger.Error("audit sandbox grant creation", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to record audit log")
		return
	}

	createdByName := ""
	if member, mErr := txq.GetWorkspaceMember(r.Context(), db.GetWorkspaceMemberParams{
		WorkspaceID: wsRow.ID,
		UserID:      toPGUUID(claims.Subject),
	}); mErr == nil {
		if member.DisplayName != "" {
			createdByName = member.DisplayName
		} else {
			createdByName = member.Email
		}
	}

	if err := tx.Commit(r.Context()); err != nil {
		s.logger.Error("commit sandbox grant creation", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to create sandbox HTTP grant")
		return
	}

	out := apigen.SandboxHTTPGrant{
		Id:                       grantUUID,
		WorkspaceId:              wsUUID,
		SourceBotId:              sourceBotID,
		SourceBotName:            sourceBot.Name,
		SourceBotAvatarSeed:      sourceBot.AvatarSeed,
		DestinationBotId:         destBotID,
		DestinationBotName:       destBot.Name,
		DestinationBotAvatarSeed: destBot.AvatarSeed,
		DestinationStatus:        destStatus,
		DestinationPort:          int(created.DestinationPort),
		Protocol:                 apigen.SandboxHTTPGrantProtocol(created.Protocol),
		InternalUrl:              sandboxaccess.FormatInternalURL(destBotID, int(created.DestinationPort)),
		CreatedAt:                created.CreatedAt.Time,
	}
	if createdByName != "" {
		out.CreatedByName = &createdByName
	}
	writeJSON(w, s.logger, http.StatusCreated, out)
}

func (s *server) handleDeleteSandboxHTTPGrant(w http.ResponseWriter, r *http.Request) {
	wsRow, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionManageSandboxGrants)
	if !ok {
		return
	}
	grantID, err := uuid.Parse(chi.URLParam(r, "grantID"))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid sandbox grant identifier")
		return
	}

	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		s.logger.Error("begin delete sandbox grant tx", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to revoke sandbox HTTP grant")
		return
	}
	defer rollbackTx(r.Context(), tx)
	txq := s.queries.WithTx(tx)

	deleted, err := txq.DeleteSandboxHTTPGrant(r.Context(), db.DeleteSandboxHTTPGrantParams{
		WorkspaceID: wsRow.ID,
		ID:          toPGUUID(grantID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "sandbox_grant.not_found", "sandbox HTTP grant not found")
		return
	}
	if err != nil {
		s.logger.Error("delete sandbox http grant", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to revoke sandbox HTTP grant")
		return
	}

	wsUUID := fromPGUUID(wsRow.ID)
	actorUUID := claims.Subject
	sourceBotID := fromPGUUID(deleted.SourceBotID)
	destBotID := fromPGUUID(deleted.DestinationBotID)
	if err := recordAudit(r.Context(), txq, &wsUUID, &actorUUID, "sandbox_grant.revoked", "sandbox_grant", &grantID, map[string]any{
		"sourceBotId":      sourceBotID.String(),
		"destinationBotId": destBotID.String(),
		"destinationPort":  deleted.DestinationPort,
		"protocol":         deleted.Protocol,
	}); err != nil {
		s.logger.Error("audit sandbox grant revocation", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to record audit log")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		s.logger.Error("commit sandbox grant revocation", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to revoke sandbox HTTP grant")
		return
	}

	s.revokeSandboxGrantStreams(r.Context(), wsUUID, sourceBotID, grantID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) revokeSandboxGrantStreams(ctx context.Context, wsID, sourceBotID, grantID uuid.UUID) {
	if s.sandboxStreams != nil {
		s.sandboxStreams.RevokeGrant(grantID)
	}
	if s.sandboxRevoker != nil {
		if err := s.sandboxRevoker.PublishSandboxGrantRevoke(ctx, wsID, sourceBotID, grantID); err != nil {
			s.logger.Warn("publish sandbox grant revocation failed",
				"workspace_id", wsID.String(),
				"source_bot_id", sourceBotID.String(),
				"grant_id", grantID.String(),
				"err", err,
			)
		}
	}
}

func presentSandboxHTTPGrant(row db.ListSandboxHTTPGrantsByWorkspaceRow) apigen.SandboxHTTPGrant {
	destID := fromPGUUID(row.DestinationBotID)
	out := apigen.SandboxHTTPGrant{
		Id:                       fromPGUUID(row.ID),
		WorkspaceId:              fromPGUUID(row.WorkspaceID),
		SourceBotId:              fromPGUUID(row.SourceBotID),
		SourceBotName:            row.SourceBotName,
		SourceBotAvatarSeed:      row.SourceBotAvatarSeed,
		DestinationBotId:         destID,
		DestinationBotName:       row.DestinationBotName,
		DestinationBotAvatarSeed: row.DestinationBotAvatarSeed,
		DestinationStatus:        row.DestinationStatus,
		DestinationPort:          int(row.DestinationPort),
		Protocol:                 apigen.SandboxHTTPGrantProtocol(row.Protocol),
		InternalUrl:              sandboxaccess.FormatInternalURL(destID, int(row.DestinationPort)),
		CreatedAt:                row.CreatedAt.Time,
	}
	if row.CreatedByName != "" {
		name := row.CreatedByName
		out.CreatedByName = &name
	}
	return out
}
