// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/chatattachments"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const maxAttachmentMultipartOverhead = 256 << 10

var errInvalidMessageAttachment = errors.New("invalid or unavailable attachment")

func (s *server) handleUploadChatAttachment(w http.ResponseWriter, r *http.Request) {
	c, ok := s.privateConversation(w, r, true)
	if !ok {
		return
	}
	s.uploadConversationAttachment(w, r, c.WorkspaceID, c.ID, c.UserID)
}

func (s *server) handleGetChatAttachment(w http.ResponseWriter, r *http.Request) {
	c, ok := s.privateConversation(w, r, false)
	if !ok {
		return
	}
	s.serveConversationAttachment(w, r, c.WorkspaceID, c.ID, c.UserID)
}

func (s *server) handleDeleteChatAttachment(w http.ResponseWriter, r *http.Request) {
	c, ok := s.privateConversation(w, r, true)
	if !ok {
		return
	}
	s.deleteConversationAttachment(w, r, c.WorkspaceID, c.ID, c.UserID)
}

func (s *server) handleUploadGroupAttachment(w http.ResponseWriter, r *http.Request) {
	group, ok := s.groupForMember(w, r, true)
	if !ok {
		return
	}
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		writeError(w, s.logger, http.StatusUnauthorized, "auth.unauthenticated", "authentication required")
		return
	}
	s.uploadConversationAttachment(w, r, group.WorkspaceID, group.ID, toPGUUID(claims.Subject))
}

func (s *server) handleGetGroupAttachment(w http.ResponseWriter, r *http.Request) {
	group, ok := s.groupForMember(w, r, false)
	if !ok {
		return
	}
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		writeError(w, s.logger, http.StatusUnauthorized, "auth.unauthenticated", "authentication required")
		return
	}
	s.serveConversationAttachment(w, r, group.WorkspaceID, group.ID, toPGUUID(claims.Subject))
}

func (s *server) handleDeleteGroupAttachment(w http.ResponseWriter, r *http.Request) {
	group, ok := s.groupForMember(w, r, true)
	if !ok {
		return
	}
	claims, ok := claimsFromContext(r.Context())
	if !ok {
		writeError(w, s.logger, http.StatusUnauthorized, "auth.unauthenticated", "authentication required")
		return
	}
	s.deleteConversationAttachment(w, r, group.WorkspaceID, group.ID, toPGUUID(claims.Subject))
}

func (s *server) uploadConversationAttachment(w http.ResponseWriter, r *http.Request, workspaceID, conversationID, uploaderID pgtype.UUID) {
	if !s.chatRL.Allow(fromPGUUID(workspaceID).String() + "/" + fromPGUUID(uploaderID).String()) {
		writeError(w, s.logger, http.StatusTooManyRequests, "chat.rate_limited", "attachment rate limit exceeded")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, chatattachments.MaxAttachmentBytes+maxAttachmentMultipartOverhead)
	//nolint:gosec // G120: request body size is bounded by http.MaxBytesReader immediately above
	if err := r.ParseMultipartForm(chatattachments.MaxAttachmentBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, s.logger, http.StatusRequestEntityTooLarge, "attachment.too_large", "image exceeds 5 MiB limit")
			return
		}
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "multipart image upload is required")
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "image file field is required")
		return
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, chatattachments.MaxAttachmentBytes+1))
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "failed to read image upload")
		return
	}
	if len(data) > chatattachments.MaxAttachmentBytes {
		writeError(w, s.logger, http.StatusRequestEntityTooLarge, "attachment.too_large", "image exceeds 5 MiB limit")
		return
	}
	info, err := chatattachments.DetectAndInspect(data)
	if err != nil {
		switch {
		case errors.Is(err, chatattachments.ErrTooLarge):
			writeError(w, s.logger, http.StatusRequestEntityTooLarge, "attachment.too_large", "image exceeds 5 MiB limit")
		case errors.Is(err, chatattachments.ErrUnsupportedType):
			writeError(w, s.logger, http.StatusBadRequest, "attachment.unsupported_type", "only PNG, JPEG, WebP, and GIF images are supported")
		default:
			writeError(w, s.logger, http.StatusBadRequest, "attachment.invalid_image", "invalid or corrupted image")
		}
		return
	}
	rawName := ""
	if header != nil {
		rawName = header.Filename
	}
	filename := chatattachments.SanitizeFilename(rawName, info.Ext)

	row, err := s.queries.CreateUserChatAttachment(r.Context(), db.CreateUserChatAttachmentParams{
		WorkspaceID:      workspaceID,
		ConversationID:   conversationID,
		UploadedByUserID: uploaderID,
		Filename:         filename,
		MimeType:         info.MIME,
		SizeBytes:        info.SizeBytes,
		Width:            info.Width,
		Height:           info.Height,
		Sha256:           info.SHA256[:],
		Data:             data,
	})
	if err != nil {
		s.logger.Error("store chat attachment", "err", err)
		s.chatFailure(w)
		return
	}
	writeJSON(w, s.logger, http.StatusCreated, apigen.ChatAttachment{
		Id:        fromPGUUID(row.ID),
		Filename:  row.Filename,
		MimeType:  apigen.ChatAttachmentMimeType(row.MimeType),
		SizeBytes: int(row.SizeBytes),
		Width:     int(row.Width),
		Height:    int(row.Height),
	})
}

func (s *server) serveConversationAttachment(w http.ResponseWriter, r *http.Request, workspaceID, conversationID, callerID pgtype.UUID) {
	attachmentID, err := uuid.Parse(chi.URLParam(r, "attachmentID"))
	if err != nil || attachmentID == uuid.Nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid attachment identifier")
		return
	}
	row, err := s.queries.GetChatAttachment(r.Context(), db.GetChatAttachmentParams{
		WorkspaceID:    workspaceID,
		ConversationID: conversationID,
		ID:             toPGUUID(attachmentID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "attachment.not_found", "attachment not found")
		return
	}
	if err != nil {
		s.chatFailure(w)
		return
	}
	// Unattached drafts are visible only to the user who uploaded them.
	if !row.MessageID.Valid && (!row.UploadedByUserID.Valid || row.UploadedByUserID != callerID) {
		writeError(w, s.logger, http.StatusNotFound, "attachment.not_found", "attachment not found")
		return
	}
	w.Header().Set("Content-Type", row.MimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, max-age=3600, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(row.Data)
}

func (s *server) deleteConversationAttachment(w http.ResponseWriter, r *http.Request, workspaceID, conversationID, callerID pgtype.UUID) {
	attachmentID, err := uuid.Parse(chi.URLParam(r, "attachmentID"))
	if err != nil || attachmentID == uuid.Nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid attachment identifier")
		return
	}
	deleted, err := s.queries.DeleteUserDraftChatAttachment(r.Context(), db.DeleteUserDraftChatAttachmentParams{
		WorkspaceID:      workspaceID,
		ConversationID:   conversationID,
		ID:               toPGUUID(attachmentID),
		UploadedByUserID: callerID,
	})
	if err != nil {
		s.chatFailure(w)
		return
	}
	if deleted == 0 {
		writeError(w, s.logger, http.StatusNotFound, "attachment.not_found", "attachment not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validateSendChatMessageRequest(req apigen.SendChatMessageRequest) ([]uuid.UUID, string, bool) {
	if req.Id == uuid.Nil || len(req.Content) > 8192 {
		return nil, "message id and at most 8192 bytes of content are required", false
	}
	var attachmentIDs []uuid.UUID
	if req.AttachmentIds != nil {
		if len(*req.AttachmentIds) > chatattachments.MaxAttachmentsPerMessage {
			return nil, "at most 4 image attachments per message are allowed", false
		}
		seen := make(map[uuid.UUID]struct{}, len(*req.AttachmentIds))
		for _, id := range *req.AttachmentIds {
			if id == uuid.Nil {
				return nil, "invalid attachment identifier", false
			}
			if _, dup := seen[id]; dup {
				return nil, "duplicate attachment identifier", false
			}
			seen[id] = struct{}{}
			attachmentIDs = append(attachmentIDs, id)
		}
	}
	if strings.TrimSpace(req.Content) == "" && len(attachmentIDs) == 0 {
		return nil, "message content or at least one image attachment is required", false
	}
	return attachmentIDs, "", true
}

func bindUserMessageAttachments(
	ctx context.Context,
	q *db.Queries,
	workspaceID, conversationID, uploaderID, messageID pgtype.UUID,
	attachmentIDs []uuid.UUID,
) ([]apigen.ChatAttachment, error) {
	if len(attachmentIDs) == 0 {
		return nil, nil
	}
	for i, id := range attachmentIDs {
		updated, err := q.AttachUserDraftToMessage(ctx, db.AttachUserDraftToMessageParams{
			WorkspaceID:      workspaceID,
			ConversationID:   conversationID,
			ID:               toPGUUID(id),
			UploadedByUserID: uploaderID,
			MessageID:        messageID,
			Position:         int16(i), // #nosec G115 -- bounded by MaxAttachmentsPerMessage
		})
		if err != nil {
			return nil, err
		}
		if updated == 0 {
			return nil, errInvalidMessageAttachment
		}
	}
	atts, err := loadMessageAttachments(ctx, q, workspaceID, conversationID, []pgtype.UUID{messageID})
	if err != nil {
		return nil, err
	}
	return atts[messageID], nil
}

func loadMessageAttachments(
	ctx context.Context,
	q *db.Queries,
	workspaceID, conversationID pgtype.UUID,
	messageIDs []pgtype.UUID,
) (map[pgtype.UUID][]apigen.ChatAttachment, error) {
	if len(messageIDs) == 0 {
		return nil, nil
	}
	rows, err := q.ListChatAttachmentMetadataByMessageIDs(ctx, db.ListChatAttachmentMetadataByMessageIDsParams{
		WorkspaceID:    workspaceID,
		ConversationID: conversationID,
		MessageIds:     messageIDs,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make(map[pgtype.UUID][]apigen.ChatAttachment, len(rows))
	for _, row := range rows {
		if !row.MessageID.Valid {
			continue
		}
		out[row.MessageID] = append(out[row.MessageID], apigen.ChatAttachment{
			Id:        fromPGUUID(row.ID),
			Filename:  row.Filename,
			MimeType:  apigen.ChatAttachmentMimeType(row.MimeType),
			SizeBytes: int(row.SizeBytes),
			Width:     int(row.Width),
			Height:    int(row.Height),
		})
	}
	return out, nil
}

func attachmentsMatchIDs(ctx context.Context, q *db.Queries, workspaceID, conversationID, messageID pgtype.UUID, wantIDs []uuid.UUID) ([]apigen.ChatAttachment, bool, error) {
	rows, err := q.ListChatAttachmentMetadataByMessageIDs(ctx, db.ListChatAttachmentMetadataByMessageIDsParams{
		WorkspaceID:    workspaceID,
		ConversationID: conversationID,
		MessageIds:     []pgtype.UUID{messageID},
	})
	if err != nil {
		return nil, false, err
	}
	if len(rows) != len(wantIDs) {
		return nil, false, nil
	}
	out := make([]apigen.ChatAttachment, 0, len(rows))
	for i, row := range rows {
		if fromPGUUID(row.ID) != wantIDs[i] {
			return nil, false, nil
		}
		out = append(out, apigen.ChatAttachment{
			Id:        fromPGUUID(row.ID),
			Filename:  row.Filename,
			MimeType:  apigen.ChatAttachmentMimeType(row.MimeType),
			SizeBytes: int(row.SizeBytes),
			Width:     int(row.Width),
			Height:    int(row.Height),
		})
	}
	return out, true, nil
}
