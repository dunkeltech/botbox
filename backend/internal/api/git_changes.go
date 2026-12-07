// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/compute"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/gitdiff"
	"github.com/dunkeltech/botbox/backend/internal/workspaces"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *server) handleListBotGitRepos(w http.ResponseWriter, r *http.Request) {
	wsRow, _, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	botRow, ok := s.loadWorkspaceBot(w, r, wsRow.ID)
	if !ok {
		return
	}

	envRow, _, _, ok := s.loadOrInitEnvironment(w, r, botRow)
	if !ok {
		return
	}
	if envRow.Status != string(compute.StatusRunning) || envRow.EnvID == "" {
		writeError(w, s.logger, http.StatusConflict, "environment.not_running", "sandbox is not running")
		return
	}

	repos, err := gitdiff.DiscoverReposWithBranches(r.Context(), s.compute, compute.EnvID(envRow.EnvID))
	if err != nil {
		s.writeComputeError(w, err, "failed to inspect sandbox git repositories")
		return
	}

	out := make([]apigen.GitRepoSummary, 0, len(repos))
	for _, repo := range repos {
		out = append(out, apigen.GitRepoSummary{
			Path:           repo.Path,
			Name:           repo.Name,
			Branch:         repo.Branch,
			HeadSha:        repo.HeadSHA,
			DirtyFiles:     repo.DirtyFiles,
			UntrackedFiles: repo.UntrackedFiles,
			Branches:       nonNilStrings(repo.Branches),
		})
	}
	writeJSON(w, s.logger, http.StatusOK, apigen.GitRepoListResponse{Repos: out})
}

func (s *server) handleGetBotGitChanges(w http.ResponseWriter, r *http.Request) {
	wsRow, claims, _, ok := s.loadWorkspaceMembership(w, r, workspaces.ActionViewWorkspace)
	if !ok {
		return
	}
	botRow, ok := s.loadWorkspaceBot(w, r, wsRow.ID)
	if !ok {
		return
	}

	scope := apigen.GitChangesScope(strings.TrimSpace(r.URL.Query().Get("scope")))
	switch scope {
	case apigen.Turn, apigen.WorkingTree, apigen.Branch:
	default:
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid git changes scope")
		return
	}

	fileFilter := strings.TrimSpace(r.URL.Query().Get("file"))
	if fileFilter != "" {
		validFilter, err := gitdiff.ValidateRelativeFilePath(fileFilter)
		if err != nil {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid file filter path")
			return
		}
		fileFilter = validFilter
	}

	baseRef := strings.TrimSpace(r.URL.Query().Get("baseRef"))
	if baseRef != "" {
		if scope != apigen.Branch {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "baseRef is only valid for branch scope")
			return
		}
		validBaseRef, err := gitdiff.ValidateGitRef(baseRef)
		if err != nil {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid base branch ref")
			return
		}
		baseRef = validBaseRef
	}

	if scope == apigen.Turn {
		s.serveTurnGitSnapshot(w, r, wsRow.ID, botRow, claims.Subject, fileFilter)
		return
	}

	requestedRepo := strings.TrimSpace(r.URL.Query().Get("repo"))
	if requestedRepo != "" {
		validRepo, err := gitdiff.ValidateRepoPath(requestedRepo)
		if err != nil {
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid repository path")
			return
		}
		requestedRepo = validRepo
	}

	envRow, _, _, ok := s.loadOrInitEnvironment(w, r, botRow)
	if !ok {
		return
	}
	if envRow.Status != string(compute.StatusRunning) || envRow.EnvID == "" {
		writeError(w, s.logger, http.StatusConflict, "environment.not_running", "sandbox is not running")
		return
	}
	envID := compute.EnvID(envRow.EnvID)

	if requestedRepo == "" {
		repos, err := gitdiff.DiscoverRepos(r.Context(), s.compute, envID)
		if err != nil {
			s.writeComputeError(w, err, "failed to discover sandbox git repositories")
			return
		}
		if len(repos) == 0 {
			writeJSON(w, s.logger, http.StatusOK, apigen.GitChangesResponse{
				BotId:          fromPGUUID(botRow.ID),
				Scope:          scope,
				RepoPath:       "",
				RepoName:       "",
				Branch:         "",
				HeadSha:        "",
				FilesChanged:   0,
				Additions:      0,
				Deletions:      0,
				Files:          []apigen.GitFileSummary{},
				UntrackedFiles: []string{},
				DiffText:       "",
				Truncated:      false,
				SandboxRunning: true,
				CapturedAt:     s.now().UTC(),
			})
			return
		}
		requestedRepo = repos[0].Path
	}

	secretValues := gitdiff.LoadSecretValues(r.Context(), s.queries, s.keyRing, fromPGUUID(wsRow.ID), fromPGUUID(botRow.ID))
	var (
		res *gitdiff.ChangesResult
		err error
	)
	if scope == apigen.Branch {
		res, err = gitdiff.InspectBranchDiff(r.Context(), s.compute, envID, requestedRepo, baseRef, fileFilter, secretValues)
	} else {
		res, err = gitdiff.InspectWorkingTree(r.Context(), s.compute, envID, requestedRepo, fileFilter, secretValues)
	}
	if err != nil {
		switch {
		case errors.Is(err, gitdiff.ErrInvalidBaseRef):
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "invalid base branch ref")
		case errors.Is(err, gitdiff.ErrBaseRefNotFound):
			writeError(w, s.logger, http.StatusBadRequest, "validation_error", "base branch ref not found")
		default:
			s.writeComputeError(w, err, "failed to inspect sandbox git changes")
		}
		return
	}

	botID := fromPGUUID(botRow.ID)
	out := apigen.GitChangesResponse{
		BotId:          botID,
		Scope:          scope,
		RepoPath:       res.RepoPath,
		RepoName:       res.RepoName,
		Branch:         res.Branch,
		HeadSha:        res.HeadSHA,
		FilesChanged:   res.FilesChanged,
		Additions:      res.Additions,
		Deletions:      res.Deletions,
		Files:          toAPIGitFiles(res.Files),
		UntrackedFiles: nonNilStrings(res.UntrackedFiles),
		DiffText:       res.DiffText,
		Truncated:      res.Truncated,
		SandboxRunning: true,
		CapturedAt:     res.CapturedAt,
	}
	if res.BaseRef != "" {
		out.BaseRef = &res.BaseRef
	}
	if res.BaseSHA != "" {
		out.BaseSha = &res.BaseSHA
	}
	if scope == apigen.Branch || len(res.AvailableBaseRefs) > 0 {
		refs := nonNilStrings(res.AvailableBaseRefs)
		out.AvailableBaseRefs = &refs
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

func (s *server) serveTurnGitSnapshot(w http.ResponseWriter, r *http.Request, wsID pgtype.UUID, botRow db.Bot, callerUserID uuid.UUID, fileFilter string) {
	rawSnapID := strings.TrimSpace(r.URL.Query().Get("snapshotId"))
	snapID, err := uuid.Parse(rawSnapID)
	if err != nil {
		writeError(w, s.logger, http.StatusBadRequest, "validation_error", "snapshotId is required for turn scope")
		return
	}

	snap, err := s.queries.GetBotTurnGitSnapshot(r.Context(), db.GetBotTurnGitSnapshotParams{
		WorkspaceID: wsID,
		BotID:       botRow.ID,
		ID:          toPGUUID(snapID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, s.logger, http.StatusNotFound, "git_snapshot.not_found", "git snapshot not found")
		return
	}
	if err != nil {
		s.logger.Error("load git snapshot", "err", err)
		writeError(w, s.logger, http.StatusInternalServerError, "internal_error", "failed to load git snapshot")
		return
	}

	if !s.canReadConversation(r.Context(), wsID, snap.ConversationID, callerUserID) {
		writeError(w, s.logger, http.StatusNotFound, "git_snapshot.not_found", "git snapshot not found")
		return
	}

	var files []gitdiff.FileSummary
	if len(snap.FilesJson) > 0 {
		_ = json.Unmarshal(snap.FilesJson, &files)
	}
	var untracked []string
	if len(snap.UntrackedFiles) > 0 {
		_ = json.Unmarshal(snap.UntrackedFiles, &untracked)
	}

	diffText := snap.DiffText
	filesChanged := int(snap.FilesChanged)
	additions := int(snap.Additions)
	deletions := int(snap.Deletions)
	if fileFilter != "" {
		diffText = gitdiff.FilterDiffForFile(snap.DiffText, fileFilter)
		filtered := make([]gitdiff.FileSummary, 0, 1)
		additions, deletions = 0, 0
		for _, f := range files {
			if path.Clean(f.Path) == fileFilter {
				filtered = append(filtered, f)
				additions += f.Additions
				deletions += f.Deletions
			}
		}
		files = filtered
		filesChanged = len(files)
		filteredUntracked := make([]string, 0, 1)
		for _, u := range untracked {
			if path.Clean(u) == fileFilter {
				filteredUntracked = append(filteredUntracked, u)
			}
		}
		untracked = filteredUntracked
	}

	sandboxRunning := false
	if envRow, envErr := s.queries.GetEnvironmentByWorkspaceAndBot(r.Context(), db.GetEnvironmentByWorkspaceAndBotParams{
		WorkspaceID: wsID,
		ID:          botRow.ID,
	}); envErr == nil && envRow.Status == string(compute.StatusRunning) && envRow.EnvID != "" {
		sandboxRunning = true
	}

	snapUUID := fromPGUUID(snap.ID)
	turnUUID := fromPGUUID(snap.TurnID)
	out := apigen.GitChangesResponse{
		BotId:          fromPGUUID(botRow.ID),
		Scope:          apigen.Turn,
		SnapshotId:     &snapUUID,
		TurnId:         &turnUUID,
		RepoPath:       snap.RepoPath,
		RepoName:       snap.RepoName,
		Branch:         snap.Branch,
		HeadSha:        snap.HeadSha,
		FilesChanged:   filesChanged,
		Additions:      additions,
		Deletions:      deletions,
		Files:          toAPIGitFiles(files),
		UntrackedFiles: nonNilStrings(untracked),
		DiffText:       diffText,
		Truncated:      snap.Truncated,
		SandboxRunning: sandboxRunning,
		CapturedAt:     snap.CreatedAt.Time,
	}
	if snap.BaseSha != "" {
		base := snap.BaseSha
		out.BaseSha = &base
	}
	writeJSON(w, s.logger, http.StatusOK, out)
}

func (s *server) canReadConversation(ctx context.Context, wsID, convID pgtype.UUID, userID uuid.UUID) bool {
	kind, err := s.queries.GetConversationType(ctx, db.GetConversationTypeParams{
		WorkspaceID: wsID,
		ID:          convID,
	})
	if err != nil {
		return false
	}
	switch kind {
	case "dm":
		_, err = s.queries.GetPrivateConversation(ctx, db.GetPrivateConversationParams{
			WorkspaceID: wsID,
			ID:          convID,
			UserID:      toPGUUID(userID),
		})
		return err == nil
	case "group":
		_, err = s.queries.GetGroupForMember(ctx, db.GetGroupForMemberParams{
			WorkspaceID: wsID,
			ID:          convID,
			MemberID:    toPGUUID(userID),
		})
		return err == nil
	default:
		return false
	}
}

func toAPIChatGitChanges(card gitdiff.ChatGitChangesMetadata) *apigen.ChatMessageGitChanges {
	return &apigen.ChatMessageGitChanges{
		SnapshotId:   card.SnapshotID,
		TurnId:       card.TurnID,
		BotId:        card.BotID,
		RepoPath:     card.RepoPath,
		RepoName:     card.RepoName,
		Branch:       card.Branch,
		HeadSha:      card.HeadSHA,
		FilesChanged: card.FilesChanged,
		Additions:    card.Additions,
		Deletions:    card.Deletions,
		Files:        toAPIGitFiles(card.Files),
		Truncated:    card.Truncated,
	}
}

func toAPIGitFiles(files []gitdiff.FileSummary) []apigen.GitFileSummary {
	out := make([]apigen.GitFileSummary, 0, len(files))
	for _, f := range files {
		item := apigen.GitFileSummary{
			Path:      f.Path,
			Status:    apigen.GitFileStatus(f.Status),
			Additions: f.Additions,
			Deletions: f.Deletions,
			Binary:    f.Binary,
			Truncated: f.Truncated,
		}
		if f.OldPath != "" {
			oldPath := f.OldPath
			item.OldPath = &oldPath
		}
		out = append(out, item)
	}
	return out
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
