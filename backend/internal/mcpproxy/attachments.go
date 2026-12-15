// SPDX-License-Identifier: AGPL-3.0-only

package mcpproxy

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/dunkeltech/botbox/backend/internal/chatattachments"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AttachmentHandler exposes a bot-scoped upload endpoint on the private egress
// proxy so sandboxed CLIs can attach images from /home/bot without sending
// base64 bytes through LLM tool context.
func AttachmentHandler(pool *pgxpool.Pool, workspaceID, botID uuid.UUID) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		turnID, err := uuid.Parse(r.URL.Query().Get("turn_id"))
		if err != nil || turnID == uuid.Nil {
			http.Error(w, "a valid turn_id is required", http.StatusBadRequest)
			return
		}
		filename := r.URL.Query().Get("filename")
		r.Body = http.MaxBytesReader(w, r.Body, chatattachments.MaxAttachmentBytes+1)
		data, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				http.Error(w, "image exceeds 5 MiB limit", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "failed to read image body", http.StatusBadRequest)
			return
		}
		if len(data) > chatattachments.MaxAttachmentBytes {
			http.Error(w, "image exceeds 5 MiB limit", http.StatusRequestEntityTooLarge)
			return
		}
		staged, err := chatattachments.StageBotTurnAttachment(r.Context(), pool, workspaceID, botID, turnID, filename, data)
		if err != nil {
			switch {
			case errors.Is(err, chatattachments.ErrTurnUnavailable):
				http.Error(w, err.Error(), http.StatusForbidden)
			case errors.Is(err, chatattachments.ErrTurnAttachmentLimit):
				http.Error(w, err.Error(), http.StatusTooManyRequests)
			case errors.Is(err, chatattachments.ErrTooLarge):
				http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			case errors.Is(err, chatattachments.ErrEmpty),
				errors.Is(err, chatattachments.ErrUnsupportedType),
				errors.Is(err, chatattachments.ErrInvalidImage):
				http.Error(w, err.Error(), http.StatusBadRequest)
			default:
				http.Error(w, "chat attachment temporarily unavailable", http.StatusServiceUnavailable)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(staged)
	})
}
