package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"kubephos.dev/kubephos/internal/artifacts"
	"kubephos.dev/kubephos/internal/domain"
)

func TestDatasetETagMatching(t *testing.T) {
	for _, tc := range []struct {
		header string
		match  bool
	}{
		{`W/"sha256:abc"`, true}, {`"sha256:abc"`, true}, {`"other", W/"sha256:abc"`, true}, {`*`, true}, {``, false}, {`"different"`, false},
	} {
		if got := datasetETagMatches(tc.header, `W/"sha256:abc"`); got != tc.match {
			t.Errorf("%q: got %v", tc.header, got)
		}
	}
}

func TestDatasetCacheRevalidatesAccessAndKeepsIntegrityChecks(t *testing.T) {
	payload := []byte(`{"series":[]}`)
	var reads atomic.Int32
	var corrupt atomic.Bool
	filer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if corrupt.Load() {
			_, _ = w.Write([]byte("corrupt"))
			return
		}
		_, _ = w.Write(payload)
	}))
	defer filer.Close()
	s, pool := transferServer(t, filer.URL)
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,username,role) VALUES('alice','alice','user'),('bob','bob','user')`)
	exec(`INSERT INTO operations(id,workspace_id,plugin_id,title,status,spec,plan,validation,plan_hash) VALUES('op','ws_default','test','Result','succeeded','{}','{}','{}',repeat('a',64))`)
	for _, kind := range []string{"TimeSeriesDataset", "ManifestSet"} {
		if _, err := s.store.CreateArtifact(ctx, domain.Artifact{ID: kind, OperationID: "op", Name: "result", Type: kind, Version: "v1alpha1", MediaType: "application/json", StorageKey: "/results/" + kind, Digest: artifacts.Digest(payload), SizeBytes: int64(len(payload))}); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO experiments(id,workspace_id,name,status,result_type,result_version,owner_user_id,kind) VALUES('exp','ws_default','Result','succeeded','TimeSeriesDataset','v1alpha1','bob','instance')`)
	exec(`INSERT INTO experiment_variants(id,experiment_id,position,name,display_alias,plot_color,configuration) VALUES('variant','exp',1,'Test','Test','#123456','{}')`)
	exec(`INSERT INTO experiment_trials(id,variant_id,position,status,operation_id,result_artifact_id) VALUES('trial','variant',1,'succeeded','op','TimeSeriesDataset')`)
	exec(`INSERT INTO experiment_shares(experiment_id,user_id) VALUES('exp','alice')`)
	download := func(id, validator string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/download", nil)
		r.SetPathValue("id", id)
		r.Header.Set("If-None-Match", validator)
		r = r.WithContext(context.WithValue(r.Context(), authenticatedUserKey{}, domain.User{ID: "alice", Role: "user"}))
		w := httptest.NewRecorder()
		s.downloadArtifact(w, r)
		return w
	}
	first := download("TimeSeriesDataset", "")
	if first.Code != 200 || first.Body.String() != string(payload) {
		t.Fatalf("initial download: %d %s", first.Code, first.Body.String())
	}
	etag := first.Header().Get("ETag")
	if etag == "" || first.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatal(first.Header())
	}
	if vary := strings.Join(first.Header().Values("Vary"), ","); !strings.Contains(vary, "Cookie") || !strings.Contains(vary, "Accept-Encoding") {
		t.Fatal(vary)
	}
	cached := download("TimeSeriesDataset", etag)
	if cached.Code != 304 || cached.Body.Len() != 0 || reads.Load() != 1 {
		t.Fatalf("cached: %d, reads %d", cached.Code, reads.Load())
	}
	corrupt.Store(true)
	broken := download("TimeSeriesDataset", `"stale"`)
	if broken.Code != 502 || broken.Header().Get("ETag") != "" || broken.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("integrity: %d %v", broken.Code, broken.Header())
	}
	corrupt.Store(false)
	other := download("ManifestSet", "*")
	if other.Code != 200 || other.Header().Get("ETag") != "" || other.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("other artifact: %d %v", other.Code, other.Header())
	}
	exec(`UPDATE artifacts SET sensitive=true, encryption_nonce=decode('00','hex') WHERE id='TimeSeriesDataset'`)
	sensitive := download("TimeSeriesDataset", etag)
	if sensitive.Code != 403 || sensitive.Header().Get("ETag") != "" {
		t.Fatalf("sensitive: %d", sensitive.Code)
	}
	exec(`UPDATE artifacts SET sensitive=false, encryption_nonce=NULL WHERE id='TimeSeriesDataset'`)
	before := reads.Load()
	exec(`DELETE FROM experiment_shares WHERE experiment_id='exp'`)
	denied := download("TimeSeriesDataset", etag)
	if denied.Code != 404 || denied.Header().Get("ETag") != "" || reads.Load() != before {
		t.Fatalf("revoked: %d %v", denied.Code, denied.Header())
	}
}
