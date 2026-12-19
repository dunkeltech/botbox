// SPDX-License-Identifier: AGPL-3.0-only

package buildlines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	botcli "github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/githost"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// PublicGitLab needs no registration in the workspace.
	PublicGitLab = "https://gitlab.com:443"
	// PublicGitHub is the only GitHub origin. GitHub Enterprise has another API.
	PublicGitHub = "https://github.com:443"
	// MaxLines caps the build lines of one workspace.
	MaxLines = 50
	// MaxBots caps the bots of one line. A group chat holds 50 members.
	MaxBots = 30
	// MaxPeople caps the people named for the chat of a new line.
	MaxPeople = 19

	maxBudgetMicros = 1_000_000_000_000
	maxProjectPath  = 255
	chatTurnLimit   = 100
	chatHandoffs    = 3
	uniqueViolation = "23505"

	// Bots in a line work without a person, so a direct push to a protected
	// branch must always stop at the egress proxy (ADR-0047).
	chatAskBefore = `[{"kind":"push_protected","label":""}]`
)

var (
	// ErrNotFound covers missing build lines and those of other workspaces.
	ErrNotFound = errors.New("build line not found")
	// ErrForbidden means the caller may not change this line or use a named bot.
	ErrForbidden = errors.New("insufficient permissions for this build line or bot")
	// ErrBotNotFound covers missing bots and bots of other workspaces.
	ErrBotNotFound = errors.New("bot not found")
	// ErrNameTaken rejects a second line with the same name.
	ErrNameTaken = errors.New("a build line with this name already exists")
	// ErrVersionConflict means the line changed after the caller read it.
	ErrVersionConflict = errors.New("the build line has changed; read it again")
	// ErrLimitReached rejects lines beyond MaxLines.
	ErrLimitReached = errors.New("workspace build line limit reached")
	// ErrBusy rejects deleting a line while one of its runs is not finished.
	ErrBusy = errors.New("the build line has unfinished runs")

	projectPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(?:/[A-Za-z0-9_][A-Za-z0-9_.-]*)+$`)
)

// Input holds the settings that create and update share.
type Input struct {
	Name        string
	GitProvider githost.Provider
	GitOrigin   string
	ProjectPath string
	// GitTokenSecretID names the workspace secret that bot.Box uses to read
	// checks and to merge. Nil leaves the line not ready.
	GitTokenSecretID    *uuid.UUID
	Definition          Definition
	Bots                map[string][]uuid.UUID
	LeadBotID           uuid.UUID
	RunBudgetMicros     *int64
	RunTimeLimitMinutes int32
	MaxParallelRuns     int32
	// AutoLabel makes the line pick up open issues with this label. Nil turns
	// it off.
	AutoLabel *string
}

// Line is a build line with its bots by role key.
type Line struct {
	db.BuildLine
	Definition Definition
	LeadBotID  pgtype.UUID
	Bots       map[string][]db.ListBuildLineBotsRow
}

// Service changes the build lines of a workspace.
type Service struct {
	Pool *pgxpool.Pool
	Ring *secrets.KeyRing
}

func (in Input) normalize() (Input, error) {
	var err error
	if in.Name, err = cleanLine("the name", in.Name, maxNameChars); err != nil {
		return in, err
	}
	if in.Definition, err = in.Definition.Normalize(); err != nil {
		return in, err
	}
	if len(in.ProjectPath) > maxProjectPath || !projectPattern.MatchString(in.ProjectPath) {
		return in, invalid("the project path must look like group/project")
	}
	switch in.GitProvider {
	case githost.GitLab:
	case githost.GitHub, githost.Gitea:
		if in.GitProvider == githost.GitHub && in.GitOrigin != PublicGitHub {
			return in, invalid("GitHub lines use %s", PublicGitHub)
		}
		for _, s := range in.Definition.Steps {
			for _, g := range s.Gates {
				// Only GitLab reports a coverage value for a commit.
				if g.Type == GateCoverage {
					return in, invalid("the coverage gate needs GitLab")
				}
			}
		}
	default:
		return in, invalid("the git provider must be gitlab, github or gitea")
	}
	if in.RunBudgetMicros != nil && (*in.RunBudgetMicros < 1 || *in.RunBudgetMicros > maxBudgetMicros) {
		return in, invalid("the run budget must be 1..%d microdollars", maxBudgetMicros)
	}
	if in.RunTimeLimitMinutes < 10 || in.RunTimeLimitMinutes > 10080 {
		return in, invalid("the run time limit must be 10..10080 minutes")
	}
	if in.MaxParallelRuns < 1 || in.MaxParallelRuns > 20 {
		return in, invalid("parallel runs must be 1..20")
	}
	if in.AutoLabel != nil {
		label, err := cleanLine("the label", *in.AutoLabel, 100)
		if err != nil || strings.Contains(label, ",") {
			return in, invalid("the label must be one name of 1..100 characters without commas")
		}
		in.AutoLabel = &label
	}
	seen := map[uuid.UUID]bool{}
	for _, role := range in.Definition.Roles {
		if len(in.Bots[role.Key]) == 0 {
			return in, invalid("role %q needs a bot", role.Key)
		}
		for _, bot := range in.Bots[role.Key] {
			if seen[bot] {
				return in, invalid("a bot can have only one role")
			}
			seen[bot] = true
		}
	}
	if len(seen) > MaxBots {
		return in, invalid("a build line has at most %d bots", MaxBots)
	}
	if !seen[in.LeadBotID] {
		return in, invalid("the lead must be a bot of the line")
	}
	return in, nil
}

// texts returns everything that ends up in prompts or is visible to viewers.
func (in Input) texts() []string {
	out := []string{in.Name}
	if in.AutoLabel != nil {
		out = append(out, *in.AutoLabel)
	}
	for _, r := range in.Definition.Roles {
		out = append(out, r.Name)
	}
	for _, s := range in.Definition.Steps {
		out = append(out, s.Name, s.Instructions)
		for _, g := range s.Gates {
			out = append(append(out, g.Jobs...), g.Paths...)
		}
	}
	return out
}

// chatName turns the line name into a channel name such as feature-delivery.
func chatName(name string) string {
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) == 0 {
		return "build-line"
	}
	return strings.Join(words, "-")
}

// List returns all lines by name. The caller must have checked that the user
// belongs to the workspace.
func (s Service) List(ctx context.Context, workspaceID uuid.UUID) ([]Line, error) {
	q := db.New(s.Pool)
	rows, err := q.ListBuildLines(ctx, pgID(workspaceID))
	if err != nil {
		return nil, fmt.Errorf("list build lines: %w", err)
	}
	bots, err := lineBots(ctx, q, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]Line, 0, len(rows))
	for _, r := range rows {
		line, err := present(r.BuildLine, r.LeadBotID, bots)
		if err != nil {
			return nil, err
		}
		out = append(out, line)
	}
	return out, nil
}

// Get returns one line of the workspace.
func (s Service) Get(ctx context.Context, workspaceID, id uuid.UUID) (Line, error) {
	q := db.New(s.Pool)
	row, err := q.GetBuildLine(ctx, db.GetBuildLineParams{WorkspaceID: pgID(workspaceID), ID: pgID(id)})
	if err != nil {
		return Line{}, notFound(err)
	}
	bots, err := lineBots(ctx, q, workspaceID)
	if err != nil {
		return Line{}, err
	}
	return present(row.BuildLine, row.LeadBotID, bots)
}

func lineBots(ctx context.Context, q *db.Queries, workspaceID uuid.UUID) (map[pgtype.UUID][]db.ListBuildLineBotsRow, error) {
	rows, err := q.ListBuildLineBots(ctx, pgID(workspaceID))
	if err != nil {
		return nil, fmt.Errorf("list bots of build lines: %w", err)
	}
	out := map[pgtype.UUID][]db.ListBuildLineBotsRow{}
	for _, b := range rows {
		out[b.LineID] = append(out[b.LineID], b)
	}
	return out, nil
}

func present(row db.BuildLine, lead pgtype.UUID, bots map[pgtype.UUID][]db.ListBuildLineBotsRow) (Line, error) {
	line := Line{BuildLine: row, LeadBotID: lead, Bots: map[string][]db.ListBuildLineBotsRow{}}
	if err := json.Unmarshal(row.Definition, &line.Definition); err != nil {
		return Line{}, fmt.Errorf("decode build line definition: %w", err)
	}
	for _, b := range bots[row.ID] {
		line.Bots[b.RoleKey] = append(line.Bots[b.RoleKey], b)
	}
	return line, nil
}

// change runs fn in one transaction. The lock makes the line limit and the
// version check hold for parallel requests.
func (s Service) change(ctx context.Context, workspaceID, userID uuid.UUID, fn func(q *db.Queries, role workspaces.Role) error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin build line change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	if err := q.LockWorkspaceBuildLines(ctx, pgID(workspaceID)); err != nil {
		return fmt.Errorf("lock build lines: %w", err)
	}
	// The role is read again because it can change after the first check.
	member, err := q.GetWorkspaceMember(ctx, db.GetWorkspaceMemberParams{WorkspaceID: pgID(workspaceID), UserID: pgID(userID)})
	if err != nil {
		return notFound(err)
	}
	if err := fn(q, workspaces.Role(member.Role)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit build line change: %w", err)
	}
	return nil
}

// Create saves a line and its group chat. The caller always joins the chat, so
// the bots can ask at least one person.
func (s Service) Create(ctx context.Context, workspaceID, userID uuid.UUID, in Input, people []uuid.UUID) (uuid.UUID, error) {
	in, err := in.normalize()
	if err != nil {
		return uuid.Nil, err
	}
	if len(people) > MaxPeople {
		return uuid.Nil, invalid("name at most %d people", MaxPeople)
	}
	var id uuid.UUID
	err = s.change(ctx, workspaceID, userID, func(q *db.Queries, role workspaces.Role) error {
		if !workspaces.Can(role, workspaces.ActionCreateBuildLine, false) {
			return ErrForbidden
		}
		count, err := q.CountBuildLines(ctx, pgID(workspaceID))
		if err != nil {
			return fmt.Errorf("count build lines: %w", err)
		}
		if count >= MaxLines {
			return ErrLimitReached
		}
		if err := s.check(ctx, q, workspaceID, userID, role, in, nil, pgtype.UUID{}); err != nil {
			return err
		}
		chat, err := createChat(ctx, q, workspaceID, userID, in, people)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(in.Definition)
		if err != nil {
			return fmt.Errorf("encode build line definition: %w", err)
		}
		row, err := q.InsertBuildLine(ctx, db.InsertBuildLineParams{
			WorkspaceID: pgID(workspaceID), ConversationID: chat, Name: in.Name, GitProvider: string(in.GitProvider), GitOrigin: in.GitOrigin,
			ProjectPath: in.ProjectPath, GitTokenSecretID: optionalID(in.GitTokenSecretID), Definition: raw, RunBudgetMicros: budget(in.RunBudgetMicros),
			RunTimeLimitMinutes: in.RunTimeLimitMinutes, MaxParallelRuns: in.MaxParallelRuns, CreatedByUserID: pgID(userID), AutoLabel: label(in.AutoLabel),
		})
		if err != nil {
			return nameTaken(err)
		}
		if err := saveBots(ctx, q, row, in); err != nil {
			return err
		}
		id = row.ID.Bytes
		return audit(ctx, q, userID, "build_line.created", row)
	})
	return id, err
}

// Update replaces the settings of a line. version is the version that the caller
// edited. New bots join the chat; removed bots stay in it, because their
// messages belong to its history.
func (s Service) Update(ctx context.Context, workspaceID, userID, id uuid.UUID, version int32, in Input) error {
	in, err := in.normalize()
	if err != nil {
		return err
	}
	return s.manage(ctx, workspaceID, userID, id, func(q *db.Queries, role workspaces.Role, current db.BuildLine) error {
		if current.Version != version {
			return ErrVersionConflict
		}
		all, err := lineBots(ctx, q, workspaceID)
		if err != nil {
			return err
		}
		known := map[uuid.UUID]bool{}
		for _, b := range all[current.ID] {
			known[b.ID.Bytes] = true
		}
		if err := s.check(ctx, q, workspaceID, userID, role, in, known, current.GitTokenSecretID); err != nil {
			return err
		}
		raw, err := json.Marshal(in.Definition)
		if err != nil {
			return fmt.Errorf("encode build line definition: %w", err)
		}
		// Group settings lock the same row, so they cannot remove a bot that this
		// change adds.
		if _, err := q.GetGroupForUpdate(ctx, db.GetGroupForUpdateParams{WorkspaceID: current.WorkspaceID, ID: current.ConversationID}); err != nil {
			return fmt.Errorf("lock build line chat: %w", err)
		}
		row, err := q.UpdateBuildLine(ctx, db.UpdateBuildLineParams{
			WorkspaceID: current.WorkspaceID, ID: current.ID, Name: in.Name, GitProvider: string(in.GitProvider), GitOrigin: in.GitOrigin,
			ProjectPath: in.ProjectPath, GitTokenSecretID: optionalID(in.GitTokenSecretID), Definition: raw, RunBudgetMicros: budget(in.RunBudgetMicros),
			RunTimeLimitMinutes: in.RunTimeLimitMinutes, MaxParallelRuns: in.MaxParallelRuns, AutoLabel: label(in.AutoLabel),
		})
		if err != nil {
			return nameTaken(err)
		}
		if err := q.DeleteBuildLineBots(ctx, db.DeleteBuildLineBotsParams{WorkspaceID: row.WorkspaceID, LineID: row.ID}); err != nil {
			return fmt.Errorf("replace bots of build line: %w", err)
		}
		if err := saveBots(ctx, q, row, in); err != nil {
			return err
		}
		if err := q.SetGroupLead(ctx, db.SetGroupLeadParams{WorkspaceID: row.WorkspaceID, ID: row.ConversationID, LeadBotID: pgID(in.LeadBotID)}); err != nil {
			return fmt.Errorf("set lead of build line chat: %w", err)
		}
		return audit(ctx, q, userID, "build_line.updated", row)
	})
}

// Delete removes the line. Its chat and its bots stay.
func (s Service) Delete(ctx context.Context, workspaceID, userID, id uuid.UUID) error {
	return s.manage(ctx, workspaceID, userID, id, func(q *db.Queries, _ workspaces.Role, current db.BuildLine) error {
		active, err := q.CountActiveBuildRunsOfLine(ctx, db.CountActiveBuildRunsOfLineParams{WorkspaceID: current.WorkspaceID, LineID: current.ID})
		if err != nil {
			return fmt.Errorf("count runs of build line: %w", err)
		}
		if active > 0 {
			return ErrBusy
		}
		if err := q.DeleteBuildLine(ctx, db.DeleteBuildLineParams{WorkspaceID: current.WorkspaceID, ID: current.ID}); err != nil {
			return fmt.Errorf("delete build line: %w", err)
		}
		return audit(ctx, q, userID, "build_line.deleted", current)
	})
}

func (s Service) manage(ctx context.Context, workspaceID, userID, id uuid.UUID, fn func(*db.Queries, workspaces.Role, db.BuildLine) error) error {
	return s.change(ctx, workspaceID, userID, func(q *db.Queries, role workspaces.Role) error {
		row, err := q.GetBuildLine(ctx, db.GetBuildLineParams{WorkspaceID: pgID(workspaceID), ID: pgID(id)})
		if err != nil {
			return notFound(err)
		}
		if !workspaces.Can(role, workspaces.ActionManageBuildLine, row.BuildLine.CreatedByUserID == pgID(userID)) {
			return ErrForbidden
		}
		return fn(q, role, row.BuildLine)
	})
}

// check validates everything that depends on the workspace. Bots in known are
// already part of the line, so an editor needs no rights for them. token is the
// secret the line uses now.
func (s Service) check(ctx context.Context, q *db.Queries, workspaceID, userID uuid.UUID, role workspaces.Role, in Input, known map[uuid.UUID]bool, token pgtype.UUID) error {
	if err := checkOrigin(ctx, q, workspaceID, in); err != nil {
		return err
	}
	if in.GitTokenSecretID != nil && pgID(*in.GitTokenSecretID) != token {
		// bot.Box merges with this token, so only the people who manage
		// workspace secrets may connect one.
		if !workspaces.Can(role, workspaces.ActionManageGuardrails, false) {
			return ErrForbidden
		}
		secret, err := q.GetBuildLineTokenSecret(ctx, db.GetBuildLineTokenSecretParams{WorkspaceID: pgID(workspaceID), ID: pgID(*in.GitTokenSecretID)})
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("the access token is not a secret of this workspace")
		}
		if err != nil {
			return fmt.Errorf("load access token of build line: %w", err)
		}
		host, err := githost.Repository{Provider: in.GitProvider, Origin: in.GitOrigin, Path: in.ProjectPath}.APIHost()
		if err != nil || !strings.EqualFold(secret.DomainMatch, host) || secret.AuthKind != "" {
			return invalid("the access token must be a plain secret for %s", host)
		}
	}
	for _, bots := range in.Bots {
		for _, id := range bots {
			bot, err := q.GetBotByWorkspaceAndID(ctx, db.GetBotByWorkspaceAndIDParams{WorkspaceID: pgID(workspaceID), ID: pgID(id)})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrBotNotFound
			}
			if err != nil {
				return fmt.Errorf("load bot of build line: %w", err)
			}
			// The native ACP runner cannot call the build tools, so such a bot
			// could never report a result.
			if bot.LlmProvider == botcli.AgyACPProvider {
				return invalid("%s runs over ACP and cannot report build results", bot.Name)
			}
			// Bots of a line work and spend budget without a person, so a group
			// membership is not enough.
			if !known[id] && !workspaces.Can(role, workspaces.ActionManageBot, bot.OwnerUserID == pgID(userID)) {
				return ErrForbidden
			}
		}
	}
	return memory.CheckWorkspaceZeroSecret(ctx, q, s.Ring, workspaceID, in.texts()...)
}

func createChat(ctx context.Context, q *db.Queries, workspaceID, userID uuid.UUID, in Input, people []uuid.UUID) (pgtype.UUID, error) {
	chat := pgID(uuid.New())
	if _, err := q.InsertGroup(ctx, db.InsertGroupParams{
		ID: chat, WorkspaceID: pgID(workspaceID), Name: pgtype.Text{String: chatName(in.Name), Valid: true},
		Goal:      "Turn issues of " + in.ProjectPath + " into reviewed merge requests. Ask the people in this chat when something is unclear.",
		LeadBotID: pgID(in.LeadBotID), BotTalk: true, TurnLimit: chatTurnLimit, HandoffLimit: chatHandoffs,
		AnswerPolicy: "mentioned_else_lead", AskBefore: []byte(chatAskBefore),
	}); err != nil {
		return chat, fmt.Errorf("create build line chat: %w", err)
	}
	for _, person := range append([]uuid.UUID{userID}, people...) {
		if _, err := q.GetWorkspaceMember(ctx, db.GetWorkspaceMemberParams{WorkspaceID: pgID(workspaceID), UserID: pgID(person)}); errors.Is(err, pgx.ErrNoRows) {
			return chat, invalid("a named person is not in this workspace")
		} else if err != nil {
			return chat, fmt.Errorf("load person for build line chat: %w", err)
		}
		if err := join(ctx, q, pgID(workspaceID), chat, "user", person, ""); err != nil {
			return chat, err
		}
	}
	return chat, nil
}

func join(ctx context.Context, q *db.Queries, workspaceID, chat pgtype.UUID, kind string, id uuid.UUID, role string) error {
	if err := q.UpsertGroupMember(ctx, db.UpsertGroupMemberParams{WorkspaceID: workspaceID, ConversationID: chat, MemberType: kind, MemberID: pgID(id), RoleText: role}); err != nil {
		return fmt.Errorf("add member to build line chat: %w", err)
	}
	return nil
}

func saveBots(ctx context.Context, q *db.Queries, row db.BuildLine, in Input) error {
	var position int32
	for _, role := range in.Definition.Roles {
		for _, bot := range in.Bots[role.Key] {
			if err := q.InsertBuildLineBot(ctx, db.InsertBuildLineBotParams{WorkspaceID: row.WorkspaceID, LineID: row.ID, BotID: pgID(bot), RoleKey: role.Key, Position: position}); err != nil {
				return fmt.Errorf("save bot of build line: %w", err)
			}
			if err := join(ctx, q, row.WorkspaceID, row.ConversationID, "bot", bot, role.Name); err != nil {
				return err
			}
			position++
		}
	}
	return nil
}

// audit stores IDs and the version only. Names can hold internal details.
func audit(ctx context.Context, q *db.Queries, userID uuid.UUID, action string, row db.BuildLine) error {
	raw, err := json.Marshal(map[string]any{"version": row.Version, "conversationId": uuid.UUID(row.ConversationID.Bytes)})
	if err != nil {
		return err
	}
	if _, err := q.CreateAuditLog(ctx, db.CreateAuditLogParams{
		WorkspaceID: row.WorkspaceID, ActorUserID: pgID(userID), Action: action,
		TargetType: pgtype.Text{String: "build_line", Valid: true}, TargetID: row.ID, Metadata: raw,
	}); err != nil {
		return fmt.Errorf("write build line audit entry: %w", err)
	}
	return nil
}

func checkOrigin(ctx context.Context, q *db.Queries, workspaceID uuid.UUID, in Input) error {
	var err error
	switch {
	case in.GitProvider == githost.GitLab && in.GitOrigin == PublicGitLab, in.GitProvider == githost.GitHub:
		return nil
	case in.GitProvider == githost.GitLab:
		_, err = q.GetGitLabInstance(ctx, db.GetGitLabInstanceParams{WorkspaceID: pgID(workspaceID), Origin: in.GitOrigin})
	default:
		_, err = q.GetGiteaInstance(ctx, db.GetGiteaInstanceParams{WorkspaceID: pgID(workspaceID), Origin: in.GitOrigin})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return invalid("this Git host is not registered in the workspace")
	}
	if err != nil {
		return fmt.Errorf("load Git host of build line: %w", err)
	}
	return nil
}

func label(value *string) pgtype.Text {
	if value == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *value, Valid: true}
}

func optionalID(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgID(*id)
}

func budget(micros *int64) pgtype.Int8 {
	if micros == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *micros, Valid: true}
}

func nameTaken(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrNameTaken
	}
	return fmt.Errorf("save build line: %w", err)
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return fmt.Errorf("load build line data: %w", err)
}

func pgID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}
