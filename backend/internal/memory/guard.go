// SPDX-License-Identifier: AGPL-3.0-only

package memory

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/google/uuid"
)

const minStoredSecretMatchLen = 8

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\bsk-(?:ant|proj)-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\bxox[bpoas]-[A-Za-z0-9-]{16,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`),
	regexp.MustCompile(`\bnpm_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bpypi-[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/-]{20,}=*\b`),
	regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/]{16,}={0,2}\b`),
	regexp.MustCompile(`https?://[^/\s:@]+:[^/\s@]+@[^\s/]+`),
}

// CheckZeroSecret ensures no credential patterns or decrypted workspace/bot secrets
// enter the bot knowledge base (AGENTS.md §7). Error values never echo matched text.
func CheckZeroSecret(ctx context.Context, q *db.Queries, ring *secrets.KeyRing, workspaceID, botID uuid.UUID, fields ...string) error {
	return checkZeroSecret(ctx, q, ring, workspaceID, botID, fields)
}

// CheckWorkspaceZeroSecret is the guard for text that every bot in the workspace
// can read. It compares the text with the secrets of all bots, because a value
// that one bot may use must not reach the others (ADR-0068).
func CheckWorkspaceZeroSecret(ctx context.Context, q *db.Queries, ring *secrets.KeyRing, workspaceID uuid.UUID, fields ...string) error {
	return checkZeroSecret(ctx, q, ring, workspaceID, uuid.Nil, fields)
}

func checkZeroSecret(ctx context.Context, q *db.Queries, ring *secrets.KeyRing, workspaceID, botID uuid.UUID, fields []string) error {
	for _, field := range fields {
		for _, re := range secretPatterns {
			if re.MatchString(field) {
				return ErrSecretDetected
			}
		}
	}
	if q == nil || ring == nil || workspaceID == uuid.Nil {
		return nil
	}
	stored, err := collectStoredSecrets(ctx, q, ring, workspaceID, botID)
	if err != nil {
		return err
	}
	for _, secretVal := range stored {
		if len(secretVal) < minStoredSecretMatchLen {
			continue
		}
		for _, field := range fields {
			if strings.Contains(field, secretVal) {
				return ErrSecretDetected
			}
		}
	}
	return nil
}

// collectStoredSecrets decrypts every credential that could appear in an entry.
// A nil botID selects the credentials of all bots in the workspace.
func collectStoredSecrets(ctx context.Context, q *db.Queries, ring *secrets.KeyRing, workspaceID, botID uuid.UUID) ([]string, error) {
	wsPG := pgID(workspaceID)
	var values []string
	// A value that cannot be decrypted is skipped, so one broken envelope does
	// not block every write.
	open := func(kekID string, wrapped, ciphertext, aad []byte) []byte {
		plain, err := ring.Decrypt(secrets.EnvelopeCiphertext{KeyID: kekID, WrappedDEK: wrapped, Ciphertext: ciphertext}, aad)
		if err != nil {
			return nil
		}
		return plain
	}

	var botSecrets []db.BotSecret
	var err error
	if botID == uuid.Nil {
		botSecrets, err = q.ListBotSecretsByWorkspace(ctx, wsPG)
	} else {
		botSecrets, err = q.ListBotSecretsByWorkspaceAndBot(ctx, db.ListBotSecretsByWorkspaceAndBotParams{WorkspaceID: wsPG, BotID: pgID(botID)})
	}
	if err != nil {
		return nil, fmt.Errorf("list bot secrets: %w", err)
	}
	for _, s := range botSecrets {
		plain := open(s.KekID, s.WrappedDek, s.EncryptedValue, secrets.SecretAAD(workspaceID, "bot", uuid.UUID(s.ID.Bytes)))
		values = append(values, secrets.ExtractSecretMatchValues(s.AuthKind, plain)...)
	}

	wsSecrets, err := q.ListWorkspaceSecretsByWorkspace(ctx, wsPG)
	if err != nil {
		return nil, fmt.Errorf("list workspace secrets: %w", err)
	}
	for _, s := range wsSecrets {
		plain := open(s.KekID, s.WrappedDek, s.EncryptedValue, secrets.SecretAAD(workspaceID, "workspace", uuid.UUID(s.ID.Bytes)))
		values = append(values, secrets.ExtractSecretMatchValues(s.AuthKind, plain)...)
	}

	mcpServers, err := q.ListMCPServers(ctx, wsPG)
	if err != nil {
		return nil, fmt.Errorf("list MCP servers: %w", err)
	}
	for _, srv := range mcpServers {
		if len(srv.EncryptedValue) == 0 || srv.KekID == "" {
			continue
		}
		values = append(values, string(open(srv.KekID, srv.WrappedDek, srv.EncryptedValue, secrets.SecretAAD(workspaceID, "mcp_server", uuid.UUID(srv.ID.Bytes)))))
	}

	botTokens, err := q.ListBotMCPCredentials(ctx, db.ListBotMCPCredentialsParams{WorkspaceID: wsPG, BotID: pgNullableUUID(botID)})
	if err != nil {
		return nil, fmt.Errorf("list bot MCP credentials: %w", err)
	}
	for _, token := range botTokens {
		aad := secrets.BotMCPCredentialAAD(workspaceID, uuid.UUID(token.BotID.Bytes), uuid.UUID(token.ServerID.Bytes))
		values = append(values, string(open(token.KekID, token.WrappedDek, token.EncryptedValue, aad)))
	}

	endpoints, err := q.ListLLMEndpoints(ctx, wsPG)
	if err != nil {
		return nil, fmt.Errorf("list LLM endpoints: %w", err)
	}
	for _, endpoint := range endpoints {
		if len(endpoint.EncryptedValue) == 0 {
			continue
		}
		aad := secrets.SecretAAD(workspaceID, secrets.LLMEndpointAADScope, uuid.UUID(endpoint.ID.Bytes))
		values = append(values, string(open(endpoint.KekID, endpoint.WrappedDek, endpoint.EncryptedValue, aad)))
	}

	return values, nil
}
