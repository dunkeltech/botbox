// SPDX-License-Identifier: AGPL-3.0-only

package groups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dunkeltech/botbox/backend/internal/approvals"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/notify"
	"github.com/dunkeltech/botbox/backend/internal/sandboxaccess"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// TeamStatusTool asks for the state and latest progress of a group colleague.
	TeamStatusTool = "get_team_status"
	// TeamProgressTool posts a progress update during the current group turn.
	TeamProgressTool = "post_team_progress"
	// SandboxAccessTool requests an explicit one-way HTTP grant to another bot's computer.
	SandboxAccessTool = "request_sandbox_http_access"
	// SandboxDestinationsTool lists bot IDs that can be used in a sandbox access request.
	SandboxDestinationsTool = "list_sandbox_destination_bots"
	// EgressExplanationTool adds a reason to a pending host approval from the proxy.
	EgressExplanationTool      = "explain_egress_request"
	sandboxDestinationPageSize = 25
	sandboxReasonMax           = 300
	teamHeartbeatFreshness     = 45 * time.Second
	teamStatusInterval         = 30 * time.Second
	teamProgressInterval       = time.Minute
	teamStatusLimit            = 12
	teamProgressLimit          = 4
	teamBlockerLimit           = 3
	teamTextLimit              = 600
)

var (
	// ErrTeamToolUnavailable covers missing, inactive, and unauthorized scopes alike.
	ErrTeamToolUnavailable = errors.New("team tool unavailable for this bot or turn")
	// ErrTeamToolArguments means the call did not match its tool schema.
	ErrTeamToolArguments = errors.New("invalid team tool arguments")
	// ErrTeamUpdateLimit means a turn used its allowance for this kind of update.
	ErrTeamUpdateLimit = errors.New("team update limit reached for this turn")
	// ErrSandboxAccessTarget means the destination bot could not be resolved in this workspace.
	ErrSandboxAccessTarget = errors.New("destination bot not found in this workspace")
	// ErrSandboxAccessPort means the port is outside 1..65535 or is reserved by the platform.
	ErrSandboxAccessPort = errors.New("invalid or reserved destination port")
	// ErrEgressApprovalUnavailable covers missing, decided, and already explained cards.
	ErrEgressApprovalUnavailable = errors.New("no pending egress approval without a reason for this host and turn")
)

// TeamToolScope identifies the invoking bot and turn from its trusted transport.
type TeamToolScope struct {
	WorkspaceID, BotID, TurnID uuid.UUID
}

// TeamTools handles group coordination without scheduling another bot turn.
type TeamTools struct {
	Pool   *pgxpool.Pool
	Now    func() time.Time
	Signal notify.Signal
}

// TeamToolDefinition describes one control-plane tool for both model transports.
type TeamToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// TeamToolResult keeps database and transport errors out of model context.
func TeamToolResult(result string, err error) string {
	if err == nil {
		return result
	}
	for _, safe := range []error{
		ErrTeamToolUnavailable, ErrTeamToolArguments, ErrTeamUpdateLimit,
		ErrSandboxAccessTarget, ErrSandboxAccessPort, approvals.ErrSandboxApprovalTurnLimit, ErrEgressApprovalUnavailable,
	} {
		if errors.Is(err, safe) {
			return safe.Error()
		}
	}
	return "team tool temporarily unavailable"
}

// TeamToolDefinitions returns fresh schemas. CLI calls must identify their current turn.
func TeamToolDefinitions(cli bool) []TeamToolDefinition {
	schema := func(required []string, props map[string]any) map[string]any {
		fields := append([]string{}, required...)
		if cli {
			fields = append(fields, "turn_id")
			props["turn_id"] = map[string]string{"type": "string", "description": "The current turn ID from your instructions."}
		}
		return map[string]any{"type": "object", "properties": props, "required": fields, "additionalProperties": false}
	}
	return []TeamToolDefinition{
		{
			Name: TeamStatusTool, Description: "Check a colleague's current state in this group and show the checked status in chat. Returns their latest progress if available. Use when you need to know whether a colleague is still working.",
			InputSchema: schema([]string{"bot"}, map[string]any{"bot": map[string]string{"type": "string", "description": "Exact name of the colleague in the group roster."}}),
		},
		{
			Name: TeamProgressTool, Description: "Post a brief milestone or blocker in this group immediately and continue the current task. Keep credentials and other secrets out of the text.",
			InputSchema: schema([]string{"text"}, map[string]any{
				"text":    map[string]any{"type": "string", "minLength": 1, "maxLength": teamTextLimit},
				"blocker": map[string]string{"type": "boolean", "description": "True when you are blocked and need help. Defaults to false."},
			}),
		},
		{
			Name: SandboxDestinationsTool, Description: "List possible sandbox HTTP destinations in this workspace during a DM or group turn. Returns bot IDs and display names. If supplied, use next_after_bot_id as the cursor for the next page.",
			InputSchema: schema(nil, map[string]any{
				"after_bot_id": map[string]any{"type": "string", "format": "uuid", "description": "Cursor from next_after_bot_id in the previous page. Omit for the first page."},
			}),
		},
		{
			Name: SandboxAccessTool, Description: "Request workspace owner or admin approval to reach an HTTP service on another bot's computer (loopback port) in this workspace. Posts an inline Allow/Deny card in the current chat.",
			InputSchema: schema([]string{"destination_bot_id", "port", "reason"}, map[string]any{
				"destination_bot_id": map[string]any{"type": "string", "format": "uuid", "description": "UUID of the destination bot in this workspace (never pass a bot name)."},
				"port":               map[string]any{"type": "integer", "minimum": 1, "maximum": 65535, "description": "Target loopback HTTP port (platform ports 5900, 6080, 9090, 9091, 9222 are forbidden)."},
				"reason":             map[string]any{"type": "string", "minLength": 1, "maxLength": sandboxReasonMax, "description": "Short explanation of why HTTP access is needed. Never include secrets."},
			}),
		},
		{
			Name: EgressExplanationTool, Description: "Explain why you need an outbound HTTPS host after the proxy blocks it and opens an approval card in the current chat.",
			InputSchema: schema([]string{"host", "reason"}, map[string]any{
				"host":   map[string]any{"type": "string", "maxLength": 253, "description": "Exact blocked DNS host without a scheme, port, or path."},
				"reason": map[string]any{"type": "string", "minLength": 1, "maxLength": egressReasonMax, "description": "One sentence naming the task step that needs access. Keep credentials and other secrets out."},
			}),
		},
	}
}

type teamToolArgs struct {
	Bot              *string         `json:"bot"`
	Text             *string         `json:"text"`
	Blocker          json.RawMessage `json:"blocker"`
	DestinationBotID *uuid.UUID      `json:"destination_bot_id"`
	AfterBotID       *uuid.UUID      `json:"after_bot_id"`
	Port             *int            `json:"port"`
	Reason           *string         `json:"reason"`
	Host             *string         `json:"host"`
	TurnID           *uuid.UUID      `json:"turn_id"`
}

type teamStatus struct {
	BotID        uuid.UUID  `json:"botId"`
	Name         string     `json:"name"`
	State        string     `json:"state"`
	WorkingSince *time.Time `json:"workingSince,omitempty"`
	Progress     string     `json:"progress,omitempty"`
	ProgressAt   *time.Time `json:"progressAt,omitempty"`
}

type teamUpdateMeta struct {
	TurnID  uuid.UUID   `json:"turnId"`
	Blocker bool        `json:"blocker,omitempty"`
	Status  *teamStatus `json:"status,omitempty"`
}

// Call commits a team update before signaling readers. Authorization and limits
// are checked under the group and turn locks so concurrent calls cannot bypass them.
func (s TeamTools) Call(ctx context.Context, scope TeamToolScope, name string, raw json.RawMessage) (string, error) {
	args, err := parseTeamToolArgs(name, raw, scope.TurnID)
	if err != nil {
		return "", err
	}
	if s.Pool == nil || scope.WorkspaceID == uuid.Nil || scope.BotID == uuid.Nil || scope.TurnID == uuid.Nil {
		return "", ErrTeamToolUnavailable
	}
	if name == SandboxAccessTool || name == SandboxDestinationsTool {
		return s.callSandboxTool(ctx, scope, name, args)
	}
	if name == EgressExplanationTool {
		return s.explainEgressApproval(ctx, scope, args)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	turn, err := q.GetBotTurn(ctx, db.GetBotTurnParams{WorkspaceID: pgID(scope.WorkspaceID), ID: pgID(scope.TurnID)})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && turn.BotID != pgID(scope.BotID)) {
		return "", ErrTeamToolUnavailable
	}
	if err != nil {
		return "", err
	}
	group, err := q.GetGroupForUpdate(ctx, db.GetGroupForUpdateParams{WorkspaceID: turn.WorkspaceID, ID: turn.ConversationID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && name == TeamStatusTool && !group.BotTalk) {
		return "", ErrTeamToolUnavailable
	}
	if err != nil {
		return "", err
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	_, err = q.LockTeamToolTurn(ctx, db.LockTeamToolTurnParams{
		WorkspaceID: turn.WorkspaceID, ConversationID: turn.ConversationID, ID: turn.ID, BotID: turn.BotID,
		FreshSince: timestamp(now.Add(-teamHeartbeatFreshness)),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrTeamToolUnavailable
	}
	if err != nil {
		return "", err
	}
	runtime, err := q.GetBotRuntime(ctx, db.GetBotRuntimeParams{WorkspaceID: turn.WorkspaceID, ID: turn.BotID})
	if err != nil {
		return "", err
	}
	if runtime.Paused || runtime.Controlled {
		return "", ErrTeamToolUnavailable
	}
	updates, err := q.ListTeamTurnUpdates(ctx, db.ListTeamTurnUpdatesParams{
		WorkspaceID: turn.WorkspaceID, ConversationID: turn.ConversationID, TurnID: scope.TurnID.String(),
	})
	if err != nil {
		return "", err
	}
	meta := teamUpdateMeta{TurnID: scope.TurnID}
	kind, content, response := "progress", "", `{"posted":true}`
	if name == TeamStatusTool {
		status, err := lookupTeamStatus(ctx, q, turn, *args.Bot, now)
		if err != nil {
			return "", err
		}
		result, err := json.Marshal(status)
		if err != nil {
			return "", err
		}
		if !allowTeamStatus(updates, status.BotID, now) {
			return string(result), nil
		}
		meta.Status = &status
		kind, content, response = "team_status", status.Name+": "+status.State, string(result)
	} else {
		content = *args.Text
		meta.Blocker = string(args.Blocker) == "true"
		if reason, err := allowTeamProgress(updates, content, meta.Blocker, now); reason != "" || err != nil {
			return reason, err
		}
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return "", err
	}
	if err = q.CreateTeamUpdate(ctx, db.CreateTeamUpdateParams{
		WorkspaceID: turn.WorkspaceID, ConversationID: turn.ConversationID, SenderBotID: turn.BotID,
		Kind: kind, Content: content, Metadata: data, CreatedAt: timestamp(now),
	}); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	if s.Signal != nil {
		// An empty notification batch still refreshes the chat. The transcript
		// is durable, so a signal failure cannot cause the write to be retried.
		s.Signal(ctx, scope.WorkspaceID, uuid.UUID(turn.ConversationID.Bytes), nil)
	}
	return response, nil
}

func parseTeamToolArgs(name string, raw json.RawMessage, turnID uuid.UUID) (teamToolArgs, error) {
	var args teamToolArgs
	if len(raw) > 4096 {
		return args, ErrTeamToolArguments
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&args) != nil || decoder.Decode(new(any)) != io.EOF || (args.TurnID != nil && *args.TurnID != turnID) {
		return args, ErrTeamToolArguments
	}
	if args.AfterBotID != nil && (name != SandboxDestinationsTool || *args.AfterBotID == uuid.Nil) {
		return args, ErrTeamToolArguments
	}
	if args.Host != nil && name != EgressExplanationTool {
		return args, ErrTeamToolArguments
	}
	switch name {
	case TeamStatusTool:
		if !validTeamText(args.Bot, 255) || args.Text != nil || len(args.Blocker) != 0 || args.DestinationBotID != nil || args.Port != nil || args.Reason != nil {
			return args, ErrTeamToolArguments
		}
	case TeamProgressTool:
		if !validTeamText(args.Text, teamTextLimit) || args.Bot != nil || (len(args.Blocker) != 0 && string(args.Blocker) != "true" && string(args.Blocker) != "false") || args.DestinationBotID != nil || args.Port != nil || args.Reason != nil {
			return args, ErrTeamToolArguments
		}
	case SandboxAccessTool:
		if args.DestinationBotID == nil || *args.DestinationBotID == uuid.Nil || !validTeamText(args.Reason, sandboxReasonMax) || args.Port == nil || args.Bot != nil || args.Text != nil || len(args.Blocker) != 0 {
			return args, ErrTeamToolArguments
		}
		if err := sandboxaccess.ValidatePort(*args.Port); err != nil {
			return args, ErrSandboxAccessPort
		}
	case SandboxDestinationsTool:
		if args.Bot != nil || args.Text != nil || len(args.Blocker) != 0 || args.DestinationBotID != nil || args.Port != nil || args.Reason != nil {
			return args, ErrTeamToolArguments
		}
	case EgressExplanationTool:
		if args.Bot != nil || args.Text != nil || len(args.Blocker) != 0 || args.DestinationBotID != nil || args.Port != nil || !validEgressExplanation(&args) {
			return args, ErrTeamToolArguments
		}
	default:
		return args, ErrTeamToolArguments
	}
	return args, nil
}

func (s TeamTools) callSandboxTool(ctx context.Context, scope TeamToolScope, name string, args teamToolArgs) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	q := db.New(s.Pool)
	turn, err := q.GetBotTurn(ctx, db.GetBotTurnParams{
		WorkspaceID: pgID(scope.WorkspaceID),
		ID:          pgID(scope.TurnID),
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (turn.BotID != pgID(scope.BotID) || turn.Status != "running" || turn.StopRequested)) {
		return "", ErrTeamToolUnavailable
	}
	if err != nil {
		return "", err
	}
	runtime, err := q.GetBotRuntime(ctx, db.GetBotRuntimeParams{
		WorkspaceID: turn.WorkspaceID,
		ID:          turn.BotID,
	})
	if err != nil {
		return "", err
	}
	if runtime.Paused || runtime.Controlled {
		return "", ErrTeamToolUnavailable
	}
	if name == SandboxDestinationsTool {
		return listSandboxDestinations(ctx, q, turn, args.AfterBotID)
	}
	return s.callSandboxAccess(ctx, q, turn, args)
}

func listSandboxDestinations(ctx context.Context, q *db.Queries, turn db.BotTurn, afterBotID *uuid.UUID) (string, error) {
	params := db.ListSandboxDestinationBotsParams{
		WorkspaceID: turn.WorkspaceID,
		CallerBotID: turn.BotID,
		PageLimit:   sandboxDestinationPageSize + 1,
	}
	if afterBotID != nil {
		params.AfterBotID = pgID(*afterBotID)
	}
	rows, err := q.ListSandboxDestinationBots(ctx, params)
	if err != nil {
		return "", err
	}
	type destination struct {
		BotID uuid.UUID `json:"bot_id"`
		Name  string    `json:"name"`
	}
	page := struct {
		Bots           []destination `json:"bots"`
		NextAfterBotID *uuid.UUID    `json:"next_after_bot_id,omitempty"`
	}{Bots: make([]destination, 0, min(len(rows), sandboxDestinationPageSize))}
	if len(rows) > sandboxDestinationPageSize {
		rows = rows[:sandboxDestinationPageSize]
		next := uuid.UUID(rows[len(rows)-1].ID.Bytes)
		page.NextAfterBotID = &next
	}
	for _, row := range rows {
		page.Bots = append(page.Bots, destination{BotID: uuid.UUID(row.ID.Bytes), Name: row.Name})
	}
	body, err := json.Marshal(page)
	return string(body), err
}

func (s TeamTools) callSandboxAccess(ctx context.Context, q *db.Queries, turn db.BotTurn, args teamToolArgs) (string, error) {
	destBot, err := q.GetWorkspaceBotByID(ctx, db.GetWorkspaceBotByIDParams{
		WorkspaceID: turn.WorkspaceID,
		ID:          pgID(*args.DestinationBotID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrSandboxAccessTarget
	}
	if err != nil {
		return "", err
	}
	if destBot.ID == turn.BotID {
		return "", ErrSandboxAccessTarget
	}

	destBotID := uuid.UUID(destBot.ID.Bytes)
	port := *args.Port
	internalURL := sandboxaccess.FormatInternalURL(destBotID, port)

	if _, grantErr := q.GetSandboxHTTPGrantByRoute(ctx, db.GetSandboxHTTPGrantByRouteParams{
		WorkspaceID:      turn.WorkspaceID,
		SourceBotID:      turn.BotID,
		DestinationBotID: destBot.ID,
		DestinationPort:  int32(port), // #nosec G115 -- ValidatePort bounds port to 1..65535
		Protocol:         sandboxaccess.ProtocolHTTP,
	}); grantErr == nil {
		body, mErr := json.Marshal(map[string]any{
			"status": "already_granted",
			"url":    internalURL,
			"port":   port,
		})
		if mErr != nil {
			return "", mErr
		}
		return string(body), nil
	} else if !errors.Is(grantErr, pgx.ErrNoRows) {
		return "", grantErr
	}

	approvalID, created, err := approvals.OpenSandboxHTTP(ctx, s.Pool, approvals.SandboxHTTPRequest{
		WorkspaceID:        uuid.UUID(turn.WorkspaceID.Bytes),
		TurnID:             uuid.UUID(turn.ID.Bytes),
		SourceBotID:        uuid.UUID(turn.BotID.Bytes),
		DestinationBotID:   destBotID,
		DestinationBotName: destBot.Name,
		DestinationPort:    port,
		Reason:             strings.TrimSpace(*args.Reason),
	}, s.Signal)
	if err != nil {
		return "", err
	}
	if approvalID == uuid.Nil {
		return "", ErrTeamToolUnavailable
	}
	body, err := json.Marshal(map[string]any{
		"status":      "pending_approval",
		"approval_id": approvalID.String(),
		"created":     created,
		"url":         internalURL,
		"port":        port,
	})
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func validTeamText(text *string, limit int) bool {
	if text == nil {
		return false
	}
	*text = strings.TrimSpace(*text)
	return *text != "" && utf8.RuneCountInString(*text) <= limit && !strings.ContainsRune(*text, 0)
}

func lookupTeamStatus(ctx context.Context, q *db.Queries, turn db.BotTurn, name string, now time.Time) (teamStatus, error) {
	peers, err := q.FindTeamPeer(ctx, db.FindTeamPeerParams{WorkspaceID: turn.WorkspaceID, ConversationID: turn.ConversationID, BotName: name})
	if err != nil {
		return teamStatus{}, err
	}
	if len(peers) != 1 || peers[0] == turn.BotID {
		return teamStatus{}, ErrTeamToolUnavailable
	}
	return readTeamStatus(ctx, q, turn.WorkspaceID, turn.ConversationID, peers[0], now)
}

func readTeamStatus(ctx context.Context, q *db.Queries, workspace, conversation, bot pgtype.UUID, now time.Time) (teamStatus, error) {
	activity, err := q.GetTeamPeerActivity(ctx, db.GetTeamPeerActivityParams{WorkspaceID: workspace, ConversationID: conversation, MemberID: bot})
	if err != nil {
		return teamStatus{}, err
	}
	return statusFromActivity(bot, activity, now), nil
}

func statusFromActivity(bot pgtype.UUID, activity db.GetTeamPeerActivityRow, now time.Time) teamStatus {
	status := teamStatus{BotID: uuid.UUID(bot.Bytes), Name: activity.Name, State: activity.TurnStatus}
	switch {
	case activity.TurnStatus == "running" && (!activity.HeartbeatAt.Valid || activity.HeartbeatAt.Time.Before(now.Add(-teamHeartbeatFreshness))):
		status.State = "unknown"
	case activity.TurnStatus == "running" && activity.StopRequested:
		status.State = "stopping"
	case activity.TurnStatus == "running":
		status.State = "working"
		started := activity.UpdatedAt.Time.UTC()
		status.WorkingSince = &started
	case activity.AwaitingApproval && activity.TurnStatus != "waiting_secret":
		status.State = "waiting_approval"
	}
	if activity.ProgressAt.Valid && activity.Progress != "" {
		at := activity.ProgressAt.Time.UTC()
		status.Progress, status.ProgressAt = activity.Progress, &at
	}
	return status
}

func allowTeamProgress(rows []db.ListTeamTurnUpdatesRow, text string, blocker bool, now time.Time) (string, error) {
	count, limit := 0, teamProgressLimit
	if blocker {
		limit = teamBlockerLimit
	}
	for _, row := range rows {
		if row.Kind != "progress" {
			continue
		}
		var meta teamUpdateMeta
		if json.Unmarshal(row.Metadata, &meta) != nil || meta.Blocker != blocker {
			continue
		}
		if row.Content == text {
			return `{"posted":false,"reason":"already posted"}`, nil
		}
		if !blocker && row.CreatedAt.Time.After(now.Add(-teamProgressInterval)) {
			return `{"posted":false,"reason":"wait one minute between routine updates"}`, nil
		}
		count++
	}
	if count >= limit {
		return "", ErrTeamUpdateLimit
	}
	return "", nil
}

func allowTeamStatus(rows []db.ListTeamTurnUpdatesRow, bot uuid.UUID, now time.Time) bool {
	count := 0
	for _, row := range rows {
		if row.Kind != "team_status" {
			continue
		}
		count++
		var meta teamUpdateMeta
		if row.CreatedAt.Time.After(now.Add(-teamStatusInterval)) && json.Unmarshal(row.Metadata, &meta) == nil && meta.Status != nil && meta.Status.BotID == bot {
			return false
		}
	}
	return count < teamStatusLimit
}
