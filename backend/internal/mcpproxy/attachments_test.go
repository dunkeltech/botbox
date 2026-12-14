// SPDX-License-Identifier: AGPL-3.0-only

package mcpproxy_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/chatattachments"
	"github.com/dunkeltech/botbox/backend/internal/mcpproxy"
	"github.com/google/uuid"
)

func TestAttachmentHandlerNegativePaths(t *testing.T) {
	t.Parallel()

	h := mcpproxy.AttachmentHandler(nil, uuid.New(), uuid.New())

	// Non-POST rejected with 405.
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/chat-attachments?turn_id="+uuid.NewString(), nil))
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", getRec.Code)
	}

	// Missing or invalid turn_id rejected with 400.
	for _, target := range []string{"/chat-attachments", "/chat-attachments?turn_id=bad-uuid"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, target, bytes.NewReader([]byte("x"))))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", target, rec.Code)
		}
	}

	// Body > 5 MiB rejected with 413.
	big := bytes.Repeat([]byte("a"), chatattachments.MaxAttachmentBytes+10)
	bigRec := httptest.NewRecorder()
	h.ServeHTTP(bigRec, httptest.NewRequest(http.MethodPost, "/chat-attachments?turn_id="+uuid.NewString(), bytes.NewReader(big)))
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body status = %d, want 413", bigRec.Code)
	}

	// Unavailable DB pool returns 403 (turn unavailable) after passing request parsing/body checks.
	badImgRec := httptest.NewRecorder()
	h.ServeHTTP(badImgRec, httptest.NewRequest(http.MethodPost, "/chat-attachments?turn_id="+uuid.NewString(), bytes.NewReader([]byte("not an image"))))
	if badImgRec.Code != http.StatusForbidden {
		t.Fatalf("unavailable turn status = %d, want 403", badImgRec.Code)
	}
}
