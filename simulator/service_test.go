package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"kubephos.dev/kubephos/internal/testutil"
)

// kubephos is a Host with two autoscalers, a cluster of 12 cores and two applications.
type kubephos struct {
	data    map[string]string // what each result holds
	started []CalibrationRuns
	problem error // of the calibrations
}

func (*kubephos) User(*http.Request) string { return "admin" }
func (*kubephos) Autoscalers(context.Context) ([]Option, error) {
	return []Option{{ID: "hpa", Name: "hpa-50"}, {ID: "image", Name: "packed", Unavailable: "It needs a cluster."}}, nil
}
func (*kubephos) Prepare(context.Context, string) (Autoscaler, string, error) {
	return Autoscaler{Name: "hpa-50", HPA: &HPA{50, 2, 20}}, "abc", nil
}
func (*kubephos) Applications(context.Context) ([]Entry, error) {
	return []Entry{{ID: ReferenceApplication, Name: "Online Boutique", Recommended: map[string]Resources{"web": {CPURequest: 100, MemoryRequest: 64}}}, {ID: "shop", Name: "Shop"}}, nil
}
func (*kubephos) Clusters(context.Context) ([]Cluster, error) {
	return []Cluster{{ID: "lab", Name: "Lab", Ready: true, Hardware: Hardware{Nodes: 2, Cores: 12, MemoryGiB: 24}, NodePools: []string{"fast", "data"}}, {ID: "off", Name: "Off"}}, nil
}
func (*kubephos) LatestConfiguration(_ context.Context, clusterID, applicationID string) (LatestConfiguration, error) {
	return LatestConfiguration{Name: applicationID + " on " + clusterID, Placed: true}, nil
}
func (k *kubephos) RunData(_ context.Context, artifactID string) (string, json.RawMessage, error) {
	if artifactID == "misleading" {
		return "shop", nil, Problem{422, "without_istio", "It ran without Istio."}
	}
	data, ok := k.data[artifactID]
	if !ok {
		return "", nil, errors.New("gone")
	}
	return "shop", json.RawMessage(data), nil
}
func (k *kubephos) StartCalibration(_ *http.Request, runs CalibrationRuns) ([]string, error) {
	k.started = append(k.started, runs)
	ids := []string{}
	for index := range runs.CPURequests {
		ids = append(ids, fmt.Sprint("experiment-", len(k.started), "-", index+1))
	}
	return ids, k.problem
}

func newService(t *testing.T, host Host, engine http.HandlerFunc) (*Service, *pgxpool.Pool) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), testutil.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	fill(t, pool, `INSERT INTO users(id,username,role) VALUES('admin','admin','admin')`)
	return &Service{host: host, engine: listen(t, engine), store: store{pool: pool}}, pool
}

// fill inserts rows without the records of KubePhos they refer to.
func fill(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `BEGIN; SET LOCAL session_replication_role = replica; `+sql+`; COMMIT`); err != nil {
		t.Fatal(err)
	}
}

func call(s *Service, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func body(cluster, application, autoscalers string) string {
	return `{"load":{"shape":"wave","low":100,"high":270,"period":20,"spike":8},"hours":2,"trials":4,"appChanges":false,"sharedNodes":true,"otherApps":false,"resources":{"web":{"cpuRequest":100,"cpuLimit":200,"memoryRequest":64}},
		"hpa":{"cpuUtilization":70,"minReplicas":1,"maxReplicas":10},"clusterId":"` + cluster + `","applicationId":"` + application + `","autoscalerIds":` + autoscalers + `}`
}

func TestASimulationTriesCatalogAutoscalersOneAtATime(t *testing.T) {
	requests, release := make(chan Request, 1), make(chan string)
	s, pool := newService(t, &kubephos{}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reference" {
			_, _ = w.Write([]byte(`{"description":"real runs","services":{"web":{"request":0.1,"memoryRequest":64,"cpuLoad":[1]}}}`))
			return
		}
		var request Request
		_ = json.NewDecoder(r.Body).Decode(&request)
		_, _ = w.Write([]byte(`{"done":1,"total":2}` + "\n"))
		w.(http.Flusher).Flush()
		requests <- request
		select {
		case answer := <-release:
			_, _ = w.Write([]byte(answer))
		case <-r.Context().Done():
		}
	})
	var state struct {
		Available    bool
		Autoscalers  []Option
		Clusters     []Cluster
		Applications []Entry
		Reference    Reference
	}
	if w := call(s, "GET", "/status", ""); json.Unmarshal(w.Body.Bytes(), &state) != nil || !state.Available || len(state.Autoscalers) != 2 || len(state.Clusters) != 2 || len(state.Applications) != 2 || state.Reference.Services["web"].Request != .1 || !state.Applications[0].Recommended["web"].Valid() {
		t.Fatalf("status %s", w.Body)
	}
	valid := body("lab", ReferenceApplication, `["hpa"]`)
	for _, change := range [][2]string{{`["hpa"]`, `[]`}, {`["hpa"]`, `["image"]`}, {`["hpa"]`, `["hpa","hpa"]`}, {`["hpa"]`, `["missing"]`}, {`"wave"`, `"storm"`}, {`"trials":4`, `"trials":400`},
		{`"low":100`, `"low":0`}, {`"low":100`, `"low":300`}, {`"high":270`, `"high":1e9`}, {`"period":20`, `"period":1`}, {`"period":20`, `"period":1441`}, {`"hours":2`, `"hours":721`}, {`"spike":8`, `"spike":21`}, {`"cpuRequest":100`, `"cpuRequest":0`}, {`"cpuLimit":200`, `"cpuLimit":50`}, {`"memoryRequest":64`, `"memoryLimit":64`}, {`"clusterId":"lab"`, `"clusterId":""`}, {ReferenceApplication, "none"}} {
		if w := call(s, "POST", "/simulations", strings.Replace(valid, change[0], change[1], 1)); w.Code != 422 {
			t.Fatalf("%v: %d %s", change, w.Code, w.Body)
		}
	}
	if w := call(s, "POST", "/simulations", `{"surprise":1}`); w.Code != 400 {
		t.Fatalf("an unknown field gave %d", w.Code)
	}

	start := func() string {
		t.Helper()
		w := call(s, "POST", "/simulations", valid)
		var started struct{ ID string }
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &started) != nil {
			t.Fatalf("start: %d %s", w.Code, w.Body)
		}
		return started.ID
	}
	ended := func(id string) Simulation {
		t.Helper()
		for range 200 {
			var simulation Simulation
			if w := call(s, "GET", "/simulations/"+id, ""); json.Unmarshal(w.Body.Bytes(), &simulation) != nil || w.Code != 200 {
				t.Fatalf("read: %d %s", w.Code, w.Body)
			}
			if simulation.Status != "running" {
				return simulation
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("the simulation did not end")
		return Simulation{}
	}

	id := start()
	request := <-requests
	if len(request.Autoscalers) != 2 || request.Autoscalers[0].Name != comparisonName || *request.Autoscalers[1].HPA != (HPA{50, 2, 20}) || !request.SharedNodes || request.Load.High != 270 || request.Resources["web"] != (Resources{100, 200, 64, 0}) {
		t.Fatalf("request %+v", request)
	}
	if w := call(s, "POST", "/simulations", valid); w.Code != 409 {
		t.Fatalf("two simulations ran together: %d", w.Code)
	}
	if w := call(s, "DELETE", "/simulations?id="+id, ""); w.Code != 409 {
		t.Fatalf("a running simulation was deleted: %d", w.Code)
	}
	release <- `{"result":{"load":[1],"autoscalers":[{"name":"a"},{"name":"b"}]}}`
	if done := ended(id); done.Status != "succeeded" || done.Percent != 50 || !strings.Contains(string(done.Result), `"load":[1]`) || done.RequestedBy != "admin" || !strings.Contains(string(done.Settings), `"commit":"abc"`) {
		t.Fatalf("%+v %s", done, done.Settings)
	}

	id = start()
	<-requests
	release <- `{"error":"hpa-50 stopped with an error"}`
	if done := ended(id); done.Status != "failed" || done.Error != "hpa-50 stopped with an error" {
		t.Fatalf("%+v", done)
	}

	id = start()
	<-requests
	if w := call(s, "POST", "/simulations/"+id+"/stop", ""); w.Code != 204 {
		t.Fatalf("stop: %d", w.Code)
	}
	if done := ended(id); done.Status != "stopped" || done.Error != "" {
		t.Fatalf("%+v", done)
	}
	if w := call(s, "DELETE", "/simulations?id="+id, ""); w.Code != 204 {
		t.Fatalf("delete: %d", w.Code)
	}

	// A restart leaves no simulation running.
	fill(t, pool, `INSERT INTO simulations(id, status, settings) VALUES('sim_lost', 'running', '{}')`)
	if err := s.store.failInterrupted(context.Background()); err != nil {
		t.Fatal(err)
	}
	var list struct{ Items []Simulation }
	if w := call(s, "GET", "/simulations", ""); json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 3 || list.Items[0].Status != "failed" || list.Items[1].Result != nil || string(list.Items[2].Outcomes) != `[{"name":"a","trials":null},{"name":"b","trials":null}]` {
		t.Fatalf("%s", w.Body)
	}
}

func TestOldSimulationsMakeRoomUnlessKept(t *testing.T) {
	s, pool := newService(t, &kubephos{}, func(http.ResponseWriter, *http.Request) {})
	for day := 1; day <= 6; day++ {
		fill(t, pool, fmt.Sprintf(`INSERT INTO simulations(id, status, settings, started_at) VALUES('sim_%d', 'succeeded', '{}', '2026-12-0%d')`, day, day))
	}
	ids := func() (left []string) {
		simulations, err := s.store.simulations(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, simulation := range simulations {
			left = append(left, simulation.ID)
		}
		return left
	}
	for change, code := range map[string]int{`{"name":"  Best so far  "}`: 204, `{"kept":true}`: 204, `{"status":"failed"}`: 400, `{"name":"` + strings.Repeat("è", nameLimit+1) + `"}`: 422} {
		if w := call(s, "PATCH", "/simulations/sim_1", change); w.Code != code {
			t.Fatalf("%s: %d %s", change, w.Code, w.Body)
		}
	}
	if simulation, err := s.store.simulation(context.Background(), "sim_1"); err != nil || simulation.Name != "Best so far" || !simulation.Kept {
		t.Fatalf("%+v %v", simulation, err)
	}
	if w := call(s, "PATCH", "/simulations/missing", `{"kept":true}`); w.Code != 404 {
		t.Fatalf("%d", w.Code)
	}
	if err := s.store.tidy(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	if left := ids(); !slices.Equal(left, []string{"sim_6", "sim_5", "sim_4", "sim_1"}) {
		t.Fatalf("%v", left)
	}
	if w := call(s, "DELETE", "/simulations?id=sim_6&id=sim_1", ""); w.Code != 204 {
		t.Fatalf("%d", w.Code)
	}
	if w := call(s, "DELETE", "/simulations", ""); w.Code != 409 {
		t.Fatalf("a deletion without simulations gave %d", w.Code)
	}
	if left := ids(); !slices.Equal(left, []string{"sim_5", "sim_4"}) {
		t.Fatalf("%v", left)
	}
}

func TestExperimentsRefineTheFirstCalibration(t *testing.T) {
	calibrated, away, version := 0, false, 1
	host := &kubephos{data: map[string]string{"good": `{"rps":[1]}`, "old": "", "short": `{"rps":[]}`}}
	s, pool := newService(t, host, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reference" {
			_, _ = fmt.Fprintf(w, `{"version":%d}`, version)
			return
		}
		if away {
			panic(http.ErrAbortHandler)
		}
		var request struct {
			Runs []struct{ RPS []float64 }
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		calibrated = len(request.Runs)
		if len(request.Runs[0].RPS) == 0 {
			w.WriteHeader(422)
			_, _ = w.Write([]byte(`{"error":"The run is too short."}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"version":%d,"hardware":{"cores":12},"services":{"secret":1},"coverage":{"load":[1,2]},"calibration":{"runs":1}}`, version)
	})
	delete(host.data, "old")
	positions := 0
	ended := func(experiment, artifact, status, when string) {
		positions++
		fill(t, pool, `INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,pipeline_id,pipeline_run_id) VALUES('lab','ws_default','Lab','kubernetes-cluster','x','x','1','{}','p','r') ON CONFLICT DO NOTHING;
			INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version,cluster_resource_id) VALUES('run-`+artifact+`','p','ws_default','r','succeeded',repeat('a',64),'x','1','lab');
			INSERT INTO artifacts(id,operation_id,name,media_type,storage_key,storage_digest,digest,size_bytes,stored_size_bytes,artifact_type,verified_at) VALUES('`+artifact+`','op','a','application/json','`+artifact+`','d','d',1,1,'TimeSeriesDataset','`+when+`');
			INSERT INTO experiment_variants(id,experiment_id,position,name,display_alias) VALUES('v-`+artifact+`','`+experiment+`',`+fmt.Sprint(positions)+`,'`+artifact+`','`+artifact+`');
			INSERT INTO experiment_trials(id,variant_id,position,status,pipeline_run_id,result_artifact_id) VALUES('trial-`+artifact+`','v-`+artifact+`',1,'`+status+`','run-`+artifact+`','`+artifact+`')`)
	}
	fill(t, pool, `INSERT INTO simulator_calibrations(experiment_id,cluster_resource_id,application_id) VALUES('calibration','lab','shop')`)
	learn := func() Profile {
		t.Helper()
		if err := s.calibrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		profile, err := s.store.profile(context.Background(), "lab", "shop")
		if err != nil {
			t.Fatal(err)
		}
		return profile
	}
	// Without a run only the application of the reference can be simulated on the cluster.
	if w := call(s, "POST", "/simulations", body("lab", "shop", `["hpa"]`)); w.Code != 409 || !strings.Contains(w.Body.String(), "needs_calibration") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if _, world, err := s.world(context.Background(), "lab", Entry{ID: ReferenceApplication}); err != nil || world.Hardware == nil || world.Hardware.Cores != 12 {
		t.Fatalf("%+v %v", world, err)
	}

	ended("calibration", "old", "succeeded", "2026-12-01")
	ended("calibration", "canceled", "canceled", "2026-12-02")
	// The experiments of the users wait for the first calibration.
	for _, study := range []string{"study-1", "study-2"} {
		host.data[study] = `{"rps":[1]}`
	}
	ended("study", "study-1", "succeeded", "2026-12-02")
	if profile := learn(); len(profile.Profile) != 0 || calibrated != 0 {
		t.Fatalf("%+v", profile)
	}
	ended("calibration", "good", "succeeded", "2026-12-03")
	if profile := learn(); len(profile.Profile) == 0 || profile.CalibratedAt == nil || calibrated != 2 {
		t.Fatalf("%+v %d", profile, calibrated)
	}
	ended("study", "study-2", "succeeded", "2026-12-03 12:00")
	if learn(); calibrated != 3 {
		t.Fatalf("the experiment refined nothing: %d", calibrated)
	}
	if _, world, err := s.world(context.Background(), "lab", Entry{ID: "shop"}); err != nil || len(world.Profile) == 0 || world.Hardware != nil {
		t.Fatalf("%+v %v", world, err)
	}
	// People get a summary of the profile.
	if w := call(s, "GET", "/status", ""); !strings.Contains(w.Body.String(), `"coverage":{"load":[1,2]}`) || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("%s", w.Body)
	}
	// A run that teaches nothing keeps the profile and says why.
	ended("calibration", "short", "succeeded", "2026-12-04")
	if profile := learn(); len(profile.Profile) == 0 || profile.LastProblem != "The run is too short." || calibrated != 4 {
		t.Fatalf("%+v %d", profile, calibrated)
	}
	ended("study", "misleading", "succeeded", "2026-12-05")
	if profile := learn(); profile.LastProblem != "It ran without Istio." || calibrated != 4 {
		t.Fatalf("%+v %d", profile, calibrated)
	}
	// A run waits while the simulator is away, and one that cannot be read says so.
	away = true
	host.data["study-3"] = `{"rps":[1]}`
	ended("study", "study-3", "succeeded", "2026-12-01 12:00")
	learn()
	if calibrated != 4 {
		t.Fatalf("the simulator was away: %d", calibrated)
	}
	calibrated, away = 0, false
	if learn(); calibrated != 4 { // good and the three studies, without the short run
		t.Fatalf("the run was lost: %d", calibrated)
	}
	ended("study", "gone", "succeeded", "2026-12-06")
	if profile := learn(); profile.LastProblem != "The result could not be read." {
		t.Fatalf("%+v", profile)
	}
	// An update of the simulator leaves the profile behind, until the saved runs renew it.
	version = 2
	if w := call(s, "GET", "/status", ""); !strings.Contains(w.Body.String(), `"outdated":true`) || strings.Contains(w.Body.String(), `"coverage":{`) {
		t.Fatalf("%s", w.Body)
	}
	if w := call(s, "POST", "/simulations", body("lab", "shop", `["hpa"]`)); w.Code != 409 || !strings.Contains(w.Body.String(), "needs_calibration") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	renew := func() error { return s.renewOutdated(context.Background(), Reference{Version: version}) }
	away = true
	if err := renew(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("the profile must be renewed later: %v", err)
	}
	away = false
	if err := renew(); err != nil {
		t.Fatal(err)
	}
	if _, world, err := s.world(context.Background(), "lab", Entry{ID: "shop"}); err != nil || len(world.Profile) == 0 {
		t.Fatalf("%+v %v", world, err)
	}
	if w := call(s, "GET", "/status", ""); strings.Contains(w.Body.String(), "outdated") {
		t.Fatalf("%s", w.Body)
	}
	// However many experiments follow, the calibration stays.
	if runs, err := s.store.usableRuns(context.Background(), "lab", "shop", 3, 1); err != nil || len(runs) != 2 || runs[0].ArtifactID != "study-2" || runs[1].ArtifactID != "good" {
		t.Fatalf("%+v %v", runs, err)
	}
}

func TestACalibrationRunCoversTheLoadAndRunsOnce(t *testing.T) {
	host := &kubephos{}
	s, pool := newService(t, host, func(http.ResponseWriter, *http.Request) {})
	ask := func(cluster, low, high, runs string) *httptest.ResponseRecorder {
		return call(s, "POST", "/calibrations", `{"clusterId":"`+cluster+`","applicationId":"shop","low":`+low+`,"high":`+high+`,"runs":`+runs+`}`)
	}
	for _, refused := range []*httptest.ResponseRecorder{ask("lab", "0", "10", "2"), ask("lab", "10", "10", "2"), ask("none", "1", "10", "2"), ask("off", "1", "10", "2"), ask("lab", "1", "10", "0"), ask("lab", "1", "10", "4")} {
		if refused.Code != 422 && refused.Code != 409 {
			t.Fatalf("%d %s", refused.Code, refused.Body)
		}
	}
	fill(t, pool, `INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,pipeline_id,pipeline_run_id) VALUES('lab','ws_default','Lab','kubernetes-cluster','x','x','1','{}','p','r');
		INSERT INTO experiments(id,workspace_id,owner_user_id,name,status,result_type,result_version) SELECT id,'ws_default','admin','c','running','','' FROM unnest(ARRAY['experiment-1-1','experiment-1-2','experiment-2-1','experiment-2-2']) id`)
	if w := ask("lab", "50", "301", "2"); w.Code != 202 || !strings.Contains(w.Body.String(), "experiment") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	run := host.started[0]
	if run.Cluster.ID != "lab" || run.ApplicationID != "shop" || !slices.Equal(run.CPURequests, []float64{1, 0.5}) || run.HPA != calibrationHPA || run.Phases[0] != (Phase{50, 50, 4}) || run.Phases[1] != (Phase{50, 301, 8}) {
		t.Fatalf("%+v", run)
	}
	if w := ask("lab", "50", "301", "2"); w.Code != 409 || len(host.started) != 1 {
		t.Fatalf("two calibrations ran together: %d", w.Code)
	}
	// The runs of a calibration end one by one, in any order.
	fill(t, pool, `UPDATE experiments SET status = 'canceled' WHERE id = 'experiment-1-2'`)
	if profile, err := s.store.profile(context.Background(), "lab", "shop"); err != nil || profile.ExperimentID != "experiment-1-1" || !profile.calibrating() {
		t.Fatalf("%+v %v", profile, err)
	}
	fill(t, pool, `UPDATE experiments SET status = 'failed'`)
	// The runs queued before an error are of the calibration too.
	host.problem = Problem{409, "cluster_not_ready", "The cluster must be ready."}
	if w := ask("lab", "50", "301", "2"); w.Code != 409 || len(host.started) != 2 {
		t.Fatalf("a failed calibration cannot run again: %d", w.Code)
	}
	fill(t, pool, `UPDATE experiments SET status = 'running' WHERE id = 'experiment-2-1'`)
	if profile, err := s.store.profile(context.Background(), "lab", "shop"); err != nil || profile.ExperimentID != "experiment-2-1" {
		t.Fatalf("%+v %v", profile, err)
	}
	if minutes := calibrationMinutes(); minutes != 40 || !slices.ContainsFunc(run.Phases, func(phase Phase) bool { return phase.From == 301 && phase.To == 301 }) {
		t.Fatalf("%d minutes", minutes)
	}
}

func TestACalibrationTakesTheChosenResourcesAndNodes(t *testing.T) {
	host := &kubephos{}
	s, _ := newService(t, host, nil)
	if w := call(s, "GET", "/calibrations/latest-configuration?clusterId=lab&applicationId=shop", ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"name":"shop on lab","placed":true}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ask := func(choices string) int {
		return call(s, "POST", "/calibrations", `{"clusterId":"lab","applicationId":"shop","low":1,"high":10,"runs":1,`+choices+`}`).Code
	}
	for _, choice := range []string{`"nodePool":"slow"`, `"nodePool":"fast","statefulNodePool":"fast"`, `"nodePool":"","statefulNodePool":"data"`, `"statefulNodePool":"data"`} {
		if code := ask(choice); code != 422 {
			t.Fatalf("%s: %d", choice, code)
		}
	}
	if ask(`"resources":{"web":{"cpuRequest":200,"cpuLimit":100,"memoryRequest":64}}`) != 422 || len(host.started) != 0 {
		t.Fatalf("an impossible calibration started: %+v", host.started)
	}
	ask(`"nodePool":"fast","statefulNodePool":"data","resources":{"web":{"cpuRequest":100,"cpuLimit":1000,"memoryRequest":64}}`)
	if run := host.started[0]; *run.NodePool != "fast" || run.StatefulNodePool != "data" || run.Resources["web"] != (Resources{CPURequest: 100, CPULimit: 1000, MemoryRequest: 64}) {
		t.Fatalf("%+v", run)
	}
}

func TestASimulationLastsUpToAMonth(t *testing.T) {
	conditions := Conditions{Load: Load{Shape: "wave", Low: 1, High: 2, Period: 1440, Spike: 1}, Hours: 720, Trials: 1, HPA: calibrationHPA}
	if message := invalid(conditions); message != "" {
		t.Fatal(message)
	}
	if long, short := timeout(conditions), timeout(Conditions{Hours: 2}); long != 390*time.Minute || short != 31*time.Minute {
		t.Fatalf("%s %s", long, short)
	}
}
