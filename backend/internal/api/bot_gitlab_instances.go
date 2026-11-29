// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"net/http"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
)

func (s *server) handleListBotGitLabInstances(w http.ResponseWriter, r *http.Request) {
	s.handleListBotGitInstances(w, r, gitLabInstanceOps(), encodeGitLabInstanceList)
}

func (s *server) handleSetBotGitLabInstances(w http.ResponseWriter, r *http.Request) {
	s.handleSetBotGitInstances(w, r, gitLabInstanceOps(), func(r *http.Request) ([]string, bool) {
		var in apigen.BotGitLabInstances
		if !decodeJSON(w, r, s.logger, &in) {
			return nil, false
		}
		return in.Origins, true
	}, encodeGitLabInstanceList)
}
