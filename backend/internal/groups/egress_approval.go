// SPDX-License-Identifier: AGPL-3.0-only

package groups

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/dunkeltech/botbox/backend/internal/egresspolicy"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/guardrails"
	"github.com/dunkeltech/botbox/backend/internal/observability"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const egressReasonMax = 300

func validEgressExplanation(args *teamToolArgs) bool {
	if args.Host == nil || !validTeamText(args.Reason, egressReasonMax) {
		return false
	}
	host, ok := egresspolicy.NormalizeAndValidateHost(*args.Host)
	if !ok {
		return false
	}
	*args.Host = host
	reason := *args.Reason
	return strings.IndexFunc(reason, unicode.IsControl) == -1 &&
		!guardrails.ContainsCredential(reason) && observability.ScrubString(reason) == reason
}

func (s TeamTools) explainEgressApproval(ctx context.Context, scope TeamToolScope, args teamToolArgs) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	conversationID, err := db.New(s.Pool).ExplainPendingEgressApproval(ctx, db.ExplainPendingEgressApprovalParams{
		WorkspaceID: pgID(scope.WorkspaceID),
		BotID:       pgID(scope.BotID),
		TurnID:      pgID(scope.TurnID),
		Host:        *args.Host,
		Reason:      *args.Reason,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrEgressApprovalUnavailable
	}
	if err != nil {
		return "", err
	}
	if s.Signal != nil {
		s.Signal(ctx, scope.WorkspaceID, uuid.UUID(conversationID.Bytes), nil)
	}
	return `{"status":"reason_recorded"}`, nil
}
