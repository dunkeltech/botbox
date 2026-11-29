// SPDX-License-Identifier: AGPL-3.0-only

package approvals

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/notify"
	"github.com/dunkeltech/botbox/backend/internal/secrets/mitmproxy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A bot in a retry loop over many repositories must not flood the chat.
const pushApprovalTurnLimit = 3

// git shows these as "! [remote rejected] main -> main (<reason>)". The bot
// reads them, so they say what to do next.
const (
	pushReasonRequested  = "bot.Box: a human must approve this push in chat; end your turn and retry the same push after approval"
	pushReasonPending    = "bot.Box: waiting for approval in chat; end your turn and retry after a human decides"
	pushReasonDenied     = "bot.Box: a human denied this push; do not retry it in this turn"
	pushReasonNoTurn     = "bot.Box: no chat turn is running to ask for approval; push from a chat turn"
	pushReasonLimit      = "bot.Box: approval card limit for this turn reached; end your turn"
	pushReasonUnreadable = "bot.Box: could not read the ref updates of this push; use a plain unsigned git push"
	pushReasonWithHeld   = "bot.Box: held because another ref in this push needs approval"
)

const branchRefPrefix = "refs/heads/"

// GatePush decides whether a git-receive-pack request of one bot may reach
// the Git host (ADR-0047). The rules of the bot's running turn apply, and an
// approval must match the exact ref update in that conversation. Without a
// running turn nobody can be asked, so a protected update is held without a
// card. signal runs after commit and may be nil.
func GatePush(ctx context.Context, pool *pgxpool.Pool, workspaceID, botID uuid.UUID, push mitmproxy.GitPush, signal notify.Signal) (mitmproxy.GitPushDecision, error) {
	allow := mitmproxy.GitPushDecision{Allow: true}
	if pool == nil || workspaceID == uuid.Nil || botID == uuid.Nil {
		return mitmproxy.GitPushDecision{}, errors.New("git push gate is not configured")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return mitmproxy.GitPushDecision{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	if err = q.LockGitPushGate(ctx, db.LockGitPushGateParams{WorkspaceID: pgID(workspaceID), BotID: pgID(botID)}); err != nil {
		return mitmproxy.GitPushDecision{}, err
	}

	turn, err := q.GetRunningBotTurn(ctx, db.GetRunningBotTurnParams{WorkspaceID: pgID(workspaceID), BotID: pgID(botID)})
	running := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return mitmproxy.GitPushDecision{}, err
	}
	var raw [][]byte
	if running {
		_, rules, ok, ruleErr := askRulesForConversation(ctx, q, turn.WorkspaceID, turn.ConversationID, turn.BotID)
		if ruleErr != nil {
			return mitmproxy.GitPushDecision{}, ruleErr
		}
		if ok {
			raw = [][]byte{rules}
		}
		running = ok
	}
	if !running {
		raw, err = q.ListBotAskRules(ctx, db.ListBotAskRulesParams{WorkspaceID: pgID(workspaceID), ID: pgID(botID)})
		if err != nil {
			return mitmproxy.GitPushDecision{}, err
		}
	}
	protected := protectedBranches(raw...)
	if len(protected) == 0 {
		return allow, nil
	}
	if push.Unreadable {
		return mitmproxy.GitPushDecision{Reason: pushReasonUnreadable}, nil
	}

	held := map[string]string{}
	var cards []Card
	opened := int64(-1)
	for _, update := range push.Updates {
		branch, ok := protectedBranch(protected, update.Ref)
		if !ok {
			continue
		}
		if !running {
			held[update.Ref] = pushReasonNoTurn
			continue
		}
		state, err := pushApprovalState(ctx, q, turn, push.Repository, update)
		if err != nil {
			return mitmproxy.GitPushDecision{}, err
		}
		switch state {
		case pushApproved:
			continue
		case pushPending:
			held[update.Ref] = pushReasonPending
			continue
		case pushDenied:
			held[update.Ref] = pushReasonDenied
			continue
		}
		if opened < 0 {
			opened, err = q.CountPushApprovalsForTurn(ctx, db.CountPushApprovalsForTurnParams{
				WorkspaceID: turn.WorkspaceID, ConversationID: turn.ConversationID, BotID: turn.BotID,
				TurnID: uuid.UUID(turn.ID.Bytes).String(),
			})
			if err != nil {
				return mitmproxy.GitPushDecision{}, err
			}
		}
		if opened+int64(len(cards)) >= pushApprovalTurnLimit {
			held[update.Ref] = pushReasonLimit
			continue
		}
		held[update.Ref] = pushReasonRequested
		cards = append(cards, Card{
			WorkspaceID:      turn.WorkspaceID,
			ConversationID:   turn.ConversationID,
			BotID:            turn.BotID,
			TriggerMessageID: turn.MessageID,
			Kind:             kindPushProtected,
			Branch:           branch,
			Repository:       push.Repository,
			Ref:              update.Ref,
			OldOID:           update.OldOID,
			NewOID:           update.NewOID,
			TurnID:           triggerID(turn.ID),
		})
	}
	if len(held) == 0 {
		return allow, nil
	}
	var ids []uuid.UUID
	for _, card := range cards {
		more, err := Open(ctx, q, card)
		if err != nil {
			return mitmproxy.GitPushDecision{}, err
		}
		ids = append(ids, more...)
	}
	if err = tx.Commit(ctx); err != nil {
		return mitmproxy.GitPushDecision{}, err
	}
	if running {
		signal.Send(ctx, workspaceID, uuid.UUID(turn.ConversationID.Bytes), ids)
	}
	return mitmproxy.GitPushDecision{Reason: pushReasonWithHeld, Refs: held}, nil
}

type pushState int

const (
	pushUnasked pushState = iota
	pushApproved
	pushPending
	pushDenied
)

func pushApprovalState(ctx context.Context, q *db.Queries, turn db.BotTurn, repository string, update mitmproxy.GitRefUpdate) (pushState, error) {
	rows, err := q.ListPushApprovalsForRef(ctx, db.ListPushApprovalsForRefParams{
		WorkspaceID: turn.WorkspaceID, ConversationID: turn.ConversationID, BotID: turn.BotID,
		Repository: repository, Ref: update.Ref,
	})
	if err != nil {
		return pushUnasked, err
	}
	state := pushUnasked
	turnID := triggerID(turn.ID)
	for _, row := range rows {
		var payload cardPayload
		if json.Unmarshal(row.Payload, &payload) != nil {
			continue
		}
		same := payload.OldOID == update.OldOID && payload.NewOID == update.NewOID
		switch {
		case row.Status == "approved" && same:
			return pushApproved, nil
		case row.Status == "pending":
			state = pushPending
		case row.Status == "denied" && same && payload.TurnID == turnID && state == pushUnasked:
			state = pushDenied
		}
	}
	return state, nil
}

// protectedBranches reads every push_protected rule. A label is a
// comma-separated list of branch names; an empty one means main and master.
// Names are lower case because a host on a case-insensitive file system
// stores Main and main in the same ref.
func protectedBranches(raws ...[]byte) map[string]bool {
	out := map[string]bool{}
	for _, raw := range raws {
		var rules []askRule
		if json.Unmarshal(raw, &rules) != nil {
			continue
		}
		for _, rule := range rules {
			if rule.Kind != kindPushProtected {
				continue
			}
			added := false
			for _, name := range strings.Split(rule.Label, ",") {
				name = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), branchRefPrefix)
				if name != "" {
					out[name] = true
					added = true
				}
			}
			if !added {
				out["main"] = true
				out["master"] = true
			}
		}
	}
	return out
}

// protectedBranch returns the branch name of a protected ref. The whole ref
// is compared in lower case for the same reason as the names.
func protectedBranch(protected map[string]bool, ref string) (string, bool) {
	if !strings.HasPrefix(strings.ToLower(ref), branchRefPrefix) {
		return "", false
	}
	name := ref[len(branchRefPrefix):]
	return name, protected[strings.ToLower(name)]
}

func pushChange(card Card) string {
	short := func(oid string) string {
		if len(oid) > 7 {
			return oid[:7]
		}
		return oid
	}
	switch {
	case strings.Trim(card.OldOID, "0") == "":
		return "new branch at " + short(card.NewOID)
	case strings.Trim(card.NewOID, "0") == "":
		return "delete at " + short(card.OldOID)
	default:
		return short(card.OldOID) + " → " + short(card.NewOID)
	}
}
