package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/modelai"
)

const (
	// resultLimit keeps a tool result to a few thousand tokens: local models have small contexts.
	resultLimit = 8000
	toolTimeout = 30 * time.Second
	// runsRead bounds the datasets read for one configuration.
	runsRead = 10
)

// tool is one thing Angelo can look up. activity tells the person what Angelo is doing.
type tool struct {
	name, activity, description, parameters string
	run                                     func(ctx context.Context, t Toolbox, arguments json.RawMessage) (any, error)
}

// Parameters that several tools take.
const (
	experimentParameter = `"experiment":{"type":"string","description":"The experiment id, or its name. Leave it out for the open one."}`
	runParameters       = experimentParameter + `,"comparison":{"type":"string","description":"A comparison id or name, instead of an experiment."},"configuration":{"type":"string","description":"The name of the configuration, when there are several."},"run":{"type":"integer","description":"The number of one run. Leave it out for the mean of all."}`
	intervalParameters  = `"from":{"type":"string","description":"Start of an interval, in minutes and seconds since the run began, for example \"35:00\"."},"to":{"type":"string","description":"End of the interval, for example \"45:00\"."}`
)

var tools = []tool{
	{"search_guide", "Reading the KubePhos guide",
		"Search the KubePhos user guide: how to set up infrastructure and clusters, configure and run experiments, read metrics and compare results, install and operate KubePhos.",
		`{"type":"object","properties":{"query":{"type":"string","description":"What to look for, in English, for example \"network latency phases\"."}},"required":["query"]}`,
		searchGuideTool},
	{"list_clusters", "Looking at your clusters",
		"List the Kubernetes clusters, with their status.",
		`{"type":"object","properties":{}}`,
		listClusters},
	{"list_configurations", "Looking at your configurations",
		"List the experiment configurations: application, cluster and whether they are valid.",
		`{"type":"object","properties":{}}`,
		listConfigurations},
	{"list_experiments", "Looking at your experiments",
		"List experiments, the most recent first, with their configurations and how their runs went.",
		`{"type":"object","properties":{"query":{"type":"string","description":"Only experiments whose name contains this text."},"status":{"type":"string","enum":["queued","running","succeeded","failed","canceled"]},"limit":{"type":"integer","minimum":1,"maximum":30}}}`,
		listExperiments},
	{"get_experiment_results", "Analysing the results",
		"Get the results of an experiment, for each of its configurations: how its runs went, load profile, latency objective, autoscaler settings, throughput, failures, slow requests, latency, CPU and memory reserved and used, pods, restarts, the worst moment, and of a single run the events: what happened and when. p95Ms is the mean of the P95 over time, as the results page shows it; p95MsMax is its highest value; allRequestsP95Ms is the P95 of all the requests of the run together.",
		`{"type":"object","properties":{` + experimentParameter + `,` + intervalParameters + `}}`,
		experimentResults},
	{"get_run_timeline", "Following the run over time",
		"Get how a run went over time, in at most 12 intervals: requests, slow requests, P95, CPU and memory reserved and used, number of pods, and the events: what happened and when. With a service, the same for that service and the size of one of its pods. Ask for a shorter interval to see it in more detail.",
		`{"type":"object","properties":{` + runParameters + `,"service":{"type":"string","description":"Only this service."},` + intervalParameters + `}}`,
		runTimeline},
	{"get_service_results", "Looking at the services",
		"Get each service of the application: requests, P95, CPU and memory reserved and used, number of pods, and the CPU and memory request and limit of one pod (lowest and highest).",
		`{"type":"object","properties":{` + runParameters + `,"service":{"type":"string","description":"Only this service."},` + intervalParameters + `}}`,
		serviceResults},
	{"get_comparison_results", "Analysing the comparison",
		"Get the results of a saved comparison, for each of its series: the same figures as the results of an experiment.",
		`{"type":"object","properties":{"comparison":{"type":"string","description":"The comparison id, or its name. Leave it out for the open one."},` + intervalParameters + `}}`,
		comparisonResults},
	{"list_comparisons", "Looking at your comparisons",
		"List the saved comparisons and the experiments each one compares.",
		`{"type":"object","properties":{}}`,
		listComparisons},
}

// Toolbox runs Angelo's tools over the data of one person.
type Toolbox struct {
	data  Data
	cache *Recordings
	// page is the page of results the person has open, if any.
	page Page
	// onRead hears of the results the tools read, if anyone listens.
	onRead func(Source)
}

func NewToolbox(data Data, cache *Recordings) Toolbox { return Toolbox{data: data, cache: cache} }

// Source is an experiment whose results were read, so that the interface can link the answer
// to its charts. A comparison has no charts to link to, and only its name is told.
type Source struct {
	Experiment string   `json:"experiment,omitempty"`
	Name       string   `json:"name"`
	Services   []string `json:"services,omitempty"`
	Seconds    float64  `json:"seconds,omitempty"`
}

// OnRead returns a toolbox that tells of the results its tools read.
func (t Toolbox) OnRead(listen func(Source)) Toolbox {
	t.onRead = listen
	return t
}

func (t Toolbox) tell(experiment domain.Experiment, read []*recording) {
	if t.onRead == nil {
		return
	}
	source := Source{Name: truncate(experiment.Name, nameLimit)}
	if experiment.Kind != "comparison" {
		source.Experiment, source.Services, source.Seconds = experiment.ID, servicesOf(read), longest(read).Seconds()
	}
	t.onRead(source)
}

// Definitions describe the tools to the model.
func (Toolbox) Definitions() []modelai.Tool {
	result := make([]modelai.Tool, len(tools))
	for index, item := range tools {
		result[index] = modelai.Tool{Name: item.name, Description: item.description, Parameters: json.RawMessage(item.parameters)}
	}
	return result
}

// Activity says what a tool call is doing, for the person waiting for the answer.
func (Toolbox) Activity(name string) string {
	if item, ok := find(name); ok {
		return item.activity
	}
	return "Looking something up"
}

// Call runs a tool and returns its result as JSON for the model. Failures are results too,
// {"error": …}, so the model can explain them or try differently.
func (t Toolbox) Call(ctx context.Context, name, arguments string) string {
	item, ok := find(name)
	if !ok {
		return failure("There is no tool named " + truncate(name, 60) + ".")
	}
	if strings.TrimSpace(arguments) == "" {
		arguments = "{}"
	}
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	value, err := item.run(ctx, t, json.RawMessage(arguments))
	var invalid invalidArguments
	switch {
	case errors.As(err, &invalid):
		return failure(string(invalid))
	case errors.Is(err, ErrNotFound):
		return failure("Nothing with that id or name is visible to you.")
	case err != nil:
		slog.Warn("assistant tool failed", "tool", name, "error", err)
		return failure("KubePhos could not read this data right now.")
	}
	encoded, err := json.Marshal(value)
	if err != nil || len(encoded) > resultLimit {
		return failure("The result is too large. Ask for less, for example with a filter.")
	}
	return string(encoded)
}

func find(name string) (tool, bool) {
	for _, item := range tools {
		if item.name == name {
			return item, true
		}
	}
	return tool{}, false
}

// invalidArguments explains to the model what is wrong with its arguments.
type invalidArguments string

func (e invalidArguments) Error() string { return string(e) }

func decode(arguments json.RawMessage, value any) error {
	if json.Unmarshal(arguments, value) != nil {
		return invalidArguments("The arguments are not a valid JSON object for this tool.")
	}
	return nil
}

func failure(message string) string {
	encoded, _ := json.Marshal(map[string]string{"error": message})
	return string(encoded)
}

func searchGuideTool(_ context.Context, t Toolbox, arguments json.RawMessage) (any, error) {
	var input struct {
		Query string `json:"query"`
	}
	if err := decode(arguments, &input); err != nil {
		return nil, err
	}
	if input.Query = strings.TrimSpace(input.Query); input.Query == "" || len(input.Query) > 300 {
		return nil, invalidArguments("Give a query of at most 300 characters.")
	}
	found := searchGuide(guideFor(t.data.Administrator()), input.Query)
	if len(found) == 0 {
		return map[string]any{"passages": found, "note": "Nothing in the guide matches. Try other words."}, nil
	}
	return map[string]any{"passages": found}, nil
}

func listClusters(ctx context.Context, t Toolbox, _ json.RawMessage) (any, error) {
	clusters, err := t.data.Clusters(ctx)
	if err != nil {
		return nil, err
	}
	type item struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Type   string `json:"type"`
		Status string `json:"status"`
		Error  string `json:"error,omitempty"`
	}
	items := []item{}
	for _, cluster := range clusters[:min(len(clusters), 50)] {
		kind := "single cluster"
		if cluster.Multi {
			kind = "multi-cluster"
		}
		items = append(items, item{cluster.ID, cluster.Name, kind, cluster.Status, truncate(cluster.Error, 300)})
	}
	return map[string]any{"clusters": items, "total": len(clusters)}, nil
}

func listConfigurations(ctx context.Context, t Toolbox, _ json.RawMessage) (any, error) {
	configurations, err := t.data.Configurations(ctx)
	if err != nil {
		return nil, err
	}
	clusters, err := clusterNames(ctx, t.data)
	if err != nil {
		return nil, err
	}
	type item struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Kind        string `json:"kind,omitempty"`
		Application string `json:"application,omitempty"`
		Cluster     string `json:"cluster,omitempty"`
		Valid       bool   `json:"valid"`
		Updated     string `json:"updated"`
	}
	items := []item{}
	for _, configuration := range configurations[:min(len(configurations), 50)] {
		items = append(items, item{configuration.ID, configuration.Name, configuration.Kind, configuration.ApplicationRef, clusters[configuration.ClusterResourceID], configuration.Validation.Valid, date(configuration.UpdatedAt)})
	}
	return map[string]any{"configurations": items, "total": len(configurations)}, nil
}

func clusterNames(ctx context.Context, data Data) (map[string]string, error) {
	clusters, err := data.Clusters(ctx)
	names := map[string]string{}
	for _, cluster := range clusters {
		names[cluster.ID] = cluster.Name
	}
	return names, err
}

func listExperiments(ctx context.Context, t Toolbox, arguments json.RawMessage) (any, error) {
	var input struct {
		Query  string `json:"query"`
		Status string `json:"status"`
		Limit  int    `json:"limit"`
	}
	if err := decode(arguments, &input); err != nil {
		return nil, err
	}
	if input.Limit < 1 || input.Limit > 30 {
		input.Limit = 15
	}
	experiments, err := t.data.Experiments(ctx, 200)
	if err != nil {
		return nil, err
	}
	type item struct {
		ID             string         `json:"id"`
		Name           string         `json:"name"`
		Status         string         `json:"status"`
		Created        string         `json:"created"`
		Configurations []string       `json:"configurations"`
		Runs           map[string]int `json:"runs"`
	}
	items, more := []item{}, false
	for _, experiment := range experiments {
		if !strings.Contains(strings.ToLower(experiment.Name), strings.ToLower(strings.TrimSpace(input.Query))) || input.Status != "" && experiment.Status != input.Status {
			continue
		}
		if len(items) == input.Limit {
			more = true
			break
		}
		names, runs := []string{}, map[string]int{}
		for _, variant := range experiment.Variants {
			names = append(names, variant.Name)
			for _, trial := range variant.Trials {
				runs[trial.Status]++
			}
		}
		items = append(items, item{experiment.ID, experiment.Name, experiment.Status, date(experiment.CreatedAt), names, runs})
	}
	return map[string]any{"experiments": items, "more": more}, nil
}

func listComparisons(ctx context.Context, t Toolbox, _ json.RawMessage) (any, error) {
	comparisons, err := t.data.Comparisons(ctx)
	if err != nil {
		return nil, err
	}
	type series struct {
		Label       string   `json:"label"`
		Experiments []string `json:"experimentIds"`
		Runs        int      `json:"runs"`
	}
	type item struct {
		ID      string   `json:"id"`
		Name    string   `json:"name"`
		Updated string   `json:"updated"`
		Series  []series `json:"series"`
	}
	items := []item{}
	for _, comparison := range comparisons[:min(len(comparisons), 30)] {
		entry := item{ID: comparison.ID, Name: comparison.Name, Updated: date(comparison.UpdatedAt), Series: []series{}}
		for _, group := range comparison.Series {
			label, experiments := group.LabelOverride, []string{}
			if label == "" {
				label = group.Label
			}
			for _, source := range group.Runs {
				if !slices.Contains(experiments, source.ExperimentID) {
					experiments = append(experiments, source.ExperimentID)
				}
			}
			entry.Series = append(entry.Series, series{label, experiments, len(group.Runs)})
		}
		items = append(items, entry)
	}
	return map[string]any{"comparisons": items, "total": len(comparisons)}, nil
}

func date(value time.Time) string { return value.UTC().Format("2006-01-02 15:04 UTC") }

// truncate cuts a text to at most limit bytes without breaking a character.
func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit - len("…")
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}
