// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"net/http"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/jackc/pgx/v5/pgtype"
)

func gitLabInstanceOps() gitInstanceOps {
	toRecords := func(rows []db.GitlabInstance) []gitInstanceRecord {
		out := make([]gitInstanceRecord, len(rows))
		for i, r := range rows {
			out[i] = gitInstanceRecord{Name: r.Name, Origin: r.Origin}
		}
		return out
	}
	return gitInstanceOps{
		providerLabel:        "GitLab",
		manageAction:         workspaces.ActionManageGitLabInstances,
		disallowOrigin:       "https://gitlab.com:443",
		conflictCode:         "gitlab.instance_conflict",
		notFoundCode:         "gitlab.instance_not_found",
		auditCreated:         "gitlab_instance.created",
		auditDeleted:         "gitlab_instance.deleted",
		auditBotUpdated:      "bot.gitlab_instances_updated",
		removalContinuation:  "GitLab access was removed by a workspace administrator or bot owner. Continue without this credential.",
		fallbackAdapterLabel: "GitLab Web Sign-In",
		lockWorkspace: func(ctx context.Context, q *db.Queries, ws pgtype.UUID) (pgtype.UUID, error) {
			return q.LockGitLabWorkspace(ctx, ws)
		},
		listInstances: func(ctx context.Context, q *db.Queries, ws pgtype.UUID) ([]gitInstanceRecord, error) {
			rows, err := q.ListGitLabInstances(ctx, ws)
			return toRecords(rows), err
		},
		getInstance: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) (gitInstanceRecord, error) {
			r, err := q.GetGitLabInstance(ctx, db.GetGitLabInstanceParams{WorkspaceID: ws, Origin: origin})
			return gitInstanceRecord{Name: r.Name, Origin: r.Origin}, err
		},
		createInstance: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin, name string) (gitInstanceRecord, error) {
			r, err := q.CreateGitLabInstance(ctx, db.CreateGitLabInstanceParams{WorkspaceID: ws, Origin: origin, Name: name})
			return gitInstanceRecord{Name: r.Name, Origin: r.Origin}, err
		},
		deleteInstance: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) (int64, error) {
			return q.DeleteGitLabInstance(ctx, db.DeleteGitLabInstanceParams{WorkspaceID: ws, Origin: origin})
		},
		listAssignedBots: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) ([]pgtype.UUID, error) {
			return q.ListGitLabAssignedBots(ctx, db.ListGitLabAssignedBotsParams{WorkspaceID: ws, Origin: origin})
		},
		deleteInstanceBotCreds: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, host string) error {
			return q.DeleteInstanceBotGitLabCredentials(ctx, db.DeleteInstanceBotGitLabCredentialsParams{WorkspaceID: ws, DomainMatch: host})
		},
		deleteInstanceWorkspaceCreds: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, host string) error {
			return q.DeleteInstanceWorkspaceGitLabCredentials(ctx, db.DeleteInstanceWorkspaceGitLabCredentialsParams{WorkspaceID: ws, DomainMatch: host})
		},
		revokeInstanceLeases: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, host string) error {
			return q.RevokeInstanceGitLabLeases(ctx, db.RevokeInstanceGitLabLeasesParams{WorkspaceID: ws, DomainMatch: host})
		},
		revokeInstanceSessions: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) ([]pgtype.UUID, error) {
			return q.RevokeGitLabInstanceSessions(ctx, db.RevokeGitLabInstanceSessionsParams{WorkspaceID: ws, Origin: origin})
		},
		cancelInstanceRequests: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) ([]db.SecretRequest, error) {
			return q.CancelGitLabInstanceRequests(ctx, db.CancelGitLabInstanceRequestsParams{WorkspaceID: ws, TargetOrigin: origin})
		},
		listBotInstances: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID) ([]gitInstanceRecord, error) {
			rows, err := q.ListBotGitLabInstances(ctx, db.ListBotGitLabInstancesParams{WorkspaceID: ws, BotID: bot})
			return toRecords(rows), err
		},
		assignBotInstance: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, origin string) error {
			return q.AssignBotGitLabInstance(ctx, db.AssignBotGitLabInstanceParams{WorkspaceID: ws, BotID: bot, Origin: origin})
		},
		removeBotInstance: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, origin string) error {
			return q.RemoveBotGitLabInstance(ctx, db.RemoveBotGitLabInstanceParams{WorkspaceID: ws, BotID: bot, Origin: origin})
		},
		blockWorkspaceSecretsForBot: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, host string) error {
			return q.BlockGitLabWorkspaceSecretsForBot(ctx, db.BlockGitLabWorkspaceSecretsForBotParams{WorkspaceID: ws, BotID: bot, DomainMatch: host})
		},
		deleteBotCreds: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, host string) error {
			return q.DeleteBotGitLabCredentials(ctx, db.DeleteBotGitLabCredentialsParams{WorkspaceID: ws, BotID: bot, DomainMatch: host})
		},
		revokeBotLeases: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, host string) error {
			return q.RevokeBotGitLabLeases(ctx, db.RevokeBotGitLabLeasesParams{WorkspaceID: ws, BotID: bot, DomainMatch: host})
		},
		revokeBotSessions: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, origin string) ([]pgtype.UUID, error) {
			return q.RevokeBotGitLabInstanceSessions(ctx, db.RevokeBotGitLabInstanceSessionsParams{WorkspaceID: ws, BotID: bot, Origin: origin})
		},
		cancelBotRequests: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, origin string) ([]db.SecretRequest, error) {
			return q.CancelBotGitLabInstanceRequests(ctx, db.CancelBotGitLabInstanceRequestsParams{WorkspaceID: ws, BotID: bot, TargetOrigin: origin})
		},
	}
}

func encodeGitLabInstanceList(rows []gitInstanceRecord) any {
	out := apigen.GitLabInstanceList{Instances: make([]apigen.GitLabInstance, 0, len(rows))}
	for _, row := range rows {
		out.Instances = append(out.Instances, apigen.GitLabInstance{Name: row.Name, Origin: row.Origin})
	}
	return out
}

func (s *server) handleListGitLabInstances(w http.ResponseWriter, r *http.Request) {
	s.handleListGitInstances(w, r, gitLabInstanceOps(), encodeGitLabInstanceList)
}

func (s *server) handleCreateGitLabInstance(w http.ResponseWriter, r *http.Request) {
	s.handleCreateGitInstance(w, r, gitLabInstanceOps(), func(r *http.Request) (string, string, bool) {
		var in apigen.GitLabInstance
		if !decodeJSON(w, r, s.logger, &in) {
			return "", "", false
		}
		return in.Name, in.Origin, true
	}, func(row gitInstanceRecord) any {
		return apigen.GitLabInstance{Name: row.Name, Origin: row.Origin}
	})
}

func (s *server) handleDeleteGitLabInstance(w http.ResponseWriter, r *http.Request) {
	s.handleDeleteGitInstance(w, r, gitLabInstanceOps(), func(r *http.Request) (string, bool) {
		var in apigen.GitLabInstanceOrigin
		if !decodeJSON(w, r, s.logger, &in) {
			return "", false
		}
		return in.Origin, true
	})
}
