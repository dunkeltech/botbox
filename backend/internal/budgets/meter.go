// SPDX-License-Identifier: AGPL-3.0-only

package budgets

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/codexplan"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/observability"
	"github.com/dunkeltech/botbox/backend/internal/secrets/llmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ProxyAdmission reserves cost before a request and settles outside cancellation.
// Opaque or unbounded budgeted requests retain per-request serialization. A crash
// leaves a durable reservation or unknown cost, never free budget capacity.
func ProxyAdmission(pool *pgxpool.Pool, workspaceID, botID uuid.UUID, now func() time.Time) func(context.Context, string, string, string) (func(llmproxy.Usage) error, error) {
	return ProxyAdmissionWithMetrics(pool, workspaceID, botID, now, nil)
}

// ProxyAdmissionWithMetrics reserves cost before a request, settles outside
// cancellation, and records token and USD cost Prometheus metrics when provided.
func ProxyAdmissionWithMetrics(pool *pgxpool.Pool, workspaceID, botID uuid.UUID, now func() time.Time, metrics *observability.Metrics) func(context.Context, string, string, string) (func(llmproxy.Usage) error, error) {
	if now == nil {
		now = time.Now
	}
	return func(ctx context.Context, provider, model, _ string) (_ func(llmproxy.Usage) error, err error) {
		if pool == nil || workspaceID == uuid.Nil || botID == uuid.Nil {
			return nil, errors.New("proxy identity unavailable")
		}
		q, release, err := lockSpend(ctx, pool, workspaceID)
		if err != nil {
			return nil, err
		}
		retained := false
		defer func() {
			if !retained {
				release()
			}
		}()
		ws, bot := pgtype.UUID{Bytes: workspaceID, Valid: true}, pgtype.UUID{Bytes: botID, Valid: true}
		state, err := q.GetBotRuntime(ctx, db.GetBotRuntimeParams{WorkspaceID: ws, ID: bot})
		if err != nil || state.Paused {
			return nil, errors.New("bot execution suspended")
		}
		var turn db.BotTurn
		var turnID pgtype.UUID
		// Claude Code retries a 429 for minutes. The mark lets the worker end
		// the turn as budget_exceeded right away (ADR-0048). This runs before
		// release, so it still holds the spend lock. A failed mark keeps the
		// denial: the request must not reach the provider either way.
		defer func() {
			if !turnID.Valid || !errors.Is(err, llmproxy.ErrBudgetExceeded) {
				return
			}
			// The CLI may already have dropped this request.
			markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if markErr := q.MarkBotTurnBudgetStopped(markCtx, db.MarkBotTurnBudgetStoppedParams{WorkspaceID: ws, ID: turnID}); markErr != nil {
				err = errors.Join(err, fmt.Errorf("mark turn budget stop: %w", markErr))
			}
		}()
		priceProvider := provider
		subscription := llmproxy.SubscriptionRequest(ctx)
		// summary marks a request of the summary run the API started in the
		// bot's computer (ADR-0062). Only the API sets the turn's summary
		// model, so the sandbox cannot widen the model pin by itself.
		summary := false
		if provider == llmproxy.ProviderOpenAIPlan {
			revision := llmproxy.PlanRevision(ctx)
			if revision == "" {
				return nil, llmproxy.ErrPlanAccess
			}
			if err = codexplan.CheckDesktopOpenAI(ctx, q, ws, bot, revision); err != nil {
				if errors.Is(err, codexplan.ErrForbidden) || errors.Is(err, codexplan.ErrReconnect) {
					return nil, llmproxy.ErrPlanAccess
				}
				return nil, err
			}
			priceProvider = llmproxy.ProviderOpenAI
		} else {
			// A desktop CLI can use the metered route without a chat turn.
			var turnErr error
			turn, turnErr = q.GetRunningBotTurn(ctx, db.GetRunningBotTurnParams{WorkspaceID: ws, BotID: bot})
			if turnErr == nil {
				turnID = turn.ID
			} else if !errors.Is(turnErr, pgx.ErrNoRows) {
				return nil, turnErr
			}
			summary = turnID.Valid && turn.SummaryModel.Valid && model == turn.SummaryModel.String
			if provider == llmproxy.ProviderOpenAI && !turnID.Valid && subscription {
				if err = codexplan.CheckDesktopOpenAI(ctx, q, ws, bot, llmproxy.PlanRevision(ctx)); err != nil {
					if errors.Is(err, codexplan.ErrForbidden) || errors.Is(err, codexplan.ErrReconnect) {
						return nil, llmproxy.ErrPlanAccess
					}
					return nil, err
				}
			} else {
				config, cfgErr := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: ws, ID: bot})
				_, configured := bots.RunnerForProvider(config.LlmProvider)
				if cfgErr != nil || configured != provider {
					return nil, errors.New("provider is not configured for bot")
				}
				// A summary run may use the turn's summary model instead of
				// the pinned bot model.
				if !summary && provider == llmproxy.ProviderOpenRouter && model != config.LlmModel {
					// Pi can resolve model patterns fuzzily. Meter only the exact saved OpenRouter ID.
					return nil, errors.New("OpenRouter model is not configured for bot")
				}
				if !summary && provider == llmproxy.ProviderOpenAICompatible && model != config.LlmModel {
					// An endpoint can serve many models under one price key, so
					// only the saved model is admitted and priced (ADR-0059).
					return nil, errors.New("endpoint model is not configured for bot")
				}
			}
		}

		if err = Check(ctx, q, workspaceID, botID, now()); err != nil {
			return nil, err
		}
		limits, err := q.ListBudgetState(ctx, db.ListBudgetStateParams{WorkspaceID: ws, BotID: bot, AsOf: pgtype.Timestamptz{Time: now(), Valid: true}})
		if err != nil {
			return nil, err
		}
		var groupLimit *int64
		var groupSpent int64
		if turnID.Valid {
			group, groupErr := q.GetGroup(ctx, db.GetGroupParams{WorkspaceID: ws, ID: turn.ConversationID})
			if groupErr != nil && !errors.Is(groupErr, pgx.ErrNoRows) {
				return nil, groupErr
			}
			if groupErr == nil && group.BudgetLimitMicros.Valid {
				groupLimit = &group.BudgetLimitMicros.Int64
				committed, e := q.GroupBudgetCommitment(ctx, db.GroupBudgetCommitmentParams{WorkspaceID: ws, ConversationID: turn.ConversationID})
				if e != nil {
					return nil, e
				}
				if committed.UnknownRows > 0 {
					return nil, ErrUsageReconciliationRequired
				}
				groupSpent = committed.CommittedMicros
				if groupSpent >= *groupLimit {
					return nil, llmproxy.ErrBudgetExceeded
				}
			}
		}
		limited := len(limits) > 0 || groupLimit != nil
		var subscriptionBudgeted bool
		if subscription {
			subscriptionBudgeted, err = q.GetSubscriptionBudgetPolicy(ctx, ws)
			if err != nil {
				return nil, err
			}
		}
		budgeted := !subscription || subscriptionBudgeted
		price, priceErr := q.GetModelPrice(ctx, db.GetModelPriceParams{WorkspaceID: ws, Provider: priceProvider, Model: model})
		if priceErr != nil && !errors.Is(priceErr, pgx.ErrNoRows) {
			return nil, priceErr
		}
		if limited && priceErr != nil && budgeted {
			return nil, llmproxy.ErrModelPriceRequired
		}
		var reserved pgtype.Int8
		if input, output, bounded := llmproxy.RequestTokenBound(ctx); limited && bounded && budgeted {
			inputRate := max(price.InputMicrosPerMillion, price.CacheMicrosPerMillion)
			amount, e := PriceMicros(input, output, 0, inputRate, price.OutputMicrosPerMillion, 0)
			if e != nil {
				return nil, e
			}
			for _, limit := range limits {
				if amount > limit.LimitMicros-limit.SpentMicros-limit.ReservedMicros {
					return nil, llmproxy.ErrBudgetExceeded
				}
			}
			if groupLimit != nil && amount > *groupLimit-groupSpent {
				return nil, llmproxy.ErrBudgetExceeded
			}
			reserved = pgtype.Int8{Int64: amount, Valid: true}
		}
		billingKind := "metered"
		if subscription {
			billingKind = "subscription"
		}
		purpose := "turn"
		if summary {
			purpose = "summary"
		}
		request := pgtype.UUID{Bytes: uuid.New(), Valid: true}
		if err = q.RecordTurnUsage(ctx, db.RecordTurnUsageParams{WorkspaceID: ws, BotID: bot, TurnID: turnID, RequestID: request, Source: "proxy_meter", Provider: priceProvider, Model: model, BillingKind: billingKind, SubscriptionBudgeted: subscriptionBudgeted, CreatedAt: pgtype.Timestamptz{Time: now(), Valid: true}, Purpose: purpose}); err != nil {
			return nil, err
		}
		if reserved.Valid {
			rows, e := q.ReserveProxyUsage(ctx, db.ReserveProxyUsageParams{WorkspaceID: ws, RequestID: request, ReservedMicros: reserved})
			if e != nil {
				return nil, e
			}
			if rows != 1 {
				return nil, errors.New("usage record disappeared")
			}
		}
		// A summary request is not part of the bot's own context, so the
		// context usage view must not show it (ADR-0060, ADR-0062).
		if !summary {
			storeContextProfile(ctx, q, ws, bot, turnID, request, model)
		}
		retained = limited && budgeted && !reserved.Valid
		var requestBytes int64
		if profile, _, ok := llmproxy.RequestContextProfile(ctx); ok {
			requestBytes = profile.BodyBytes
		}
		var once sync.Once
		var settleErr error
		return func(usage llmproxy.Usage) error {
			once.Do(func() {
				settlement, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				settleQ := q
				if retained {
					defer release()
				} else {
					var unlock func()
					settleQ, unlock, settleErr = lockSpend(settlement, pool, workspaceID)
					if settleErr != nil {
						return
					}
					defer unlock()
				}
				var cost, internalCharge pgtype.Int8
				valid := usage.Known && usage.InputTokens >= 0 && usage.OutputTokens >= 0 && usage.CacheTokens >= 0 && usage.CacheTokens <= usage.InputTokens
				// With all rates at zero the charge is zero for any token count,
				// so a stream that ended without usage (for example a local model
				// server that ran out of memory, ADR-0059) needs no review and
				// must not block monetary budgets.
				freeModel := priceErr == nil && price.InputMicrosPerMillion == 0 && price.OutputMicrosPerMillion == 0 && price.CacheMicrosPerMillion == 0
				// A stopped turn often cuts a stream before the provider's final
				// usage report. Charging an overcounting estimate keeps budgets
				// safe without making an admin unblock the bot (ADR-0063).
				estimated := false
				if !valid && !freeModel && budgeted && priceErr == nil {
					if estimate, ok := EstimateInterruptedUsage(usage, requestBytes); ok {
						usage, valid, estimated = estimate, true, true
					}
				}
				if (valid || freeModel) && budgeted {
					var amount int64
					var e error
					switch {
					case !valid:
						amount = 0
					case usage.ReportedCost != "" && !subscription:
						amount, e = ReportedMicros(string(usage.ReportedCost))
					case usage.InputTokens == 0 && usage.OutputTokens == 0:
						amount = 0
					case priceErr == nil:
						amount, e = PriceMicros(usage.InputTokens, usage.OutputTokens, usage.CacheTokens, price.InputMicrosPerMillion, price.OutputMicrosPerMillion, price.CacheMicrosPerMillion)
					default:
						e = errors.New("model price unavailable")
					}
					// The reservation is an upper bound for the whole request,
					// so an estimate above it is capped instead of left open.
					if e == nil && estimated && reserved.Valid {
						amount = min(amount, reserved.Int64)
					}
					if e == nil && (!reserved.Valid || amount <= reserved.Int64) {
						if subscription {
							internalCharge = pgtype.Int8{Int64: amount, Valid: true}
						} else {
							cost = pgtype.Int8{Int64: amount, Valid: true}
						}
					}
				}
				// Unknown or excessive usage clears the estimate but keeps a
				// durable unknown charge, blocking monetary budgets for review.
				// Cache writes are part of the input total; a report that
				// claims more than the total is unreliable and is dropped.
				if !valid || usage.CacheWriteTokens < 0 || usage.CacheWriteTokens > usage.InputTokens-usage.CacheTokens {
					usage.CacheWriteTokens = 0
				}
				if !valid {
					usage.InputTokens, usage.OutputTokens, usage.CacheTokens = 0, 0, 0
				}
				rows, e := settleQ.SettleProxyUsage(settlement, db.SettleProxyUsageParams{WorkspaceID: ws, RequestID: request, InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CacheTokens: usage.CacheTokens, CacheWriteTokens: usage.CacheWriteTokens, CostMicros: cost, InternalChargeMicros: internalCharge, UsageKnown: pgtype.Bool{Bool: valid && !estimated, Valid: true}, UsageEstimated: estimated})
				if e != nil {
					settleErr = e
				} else if rows != 1 {
					settleErr = errors.New("usage record disappeared")
				} else if metrics != nil && valid {
					wsLabel := workspaceID.String()
					botLabel := botID.String()
					if usage.InputTokens > 0 {
						metrics.TokensTotal.WithLabelValues(wsLabel, botLabel, priceProvider, "input").Add(float64(usage.InputTokens))
					}
					if usage.OutputTokens > 0 {
						metrics.TokensTotal.WithLabelValues(wsLabel, botLabel, priceProvider, "output").Add(float64(usage.OutputTokens))
					}
					if usage.CacheTokens > 0 {
						metrics.TokensTotal.WithLabelValues(wsLabel, botLabel, priceProvider, "cache").Add(float64(usage.CacheTokens))
					}
					if cost.Valid && cost.Int64 > 0 {
						metrics.CostUSDTotal.WithLabelValues(wsLabel, botLabel, priceProvider).Add(float64(cost.Int64) / 1_000_000.0)
					}
				}
			})
			return settleErr
		}, nil
	}
}

func lockSpend(ctx context.Context, pool *pgxpool.Pool, workspace uuid.UUID) (*db.Queries, func(), error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	q := db.New(conn)
	if err = q.LockWorkspaceSpend(ctx, workspace.String()); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = conn.Hijack().Close(cleanup)
		return nil, nil, err
	}
	return q, func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if q.UnlockWorkspaceSpend(cleanup, workspace.String()) != nil {
			_ = conn.Hijack().Close(cleanup)
		} else {
			conn.Release()
		}
	}, nil
}

// CheckSerialized reads commitments under the same short lock used for admission.
func CheckSerialized(ctx context.Context, pool *pgxpool.Pool, workspace, bot uuid.UUID, now time.Time) error {
	if pool == nil {
		return errors.New("budget database unavailable")
	}
	q, release, err := lockSpend(ctx, pool, workspace)
	if err != nil {
		return err
	}
	defer release()
	return Check(ctx, q, workspace, bot, now)
}
