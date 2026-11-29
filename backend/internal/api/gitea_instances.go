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

func giteaInstanceOps() gitInstanceOps {
	toRecords := func(rows []db.GiteaInstance) []gitInstanceRecord {
		out := make([]gitInstanceRecord, len(rows))
		for i, r := range rows {
			out[i] = gitInstanceRecord{Name: r.Name, Origin: r.Origin}
		}
		return out
	}
	return gitInstanceOps{
		providerLabel:        "Gitea",
		manageAction:         workspaces.ActionManageGiteaInstances,
		conflictCode:         "gitea.instance_conflict",
		notFoundCode:         "gitea.instance_not_found",
		auditCreated:         "gitea_instance.created",
		auditDeleted:         "gitea_instance.deleted",
		auditBotUpdated:      "bot.gitea_instances_updated",
		removalContinuation:  "Gitea access was removed by a workspace administrator or bot owner. Continue without this credential.",
		fallbackAdapterLabel: "Gitea Web Sign-In",
		lockWorkspace: func(ctx context.Context, q *db.Queries, ws pgtype.UUID) (pgtype.UUID, error) {
			return q.LockGiteaWorkspace(ctx, ws)
		},
		listInstances: func(ctx context.Context, q *db.Queries, ws pgtype.UUID) ([]gitInstanceRecord, error) {
			rows, err := q.ListGiteaInstances(ctx, ws)
			return toRecords(rows), err
		},
		getInstance: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) (gitInstanceRecord, error) {
			r, err := q.GetGiteaInstance(ctx, db.GetGiteaInstanceParams{WorkspaceID: ws, Origin: origin})
			return gitInstanceRecord{Name: r.Name, Origin: r.Origin}, err
		},
		createInstance: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin, name string) (gitInstanceRecord, error) {
			r, err := q.CreateGiteaInstance(ctx, db.CreateGiteaInstanceParams{WorkspaceID: ws, Origin: origin, Name: name})
			return gitInstanceRecord{Name: r.Name, Origin: r.Origin}, err
		},
		deleteInstance: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) (int64, error) {
			return q.DeleteGiteaInstance(ctx, db.DeleteGiteaInstanceParams{WorkspaceID: ws, Origin: origin})
		},
		listAssignedBots: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) ([]pgtype.UUID, error) {
			return q.ListGiteaAssignedBots(ctx, db.ListGiteaAssignedBotsParams{WorkspaceID: ws, Origin: origin})
		},
		deleteInstanceBotCreds: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, host string) error {
			return q.DeleteInstanceBotGiteaCredentials(ctx, db.DeleteInstanceBotGiteaCredentialsParams{WorkspaceID: ws, DomainMatch: host})
		},
		deleteInstanceWorkspaceCreds: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, host string) error {
			return q.DeleteInstanceWorkspaceGiteaCredentials(ctx, db.DeleteInstanceWorkspaceGiteaCredentialsParams{WorkspaceID: ws, DomainMatch: host})
		},
		revokeInstanceLeases: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, host string) error {
			return q.RevokeInstanceGiteaLeases(ctx, db.RevokeInstanceGiteaLeasesParams{WorkspaceID: ws, DomainMatch: host})
		},
		revokeInstanceSessions: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) ([]pgtype.UUID, error) {
			return q.RevokeGiteaInstanceSessions(ctx, db.RevokeGiteaInstanceSessionsParams{WorkspaceID: ws, Origin: origin})
		},
		cancelInstanceRequests: func(ctx context.Context, q *db.Queries, ws pgtype.UUID, origin string) ([]db.SecretRequest, error) {
			return q.CancelGiteaInstanceRequests(ctx, db.CancelGiteaInstanceRequestsParams{WorkspaceID: ws, TargetOrigin: origin})
		},
		listBotInstances: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID) ([]gitInstanceRecord, error) {
			rows, err := q.ListBotGiteaInstances(ctx, db.ListBotGiteaInstancesParams{WorkspaceID: ws, BotID: bot})
			return toRecords(rows), err
		},
		assignBotInstance: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, origin string) error {
			return q.AssignBotGiteaInstance(ctx, db.AssignBotGiteaInstanceParams{WorkspaceID: ws, BotID: bot, Origin: origin})
		},
		removeBotInstance: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, origin string) error {
			return q.RemoveBotGiteaInstance(ctx, db.RemoveBotGiteaInstanceParams{WorkspaceID: ws, BotID: bot, Origin: origin})
		},
		revokeBotWorkspaceCreds: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, host string) error {
			return q.DeleteBotGiteaWorkspaceCredentials(ctx, db.DeleteBotGiteaWorkspaceCredentialsParams{WorkspaceID: ws, GiteaBotID: bot, DomainMatch: host})
		},
		deleteBotCreds: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, host string) error {
			return q.DeleteBotGiteaCredentials(ctx, db.DeleteBotGiteaCredentialsParams{WorkspaceID: ws, BotID: bot, DomainMatch: host})
		},
		revokeBotLeases: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, host string) error {
			return q.RevokeBotGiteaLeases(ctx, db.RevokeBotGiteaLeasesParams{WorkspaceID: ws, BotID: bot, DomainMatch: host})
		},
		revokeBotSessions: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, origin string) ([]pgtype.UUID, error) {
			return q.RevokeBotGiteaInstanceSessions(ctx, db.RevokeBotGiteaInstanceSessionsParams{WorkspaceID: ws, BotID: bot, Origin: origin})
		},
		cancelBotRequests: func(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID, origin string) ([]db.SecretRequest, error) {
			return q.CancelBotGiteaInstanceRequests(ctx, db.CancelBotGiteaInstanceRequestsParams{WorkspaceID: ws, BotID: bot, TargetOrigin: origin})
		},
	}
}

func encodeGiteaInstanceList(rows []gitInstanceRecord) any {
	out := apigen.GiteaInstanceList{Instances: make([]apigen.GiteaInstance, 0, len(rows))}
	for _, row := range rows {
		out.Instances = append(out.Instances, apigen.GiteaInstance{Name: row.Name, Origin: row.Origin})
	}
	return out
}

func (s *server) handleListGiteaInstances(w http.ResponseWriter, r *http.Request) {
	s.handleListGitInstances(w, r, giteaInstanceOps(), encodeGiteaInstanceList)
}

func (s *server) handleCreateGiteaInstance(w http.ResponseWriter, r *http.Request) {
	s.handleCreateGitInstance(w, r, giteaInstanceOps(), func(r *http.Request) (string, string, bool) {
		var in apigen.GiteaInstance
		if !decodeJSON(w, r, s.logger, &in) {
			return "", "", false
		}
		return in.Name, in.Origin, true
	}, func(row gitInstanceRecord) any {
		return apigen.GiteaInstance{Name: row.Name, Origin: row.Origin}
	})
}

func (s *server) handleDeleteGiteaInstance(w http.ResponseWriter, r *http.Request) {
	s.handleDeleteGitInstance(w, r, giteaInstanceOps(), func(r *http.Request) (string, bool) {
		var in apigen.GiteaInstanceOrigin
		if !decodeJSON(w, r, s.logger, &in) {
			return "", false
		}
		return in.Origin, true
	})
}
