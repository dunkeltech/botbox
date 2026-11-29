// SPDX-License-Identifier: AGPL-3.0-only

package authbroker

import (
	"context"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/gitlabaccess"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// GitLabPolicy authorizes custom origins at session creation and before every operation.
// A nonzero sessionID also requires a live durable session, preventing resurrection.
type GitLabPolicy func(ctx context.Context, workspaceID, botID, sessionID uuid.UUID, origin string) error

// ValidateGitLabAccess requires both a workspace registration and the bot egress policy.
func ValidateGitLabAccess(ctx context.Context, q *db.Queries, workspaceID, botID, sessionID uuid.UUID, origin string) error {
	return validateInstanceAccess(ctx, q, workspaceID, botID, sessionID, origin, "gitlab_web", gitlabaccess.Check)
}

// ValidateGiteaAccess requires a workspace Gitea registration, bot assignment, and bot egress policy.
func ValidateGiteaAccess(ctx context.Context, q *db.Queries, workspaceID, botID, sessionID uuid.UUID, origin string) error {
	return validateInstanceAccess(ctx, q, workspaceID, botID, sessionID, origin, "gitea_web", gitlabaccess.CheckGitea)
}

func validateInstanceAccess(
	ctx context.Context,
	q *db.Queries,
	workspaceID, botID, sessionID uuid.UUID,
	origin, adapterID string,
	checkFn func(context.Context, *db.Queries, uuid.UUID, uuid.UUID, string) error,
) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ws := pgtype.UUID{Bytes: workspaceID, Valid: true}
	bot := pgtype.UUID{Bytes: botID, Valid: true}
	if checkFn(ctx, q, workspaceID, botID, origin) != nil {
		return ErrNavigationForbidden
	}
	if sessionID != uuid.Nil {
		row, err := q.GetBrokerSession(ctx, db.GetBrokerSessionParams{WorkspaceID: ws, ID: pgtype.UUID{Bytes: sessionID, Valid: true}})
		if err != nil || row.BotID != bot || row.Origin != origin || row.AdapterID != adapterID || row.RevokedAt.Valid || row.Status == StatusRevoked {
			return ErrNavigationForbidden
		}
	}
	return nil
}

// SetGitLabPolicy enables custom GitLab origins with a mandatory live authorization check.
// Configure once before serving requests. Without a policy custom origins fail closed.
func (s *Service) SetGitLabPolicy(policy GitLabPolicy) { s.gitlabPolicy = policy }

// SetGiteaPolicy enables Gitea origins with a mandatory live authorization check.
// Configure once before serving requests. Without a policy Gitea origins fail closed.
func (s *Service) SetGiteaPolicy(policy GitLabPolicy) { s.giteaPolicy = policy }

func isCustomGitLab(a LoginAdapter) bool {
	return a.ID == "gitlab_web" && a.Origin != reviewedLoginAdapters["gitlab_web"].Origin
}

func isCustomGitea(a LoginAdapter) bool {
	return a.ID == "gitea_web"
}
