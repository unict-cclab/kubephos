package modelai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPinnedEndpointsTrustOnlyTheirOwnCertificate(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen3-8b"}]}`))
	}))
	defer server.Close()
	pinned := Endpoint{BaseURL: server.URL + "/v1", APIKey: "key", CertificateSHA256: CertificateFingerprint(server.Certificate().Raw)}
	models, err := Client{}.Models(context.Background(), pinned)
	if err != nil || len(models) != 1 || models[0] != "qwen3-8b" {
		t.Fatalf("pinned certificate refused: %v %v", models, err)
	}
	impostor := pinned
	impostor.CertificateSHA256 = strings.Repeat("0", 64)
	if _, err = (Client{}).Models(context.Background(), impostor); err == nil || !strings.Contains(err.Error(), "unexpected certificate") {
		t.Fatalf("a different certificate was accepted: %v", err)
	}
	wrongKey := pinned
	wrongKey.APIKey = "other"
	if _, err = (Client{}).Models(context.Background(), wrongKey); err == nil || err.Error() != "The service rejected the API key." {
		t.Fatalf("wrong key: %v", err)
	}
}
