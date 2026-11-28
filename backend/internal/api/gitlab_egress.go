// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/secrets/mitmproxy"
	"github.com/jackc/pgx/v5/pgtype"
)

type gitlabEgressAccess struct {
	assignedGitLab map[string]bool
	assignedGitea  map[string]bool
	blockedSecrets map[pgtype.UUID]bool
	publicHosts    map[string]bool
	giteaHosts     map[string]bool
}

func loadGitLabEgressAccess(ctx context.Context, q *db.Queries, ws, bot pgtype.UUID) (gitlabEgressAccess, error) {
	access := gitlabEgressAccess{
		assignedGitLab: map[string]bool{},
		assignedGitea:  map[string]bool{},
		blockedSecrets: map[pgtype.UUID]bool{},
		publicHosts:    map[string]bool{},
		giteaHosts:     map[string]bool{},
	}
	instances, err := q.ListKnownGitLabOrigins(ctx, ws)
	if err != nil {
		return access, err
	}
	for _, instance := range instances {
		_, host, _, parseErr := mitmproxy.CanonicalHTTPSOrigin(instance)
		if parseErr == nil {
			access.publicHosts[host] = true
		}
	}
	giteaKnown, err := q.ListKnownGiteaOrigins(ctx, ws)
	if err != nil {
		return access, err
	}
	for _, instance := range giteaKnown {
		_, host, _, parseErr := mitmproxy.CanonicalHTTPSOrigin(instance)
		if parseErr == nil {
			access.giteaHosts[host] = true
		}
	}
	assignments, err := q.ListBotGitLabInstances(ctx, db.ListBotGitLabInstancesParams{WorkspaceID: ws, BotID: bot})
	if err != nil {
		return access, err
	}
	for _, assignment := range assignments {
		access.assignedGitLab[assignment.Origin] = true
	}
	giteaAssignments, err := q.ListBotGiteaInstances(ctx, db.ListBotGiteaInstancesParams{WorkspaceID: ws, BotID: bot})
	if err != nil {
		return access, err
	}
	for _, assignment := range giteaAssignments {
		access.assignedGitea[assignment.Origin] = true
	}
	blocked, err := q.ListBlockedGitLabWorkspaceSecretsForBot(ctx, db.ListBlockedGitLabWorkspaceSecretsForBotParams{WorkspaceID: ws, BotID: bot})
	if err != nil {
		return access, err
	}
	for _, id := range blocked {
		access.blockedSecrets[id] = true
	}
	giteaBlocked, err := q.ListBlockedGiteaWorkspaceSecretsForBot(ctx, db.ListBlockedGiteaWorkspaceSecretsForBotParams{WorkspaceID: ws, BotID: bot})
	if err != nil {
		return access, err
	}
	for _, id := range giteaBlocked {
		access.blockedSecrets[id] = true
	}
	return access, nil
}

func (a gitlabEgressAccess) bind(rule *mitmproxy.SecretRule) bool {
	isGitLab := mitmproxy.IsGitLabAdapter(rule.AdapterID)
	isGitea := mitmproxy.IsGiteaAdapter(rule.AdapterID)
	if !isGitLab && !isGitea {
		return true
	}
	origin := "https://" + strings.TrimSpace(rule.DomainMatch) + ":443"
	adapter, err := mitmproxy.ResolveAdapter(rule.AdapterID, origin)
	if err != nil || rule.MatchSubdomains {
		return false
	}
	if isGitLab && adapter.Host != "gitlab.com" {
		a.publicHosts[adapter.Host] = true
		if !a.assignedGitLab[adapter.CanonicalOrigin()] {
			return false
		}
	}
	if isGitea {
		a.giteaHosts[adapter.Host] = true
		if !a.assignedGitea[adapter.CanonicalOrigin()] {
			return false
		}
	}
	// Persisted template fields never override a reviewed adapter's authentication behavior.
	rule.HeaderName = adapter.HeaderName
	rule.Scheme = adapter.Scheme
	if adapter.FixedUsername != "" {
		rule.Username = adapter.FixedUsername
	}
	rule.Port = adapter.Port
	return true
}
