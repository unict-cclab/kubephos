package api

import (
	"net/http"
	"regexp"
)

// avatarSeed is the seed of an avatar the frontend draws: 16 hexadecimal digits. An empty
// seed brings back the initial of the username.
var avatarSeed = regexp.MustCompile(`^(?:[0-9a-f]{16})?$`)

// updateAvatar keeps the avatar the signed-in person picked, and answers with it.
func (s *Server) updateAvatar(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Avatar string `json:"avatar"`
	}
	if decodeJSON(r, &input) != nil || !avatarSeed.MatchString(input.Avatar) {
		writeError(w, 400, "invalid_request", "The avatar is invalid.")
		return
	}
	if err := s.store.SetUserAvatar(r.Context(), requestUser(r).ID, input.Avatar); err != nil {
		writeError(w, 500, "database_error", "Could not save the avatar.")
		return
	}
	writeJSON(w, 200, map[string]string{"avatar": input.Avatar})
}
