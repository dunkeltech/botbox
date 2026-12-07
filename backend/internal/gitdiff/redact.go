// SPDX-License-Identifier: AGPL-3.0-only

package gitdiff

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

const redactedReplacement = "[REDACTED]"

// LoadSecretValues decrypts workspace and bot secrets strictly in memory so
// diff capture can scrub accidental secret exposure before persistence or display.
func LoadSecretValues(ctx context.Context, q *db.Queries, ring *secrets.KeyRing, workspaceID, botID uuid.UUID) []string {
	if q == nil || ring == nil || workspaceID == uuid.Nil {
		return nil
	}
	wsPG := pgtype.UUID{Bytes: workspaceID, Valid: true}
	seen := make(map[string]struct{})
	addPlaintext := func(scope string, id pgtype.UUID, kekID string, wrappedDEK, encryptedValue []byte, authKind string) {
		if len(encryptedValue) == 0 || !id.Valid {
			return
		}
		aad := fmt.Appendf(nil, "workspace:%s/scope:%s/id:%s", workspaceID, scope, uuid.UUID(id.Bytes))
		plain, err := ring.Decrypt(secrets.EnvelopeCiphertext{
			KeyID:      kekID,
			WrappedDEK: wrappedDEK,
			Ciphertext: encryptedValue,
		}, aad)
		if err != nil {
			return
		}
		if authKind == secrets.SecretAuthKindOpenAIPlan {
			if tokens, parseErr := secrets.UnmarshalOpenAIPlanTokens(plain); parseErr == nil {
				for _, tok := range []string{tokens.Access, tokens.Refresh} {
					if len(tok) >= 6 {
						seen[tok] = struct{}{}
					}
				}
				return
			}
		}
		val := strings.TrimSpace(string(plain))
		if len(val) >= 6 {
			seen[val] = struct{}{}
		}
	}

	if wsSecrets, err := q.ListWorkspaceSecretsByWorkspace(ctx, wsPG); err == nil {
		for _, s := range wsSecrets {
			addPlaintext("workspace", s.ID, s.KekID, s.WrappedDek, s.EncryptedValue, s.AuthKind)
		}
	}
	if botID != uuid.Nil {
		botPG := pgtype.UUID{Bytes: botID, Valid: true}
		if botSecrets, err := q.ListBotSecretsByWorkspaceAndBot(ctx, db.ListBotSecretsByWorkspaceAndBotParams{
			WorkspaceID: wsPG,
			BotID:       botPG,
		}); err == nil {
			for _, s := range botSecrets {
				addPlaintext("bot", s.ID, s.KekID, s.WrappedDek, s.EncryptedValue, s.AuthKind)
			}
		}
	}

	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for val := range seen {
		out = append(out, val)
	}
	// Replace longer secrets first so prefixes cannot leave partial secret fragments.
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

// RedactText removes null bytes (for PostgreSQL TEXT/JSONB safety) and masks any
// known secret values from text.
func RedactText(text string, secretValues []string) string {
	out := strings.ReplaceAll(text, "\x00", "")
	for _, secret := range secretValues {
		if len(secret) < 6 {
			continue
		}
		out = strings.ReplaceAll(out, secret, redactedReplacement)
	}
	return out
}

// RedactChanges scrubs secret values from all paths, filenames, and unified diff text.
func RedactChanges(res *ChangesResult, secretValues []string) {
	if res == nil {
		return
	}
	res.Branch = RedactText(res.Branch, secretValues)
	res.BaseRef = RedactText(res.BaseRef, secretValues)
	res.DiffText = RedactText(res.DiffText, secretValues)
	for i := range res.Files {
		res.Files[i].Path = RedactText(res.Files[i].Path, secretValues)
		if res.Files[i].OldPath != "" {
			res.Files[i].OldPath = RedactText(res.Files[i].OldPath, secretValues)
		}
	}
	for i := range res.UntrackedFiles {
		res.UntrackedFiles[i] = RedactText(res.UntrackedFiles[i], secretValues)
	}
}
