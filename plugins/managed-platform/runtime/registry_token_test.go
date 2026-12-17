package managedplatform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChartFetchAnswersTheRegistryChallengeWithAnAnonymousToken(t *testing.T) {
	chart := []byte("chart")
	sum := sha256.Sum256(chart)
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.URL.Path == "/token":
			if request.URL.Query().Get("scope") != "repository:istio/release/charts/istiod:pull" || request.URL.Query().Get("service") != "registry" {
				http.Error(writer, "bad scope", http.StatusBadRequest)
				return
			}
			_, _ = writer.Write([]byte(`{"token":"anonymous"}`))
		case request.Header.Get("Authorization") == "Bearer anonymous":
			_, _ = writer.Write(chart)
		default:
			writer.Header().Set("WWW-Authenticate", `Bearer realm="`+server.URL+`/token",service="registry",scope="repository:istio/release/charts/istiod:pull"`)
			writer.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	fetcher := httpChartFetcher{client: server.Client()}
	value, err := fetcher.Fetch(context.Background(), chartSpec{ID: "istiod", URL: server.URL + "/v2/istio/release/charts/istiod/blobs/sha256:" + hex.EncodeToString(sum[:]), Digest: hex.EncodeToString(sum[:])})
	if err != nil || string(value) != "chart" {
		t.Fatalf("fetch = %q, %v", value, err)
	}
}

func TestRegistryTokenComesOnlyFromTheRegistryHostOverHTTPS(t *testing.T) {
	for _, challenge := range []string{
		`Bearer realm="https://elsewhere.example/token",service="registry"`,
		`Bearer realm="http://registry.example/token",service="registry"`,
		`Basic realm="registry"`,
	} {
		_, err := anonymousRegistryToken(context.Background(), http.DefaultClient, "https://registry.example/v2/chart/blobs/sha256:00", challenge)
		if err == nil || strings.Contains(err.Error(), "dial") {
			t.Fatalf("challenge %q was followed: %v", challenge, err)
		}
	}
}
