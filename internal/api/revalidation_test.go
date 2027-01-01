package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRevalidatedSendsAListOnlyWhenItChanged(t *testing.T) {
	items := []string{"one"}
	handler := revalidated(func(response http.ResponseWriter, _ *http.Request) {
		writeJSON(response, http.StatusOK, map[string]any{"items": items})
	})
	get := func(tag string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/operations", nil)
		if tag != "" {
			request.Header.Set("If-None-Match", tag)
		}
		response := httptest.NewRecorder()
		handler(response, request)
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("the list may be stored on disk")
		}
		return response
	}

	first := get("")
	tag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || tag == "" || first.Body.Len() == 0 {
		t.Fatalf("first answer: %d, tag %q, %d bytes", first.Code, tag, first.Body.Len())
	}
	for _, header := range []string{tag, "W/" + tag, `"other", ` + tag} {
		if same := get(header); same.Code != http.StatusNotModified || same.Body.Len() != 0 || same.Header().Get("ETag") != tag {
			t.Fatalf("unchanged list with %q: %d, %d bytes", header, same.Code, same.Body.Len())
		}
	}
	items = append(items, "two")
	if changed := get(tag); changed.Code != http.StatusOK || changed.Header().Get("ETag") == tag || changed.Body.Len() == 0 {
		t.Fatalf("changed list: %d, %d bytes", changed.Code, changed.Body.Len())
	}
}

func TestRevalidatedNeverHidesAnError(t *testing.T) {
	handler := revalidated(func(response http.ResponseWriter, _ *http.Request) {
		writeError(response, http.StatusForbidden, "forbidden", "Administrators only.")
	})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	request.Header.Set("If-None-Match", "*")
	response := httptest.NewRecorder()
	handler(response, request)
	if response.Code != http.StatusForbidden || response.Header().Get("ETag") != "" || response.Body.Len() == 0 {
		t.Fatalf("got %d, tag %q, %d bytes", response.Code, response.Header().Get("ETag"), response.Body.Len())
	}
}
