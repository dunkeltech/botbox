// SPDX-License-Identifier: AGPL-3.0-only

package budgets

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// contextProfileTimeout bounds the extra insert, which runs while the
// request still holds the workspace spend lock.
const contextProfileTimeout = 2 * time.Second

// storeContextProfile saves the structural profile of an admitted chat-turn
// request for the context usage view (ADR-0060). The view is diagnostic, so a
// failure is logged and never blocks or fails the model request. It runs
// after the usage record exists, which the profile references.
func storeContextProfile(ctx context.Context, q *db.Queries, workspace, bot, turn, request pgtype.UUID, model string) {
	profile, extended, ok := llmproxy.RequestContextProfile(ctx)
	if !ok || !turn.Valid {
		return
	}
	data, err := json.Marshal(profile)
	if err != nil {
		return
	}
	insertCtx, cancel := context.WithTimeout(ctx, contextProfileTimeout)
	defer cancel()
	err = q.InsertModelRequestContext(insertCtx, db.InsertModelRequestContextParams{
		WorkspaceID:     workspace,
		RequestID:       request,
		BotID:           bot,
		TurnID:          turn,
		Protocol:        profile.Protocol,
		Model:           model,
		ExtendedContext: extended,
		MessageCount:    clampInt32(profile.MessageCount),
		ToolCount:       clampInt32(profile.ToolCount),
		Profile:         data,
	})
	if err != nil {
		// Only the SQLSTATE: driver details can echo row values.
		code := "unknown"
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			code = pgErr.Code
		} else if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			code = "timeout"
		}
		slog.Warn("context profile not stored", "bot_id", uuidString(bot), "sqlstate", code)
	}
}

func clampInt32(n int) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	if n < 0 {
		return 0
	}
	return int32(n) // #nosec G115 -- clamped above
}

func uuidString(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	value, err := id.Value()
	if err != nil {
		return ""
	}
	text, _ := value.(string)
	return text
}
