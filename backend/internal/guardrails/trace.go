// SPDX-License-Identifier: AGPL-3.0-only

package guardrails

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"slices"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s *Service) recordToolTrace(ctx context.Context, workspaceID, conversationID, botID uuid.UUID, meta ChatGuardrailMetadata, redactions map[redactedValueHash]GuardrailFinding) (bool, error) {
	params := db.CreateChatMessageParams{
		ID: pgID(uuid.New()), WorkspaceID: pgID(workspaceID), ConversationID: pgID(conversationID),
		SenderType: "bot", SenderBotID: pgID(botID), Kind: "tool",
	}
	if meta.Action == ActionBlocked || len(s.traceKey) == 0 {
		err := insertToolTrace(ctx, db.New(s.Pool), params, meta)
		return err == nil, err
	}
	if len(redactions) == 0 {
		return false, nil
	}

	fingerprints := make([][]byte, 0, len(redactions))
	findingsByFingerprint := make(map[string]GuardrailFinding, len(redactions))
	for value, finding := range redactions {
		// Scope equality to this bot and conversation, even in a database snapshot.
		mac := hmac.New(sha256.New, s.traceKey)
		_, _ = mac.Write(workspaceID[:])
		_, _ = mac.Write(conversationID[:])
		_, _ = mac.Write(botID[:])
		_, _ = mac.Write(value[:])
		fingerprint := mac.Sum(nil)
		fingerprints = append(fingerprints, fingerprint)
		findingsByFingerprint[string(fingerprint)] = finding
	}

	var written bool
	// Claim new values and insert the trace together so failed writes can retry.
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		fresh, err := q.ClaimGuardrailTraceValues(ctx, db.ClaimGuardrailTraceValuesParams{
			WorkspaceID: params.WorkspaceID, ConversationID: params.ConversationID,
			BotID: params.SenderBotID, Fingerprints: fingerprints,
		})
		if err != nil || len(fresh) == 0 {
			return err
		}
		var findings findingSet
		meta.RuleSlugs, meta.MatchLabels = []string{}, []string{}
		for _, fingerprint := range fresh {
			finding := findingsByFingerprint[string(fingerprint)]
			findings.add(finding)
			if !slices.Contains(meta.RuleSlugs, finding.RuleSlug) {
				meta.RuleSlugs = append(meta.RuleSlugs, finding.RuleSlug)
			}
			if finding.Label != "" && !slices.Contains(meta.MatchLabels, finding.Label) {
				meta.MatchLabels = append(meta.MatchLabels, finding.Label)
			}
		}
		meta.MatchCount = len(fresh)
		meta.Summary = formatSafeSummary(EvalResult{
			Action: meta.Action, MatchCount: meta.MatchCount, MatchLabels: meta.MatchLabels,
		}, meta.Direction)
		meta.Findings, meta.FindingsTruncated = findings.items, findings.truncated
		written = true
		return insertToolTrace(ctx, q, params, meta)
	})
	return written && err == nil, err
}

func insertToolTrace(ctx context.Context, q *db.Queries, params db.CreateChatMessageParams, meta ChatGuardrailMetadata) error {
	tool := ToolGuardrailMetadata{
		Kind: "guardrail_event", TurnID: meta.TurnID, ToolID: "guardrail-" + meta.EventID.String(),
		IsError: meta.Action == ActionBlocked, Guardrail: meta,
	}
	if tool.IsError {
		tool.ErrorCode = "guardrail_blocked"
	}
	encoded, err := json.Marshal(tool)
	if err != nil {
		return err
	}
	params.Content, params.Metadata = meta.Summary, encoded
	_, err = q.CreateChatMessage(ctx, params)
	return err
}
