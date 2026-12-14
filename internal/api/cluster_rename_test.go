package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClusterRenameRejectsInvalidNamesBeforeReadingTheCluster(t *testing.T) {
	server := &Server{}
	for _, name := range []string{"", "Upper", "trailing-", "-leading", strings.Repeat("a", 33), "with space"} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/kubernetes-clusters/cluster/rename", strings.NewReader(`{"name":"`+name+`"}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.renameKubernetesCluster(response, request)
		if response.Code != http.StatusUnprocessableEntity && response.Code != http.StatusBadRequest {
			t.Fatalf("name %q: status %d", name, response.Code)
		}
	}
}
