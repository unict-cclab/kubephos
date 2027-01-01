package api

import "net/http"

func (s *Server) getOverview(response http.ResponseWriter, request *http.Request) {
	value, err := s.store.GetOverview(request.Context(), viewerID(requestUser(request)))
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not load overview.")
		return
	}
	writeJSON(response, http.StatusOK, value)
}
