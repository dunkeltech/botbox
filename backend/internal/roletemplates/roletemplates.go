// SPDX-License-Identifier: AGPL-3.0-only

// Package roletemplates implements reusable role texts of a workspace
// (ADR-0069). A bot with a template stores the complete role in its description,
// so every change of a template rewrites the bots that use it in the same
// transaction.
package roletemplates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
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
	// MaxNameChars limits the name of a template.
	MaxNameChars = 80
	// MaxRoleChars limits the complete role of a bot: template plus addition.
	MaxRoleChars = 4000
	// MaxTemplates caps the templates of one workspace.
	MaxTemplates = 100
	// MaxAssignBots caps the bots of one assignment request.
	MaxAssignBots = 200

	separator       = "\n\n"
	uniqueViolation = "23505"
)

var (
	// ErrValidation rejects missing or oversized input.
	ErrValidation = errors.New("invalid role template")
	// ErrNotFound covers missing templates and templates of other workspaces.
	ErrNotFound = errors.New("role template not found")
	// ErrBotNotFound covers missing bots and bots of other workspaces.
	ErrBotNotFound = errors.New("bot not found")
	// ErrForbidden means the role of the caller does not allow the change.
	ErrForbidden = errors.New("insufficient permissions for this role template or bot")
	// ErrNameTaken rejects a second template with the same name.
	ErrNameTaken = errors.New("a role template with this name already exists")
	// ErrVersionConflict means the template changed after the caller read it.
	ErrVersionConflict = errors.New("the role template has changed; read it again")
	// ErrLimitReached rejects templates beyond MaxTemplates.
	ErrLimitReached = errors.New("workspace role template limit reached")
	// ErrRoleTooLong means a template plus the addition of a bot is too long.
	ErrRoleTooLong = errors.New("the template and the addition of a bot together exceed 4000 characters")
)

// Service changes the role templates of a workspace.
type Service struct {
	Pool *pgxpool.Pool
	Ring *secrets.KeyRing
}

// Compose returns the complete role text of a bot.
func Compose(template, addition string) string {
	if addition = strings.TrimSpace(addition); addition == "" {
		return template
	}
	return template + separator + addition
}

func compose(template, addition string) (string, error) {
	role := Compose(template, addition)
	if utf8.RuneCountInString(role) > MaxRoleChars {
		return "", ErrRoleTooLong
	}
	return role, nil
}

// Lock serializes role changes of a workspace until the transaction ends. Take
// it before any bot row lock: template changes lock the bots after it, and the
// reverse order could deadlock.
func Lock(ctx context.Context, q *db.Queries, workspaceID uuid.UUID) error {
	if err := q.LockWorkspaceRoleTemplates(ctx, pgID(workspaceID)); err != nil {
		return fmt.Errorf("lock role templates: %w", err)
	}
	return nil
}

// Resolve returns the complete role for a bot that uses the template. The caller
// must hold Lock, so the template cannot change before the bot is saved.
func Resolve(ctx context.Context, q *db.Queries, ring *secrets.KeyRing, workspaceID, templateID uuid.UUID, addition string) (string, error) {
	t, err := q.GetRoleTemplate(ctx, db.GetRoleTemplateParams{WorkspaceID: pgID(workspaceID), ID: pgID(templateID)})
	if err != nil {
		return "", notFound(err, ErrNotFound)
	}
	if strings.ContainsRune(addition, 0) {
		return "", fmt.Errorf("%w: the addition contains a NUL character", ErrValidation)
	}
	if err := memory.CheckWorkspaceZeroSecret(ctx, q, ring, workspaceID, addition); err != nil {
		return "", err
	}
	return compose(t.Content, addition)
}

// Template is a role template with its last editor and the bots that use it.
type Template struct {
	db.RoleTemplate
	UpdatedByName string
	Bots          []db.ListRoleTemplateBotsRow
}

// List returns all templates by name. The caller must have checked that the user
// belongs to the workspace.
func (s Service) List(ctx context.Context, workspaceID uuid.UUID) ([]Template, error) {
	q := db.New(s.Pool)
	rows, err := q.ListRoleTemplates(ctx, pgID(workspaceID))
	if err != nil {
		return nil, fmt.Errorf("list role templates: %w", err)
	}
	bots, err := q.ListRoleTemplateBots(ctx, pgID(workspaceID))
	if err != nil {
		return nil, fmt.Errorf("list bots of role templates: %w", err)
	}
	byTemplate := make(map[pgtype.UUID][]db.ListRoleTemplateBotsRow)
	for _, b := range bots {
		byTemplate[b.RoleTemplateID] = append(byTemplate[b.RoleTemplateID], b)
	}
	out := make([]Template, 0, len(rows))
	for _, r := range rows {
		out = append(out, Template{RoleTemplate: r.RoleTemplate, UpdatedByName: r.UpdatedByName, Bots: byTemplate[r.RoleTemplate.ID]})
	}
	return out, nil
}

func normalize(name, content string) (string, string, error) {
	name, content = strings.TrimSpace(name), strings.TrimSpace(content)
	if n := utf8.RuneCountInString(name); n < 1 || n > MaxNameChars || strings.ContainsAny(name, "\r\n\x00") {
		return "", "", fmt.Errorf("%w: name must be one line of 1..%d characters", ErrValidation, MaxNameChars)
	}
	if n := utf8.RuneCountInString(content); n < 1 || n > MaxRoleChars || strings.ContainsRune(content, 0) {
		return "", "", fmt.Errorf("%w: content must be 1..%d characters", ErrValidation, MaxRoleChars)
	}
	return name, content, nil
}

// change runs fn in one transaction under Lock, so the template limit, the
// length check, and the bot texts also hold for parallel requests.
func (s Service) change(ctx context.Context, workspaceID, userID uuid.UUID, fn func(q *db.Queries, role workspaces.Role) error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin role template change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	if err := Lock(ctx, q, workspaceID); err != nil {
		return err
	}
	// The role is read again because it can change after the first check.
	member, err := q.GetWorkspaceMember(ctx, db.GetWorkspaceMemberParams{WorkspaceID: pgID(workspaceID), UserID: pgID(userID)})
	if err != nil {
		return notFound(err, ErrNotFound)
	}
	if err := fn(q, workspaces.Role(member.Role)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit role template change: %w", err)
	}
	return nil
}

func (s Service) manage(ctx context.Context, workspaceID, userID uuid.UUID, fn func(q *db.Queries) error) error {
	return s.change(ctx, workspaceID, userID, func(q *db.Queries, role workspaces.Role) error {
		if !workspaces.Can(role, workspaces.ActionManageRoleTemplates, false) {
			return ErrForbidden
		}
		return fn(q)
	})
}

// Create adds a template.
func (s Service) Create(ctx context.Context, workspaceID, userID uuid.UUID, name, content string) (db.RoleTemplate, error) {
	name, content, err := normalize(name, content)
	if err != nil {
		return db.RoleTemplate{}, err
	}
	var out db.RoleTemplate
	err = s.manage(ctx, workspaceID, userID, func(q *db.Queries) error {
		count, err := q.CountRoleTemplates(ctx, pgID(workspaceID))
		if err != nil {
			return fmt.Errorf("count role templates: %w", err)
		}
		if count >= MaxTemplates {
			return ErrLimitReached
		}
		if err := memory.CheckWorkspaceZeroSecret(ctx, q, s.Ring, workspaceID, name, content); err != nil {
			return err
		}
		out, err = q.CreateRoleTemplate(ctx, db.CreateRoleTemplateParams{WorkspaceID: pgID(workspaceID), Name: name, Content: content, UpdatedByUserID: pgID(userID)})
		if err != nil {
			return nameTaken(err)
		}
		return audit(ctx, q, userID, "role_template.created", out, map[string]any{"version": out.Version})
	})
	return out, err
}

// Update changes a template and the role of every bot that uses it. version is
// the version that the caller edited.
func (s Service) Update(ctx context.Context, workspaceID, userID, id uuid.UUID, version int32, name, content string) (db.RoleTemplate, error) {
	name, content, err := normalize(name, content)
	if err != nil {
		return db.RoleTemplate{}, err
	}
	var out db.RoleTemplate
	err = s.manage(ctx, workspaceID, userID, func(q *db.Queries) error {
		current, err := q.GetRoleTemplate(ctx, db.GetRoleTemplateParams{WorkspaceID: pgID(workspaceID), ID: pgID(id)})
		if err != nil {
			return notFound(err, ErrNotFound)
		}
		if current.Version != version {
			return ErrVersionConflict
		}
		if current.Name == name && current.Content == content {
			out = current
			return nil
		}
		if err := memory.CheckWorkspaceZeroSecret(ctx, q, s.Ring, workspaceID, name, content); err != nil {
			return err
		}
		out, err = q.UpdateRoleTemplate(ctx, db.UpdateRoleTemplateParams{WorkspaceID: current.WorkspaceID, ID: current.ID, Name: name, Content: content, UpdatedByUserID: pgID(userID)})
		if err != nil {
			return nameTaken(err)
		}
		bots, err := q.LockBotsByRoleTemplate(ctx, db.LockBotsByRoleTemplateParams{WorkspaceID: current.WorkspaceID, RoleTemplateID: current.ID})
		if err != nil {
			return fmt.Errorf("lock bots of role template: %w", err)
		}
		for _, b := range bots {
			if err := setRole(ctx, q, b, out, b.RoleAddition); err != nil {
				return err
			}
		}
		return audit(ctx, q, userID, "role_template.updated", out, map[string]any{"version": out.Version, "botIds": botIDs(bots)})
	})
	return out, err
}

// Delete removes a template. Its bots keep the text as their own role, so a
// deletion never changes how a bot works.
func (s Service) Delete(ctx context.Context, workspaceID, userID, id uuid.UUID) error {
	return s.manage(ctx, workspaceID, userID, func(q *db.Queries) error {
		t, err := q.GetRoleTemplate(ctx, db.GetRoleTemplateParams{WorkspaceID: pgID(workspaceID), ID: pgID(id)})
		if err != nil {
			return notFound(err, ErrNotFound)
		}
		detached, err := q.DetachBotsFromRoleTemplate(ctx, db.DetachBotsFromRoleTemplateParams{WorkspaceID: t.WorkspaceID, RoleTemplateID: t.ID})
		if err != nil {
			return fmt.Errorf("detach bots from role template: %w", err)
		}
		if _, err := q.DeleteRoleTemplate(ctx, db.DeleteRoleTemplateParams{WorkspaceID: t.WorkspaceID, ID: t.ID}); err != nil {
			return fmt.Errorf("delete role template: %w", err)
		}
		ids := make([]string, 0, len(detached))
		for _, b := range detached {
			ids = append(ids, uuid.UUID(b.Bytes).String())
		}
		return audit(ctx, q, userID, "role_template.deleted", t, map[string]any{"botIds": ids})
	})
}

// Assign gives the template to some bots and takes it away from others. An
// assigned bot loses its own role text but keeps an addition; an unassigned bot
// has no role. The caller must be allowed to manage every named bot, else
// nothing changes.
func (s Service) Assign(ctx context.Context, workspaceID, userID, id uuid.UUID, assign, unassign []uuid.UUID) error {
	if n := len(assign) + len(unassign); n < 1 || n > MaxAssignBots {
		return fmt.Errorf("%w: name 1..%d bots", ErrValidation, MaxAssignBots)
	}
	want := make(map[uuid.UUID]bool, len(assign)+len(unassign))
	ids := make([]pgtype.UUID, 0, len(assign)+len(unassign))
	for i, list := range [][]uuid.UUID{assign, unassign} {
		for _, bot := range list {
			if _, seen := want[bot]; seen {
				return fmt.Errorf("%w: a bot is named twice", ErrValidation)
			}
			want[bot] = i == 0
			ids = append(ids, pgID(bot))
		}
	}
	return s.change(ctx, workspaceID, userID, func(q *db.Queries, role workspaces.Role) error {
		t, err := q.GetRoleTemplate(ctx, db.GetRoleTemplateParams{WorkspaceID: pgID(workspaceID), ID: pgID(id)})
		if err != nil {
			return notFound(err, ErrNotFound)
		}
		bots, err := q.LockBotsByIDs(ctx, db.LockBotsByIDsParams{WorkspaceID: t.WorkspaceID, BotIds: ids})
		if err != nil {
			return fmt.Errorf("lock bots for role template: %w", err)
		}
		if len(bots) != len(ids) {
			return ErrBotNotFound
		}
		changed := make([]db.Bot, 0, len(bots))
		for _, b := range bots {
			if !workspaces.Can(role, workspaces.ActionManageBot, b.OwnerUserID == pgID(userID)) {
				return ErrForbidden
			}
			has := b.RoleTemplateID == t.ID
			// Someone else may have moved the bot to another template since the
			// caller opened the dialog. Removing must not touch that one.
			if has == want[uuid.UUID(b.ID.Bytes)] {
				continue
			}
			if has {
				err = q.SetBotRole(ctx, db.SetBotRoleParams{WorkspaceID: b.WorkspaceID, ID: b.ID})
			} else {
				err = setRole(ctx, q, b, t, b.RoleAddition)
			}
			if err != nil {
				return err
			}
			changed = append(changed, b)
		}
		if len(changed) == 0 {
			return nil
		}
		return audit(ctx, q, userID, "role_template.assigned", t, map[string]any{"botIds": botIDs(changed)})
	})
}

func setRole(ctx context.Context, q *db.Queries, b db.Bot, t db.RoleTemplate, addition string) error {
	role, err := compose(t.Content, addition)
	if err != nil {
		return err
	}
	if err := q.SetBotRole(ctx, db.SetBotRoleParams{
		WorkspaceID: b.WorkspaceID, ID: b.ID, Description: role, RoleTemplateID: t.ID, RoleAddition: addition,
	}); err != nil {
		return fmt.Errorf("save role of bot: %w", err)
	}
	return nil
}

// audit stores IDs only. Names and texts can hold internal details.
func audit(ctx context.Context, q *db.Queries, userID uuid.UUID, action string, t db.RoleTemplate, meta map[string]any) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if _, err := q.CreateAuditLog(ctx, db.CreateAuditLogParams{
		WorkspaceID: t.WorkspaceID, ActorUserID: pgID(userID), Action: action,
		TargetType: pgtype.Text{String: "role_template", Valid: true}, TargetID: t.ID, Metadata: raw,
	}); err != nil {
		return fmt.Errorf("write role template audit entry: %w", err)
	}
	return nil
}

func botIDs(bots []db.Bot) []string {
	ids := make([]string, 0, len(bots))
	for _, b := range bots {
		ids = append(ids, uuid.UUID(b.ID.Bytes).String())
	}
	return ids
}

func nameTaken(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrNameTaken
	}
	return fmt.Errorf("save role template: %w", err)
}

func notFound(err, missing error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return missing
	}
	return fmt.Errorf("load role template data: %w", err)
}

func pgID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}
