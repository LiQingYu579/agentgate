package server

import (
	"net/http"

	"github.com/LiQingYu579/agentgate/internal/store"
)

func (s *Server) handleAttention(w http.ResponseWriter, _ *http.Request, user *store.User) {
	writeJSON(w, http.StatusOK, s.terms.Waiting(user.ID))
}
