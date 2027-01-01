package api

import (
	"bytes"
	"compress/gzip"
	"errors"

	"log/slog"
	"mime"
	"net/http"

	"path/filepath"

	"strconv"
	"strings"

	"kubephos.dev/kubephos/internal/domain"

	"kubephos.dev/kubephos/internal/storage"
)

func (s *Server) listAvailableArtifacts(response http.ResponseWriter, request *http.Request) {
	limit := 200
	if raw := request.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err == nil && parsed >= 1 && parsed <= 500 {
			limit = parsed
		}
	}
	user := requestUser(request)
	ownerID := user.ID
	if user.Role == "admin" {
		ownerID = ""
	}
	items, err := s.store.ListAvailableArtifactsVisibleToUser(request.Context(), ownerID, limit)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not list verified artifacts.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

// Use the download authorization policy for direct metadata lookups as well.
func (s *Server) browserArtifact(response http.ResponseWriter, request *http.Request) (domain.Artifact, bool) {
	artifact, err := s.store.GetArtifact(request.Context(), request.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(response, http.StatusNotFound, "not_found", "Artifact not found.")
		return domain.Artifact{}, false
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read artifact metadata.")
		return domain.Artifact{}, false
	}
	if !s.comparisonRetainedArtifact(request, artifact.ID) && !s.authorizeOperation(response, request, artifact.OperationID) {
		return domain.Artifact{}, false
	}
	if artifact.Sensitive {
		writeError(response, http.StatusForbidden, "sensitive_artifact", "Sensitive artifacts cannot be downloaded from the browser.")
		return domain.Artifact{}, false
	}
	return artifact, true
}

func (s *Server) getArtifact(response http.ResponseWriter, request *http.Request) {
	artifact, ok := s.browserArtifact(response, request)
	if !ok {
		return
	}
	writeJSON(response, http.StatusOK, artifact)
}

func (s *Server) downloadArtifact(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	artifact, ok := s.browserArtifact(response, request)
	if !ok {
		return
	}
	// Dataset IDs and verified digests are immutable. Revalidate cached browser
	// copies only after the current user's access has been checked above.
	etag := ""
	if artifact.Type == "TimeSeriesDataset" && artifact.Digest != "" && !artifact.VerifiedAt.IsZero() {
		etag = "W/" + strconv.Quote(artifact.Digest)
	}
	cacheHeaders := func() {
		response.Header().Set("Cache-Control", "private, no-cache")
		response.Header().Set("ETag", etag)
		response.Header().Add("Vary", "Cookie")
		response.Header().Add("Vary", "Accept-Encoding")
	}
	if etag != "" && datasetETagMatches(request.Header.Get("If-None-Match"), etag) {
		cacheHeaders()
		response.WriteHeader(http.StatusNotModified)
		return
	}
	value, err := s.readArtifactPayload(request.Context(), artifact)
	if err != nil {
		writeError(response, http.StatusBadGateway, "storage_error", "Artifact integrity verification failed.")
		return
	}
	if etag != "" {
		cacheHeaders()
	}
	response.Header().Set("Content-Type", artifact.MediaType)
	response.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": artifactFilename(artifact)}))
	response.Header().Set("X-Content-Type-Options", "nosniff")
	writeArtifactBody(response, request, artifact, value)
}

// A weak validator covers both identity and gzip representations of a dataset.
func datasetETagMatches(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == strings.TrimPrefix(etag, "W/") {
			return true
		}
	}
	return false
}

// comparisonRetainedArtifact lets a comparison owner read results frozen by
// their snapshot after the source experiment was deleted.
func (s *Server) comparisonRetainedArtifact(request *http.Request, artifactID string) bool {
	user := requestUser(request)
	if user.ID == "" {
		return false
	}
	retained, err := s.store.ComparisonArtifactRetained(request.Context(), user.ID, artifactID)
	return err == nil && retained
}

func writeArtifactBody(response http.ResponseWriter, request *http.Request, artifact domain.Artifact, value []byte) {
	if artifact.Type == "TimeSeriesDataset" {
		response.Header().Add("Vary", "Accept-Encoding")
		if acceptsGzip(request.Header.Get("Accept-Encoding")) && len(value) > 1024 {
			var compressed bytes.Buffer
			writer, _ := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
			_, _ = writer.Write(value)
			if err := writer.Close(); err == nil {
				value = compressed.Bytes()
				response.Header().Set("Content-Encoding", "gzip")
			}
		}
	}
	if _, err := response.Write(value); err != nil {
		slog.Error("stream artifact", "artifact", artifact.ID, "error", err)
	}
}

func artifactFilename(artifact domain.Artifact) string {
	name := strings.TrimSpace(artifact.Name)
	if filepath.Ext(name) != "" {
		return name
	}
	mediaType := strings.TrimSpace(strings.SplitN(artifact.MediaType, ";", 2)[0])
	extensions, _ := mime.ExtensionsByType(mediaType)
	if len(extensions) > 0 {
		return name + extensions[0]
	}
	return name
}

func acceptsGzip(value string) bool {
	for _, entry := range strings.Split(value, ",") {
		parts := strings.Split(entry, ";")
		if !strings.EqualFold(strings.TrimSpace(parts[0]), "gzip") {
			continue
		}
		allowed := true
		for _, parameter := range parts[1:] {
			pair := strings.SplitN(strings.TrimSpace(parameter), "=", 2)
			if len(pair) == 2 && strings.EqualFold(pair[0], "q") {
				quality, err := strconv.ParseFloat(strings.TrimSpace(pair[1]), 64)
				if err != nil || quality <= 0 || quality > 1 {
					allowed = false
				}
			}
		}
		return allowed
	}
	return false
}
