package api

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/http"
	"strings"
)

// revalidated answers 304 Not Modified, without the body, when the browser already
// holds what the handler would send. The handler always runs, so access is checked
// and the data read on every request. The page keeps the data in memory only:
// no-store leaves nothing on the disk of a shared computer.
func revalidated(next http.HandlerFunc) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		buffered := newBufferedResponse()
		next(buffered, request)
		maps.Copy(response.Header(), buffered.header)
		response.Header().Set("Cache-Control", "no-store")
		if buffered.status == http.StatusOK {
			sum := sha256.Sum256(buffered.body.Bytes())
			tag := `"` + hex.EncodeToString(sum[:16]) + `"`
			response.Header().Set("ETag", tag)
			if holdsTag(request.Header.Get("If-None-Match"), tag) {
				response.Header().Del("Content-Type")
				response.WriteHeader(http.StatusNotModified)
				return
			}
		}
		response.WriteHeader(cmp.Or(buffered.status, http.StatusOK))
		_, _ = response.Write(buffered.body.Bytes())
	}
}

// holdsTag ignores the weak mark a proxy adds when it compresses the answer.
func holdsTag(header, tag string) bool {
	for value := range strings.SplitSeq(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(value), "W/") == tag {
			return true
		}
	}
	return false
}
