// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"net/http"

	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
)

func (s *server) handleListBotGiteaInstances(w http.ResponseWriter, r *http.Request) {
	s.handleListBotGitInstances(w, r, giteaInstanceOps(), encodeGiteaInstanceList)
}

func (s *server) handleSetBotGiteaInstances(w http.ResponseWriter, r *http.Request) {
	s.handleSetBotGitInstances(w, r, giteaInstanceOps(), func(r *http.Request) ([]string, bool) {
		var in apigen.BotGiteaInstances
		if !decodeJSON(w, r, s.logger, &in) {
			return nil, false
		}
		return in.Origins, true
	}, encodeGiteaInstanceList)
}
