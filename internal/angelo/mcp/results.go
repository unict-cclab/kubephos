package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/domain"
)

const (
	nameLimit = 120
	// timelineRows bounds the parts a run is told in.
	timelineRows = 12
	// momentsCompared are the parts the worst moment of a run is chosen among.
	momentsCompared = 24
	servicesRows    = 25
)

// The columns of the tables, in the order a run is read: the load, what users saw, what was
// reserved and used, how it scaled.
var (
	timelineColumns = []string{"requestsPerSecond", "failedPercent", "slowRequestsPercent", "p95Ms", "p95MsMax", "cpuReservedCores", "cpuUsedCores", "cpuUsedOfReservedPercent", "memoryReservedMiB", "memoryUsedMiB", "podsMin", "podsMax", "podCpuRequestMillicoresMin", "podCpuRequestMillicoresMax", "podCpuLimitMillicoresMin", "podCpuLimitMillicoresMax", "podRestarts"}
	serviceColumns  = []string{"requestsPerSecond", "p95Ms", "cpuReservedCores", "cpuUsedCores", "cpuUsedOfReservedPercent", "cpuUsedOfLimitPercent", "memoryReservedMiB", "memoryUsedMiB", "podsMean", "podsMin", "podsMax", "podCpuRequestMillicoresMin", "podCpuRequestMillicoresMax", "podCpuLimitMillicoresMin", "podCpuLimitMillicoresMax", "podMemoryRequestMiBMin", "podMemoryRequestMiBMax", "podMemoryLimitMiBMin", "podMemoryLimitMiBMax", "podRestarts"}
	// compared are the figures whose relative change between configurations is worth telling.
	compared = []string{"requestsPerSecond", "p95Ms", "cpuReservedCores", "cpuUsedCores", "memoryReservedMiB", "memoryUsedMiB", "podsMean"}
)

type failedRun struct {
	Run   int    `json:"run"`
	Error string `json:"error"`
}

// configurationResults are the results of the runs of one configuration.
type configurationResults struct {
	Name        string             `json:"name"`
	Runs        map[string]int     `json:"runs"`
	FailedRuns  []failedRun        `json:"failedRuns,omitempty"`
	LoadProfile []string           `json:"loadProfile,omitempty"`
	Autoscalers []autoscaler       `json:"autoscalers,omitempty"`
	RunsRead    int                `json:"runsRead,omitempty"`
	Length      string             `json:"length,omitempty"`
	Objective   float64            `json:"objectiveMs,omitempty"`
	Figures     map[string]Stat    `json:"figures,omitempty"`
	Changes     map[string]float64 `json:"percentChangeFromFirstConfiguration,omitempty"`
	WorstMoment *worstMoment       `json:"worstMoment,omitempty"`
	Events      []string           `json:"events,omitempty"`
	TopErrors   []runError         `json:"topErrors,omitempty"`
	Notes       []string           `json:"notes,omitempty"`
}

type experimentView struct {
	ID             string                  `json:"id"`
	Name           string                  `json:"name"`
	Status         string                  `json:"status,omitempty"`
	Created        string                  `json:"created,omitempty"`
	Interval       string                  `json:"interval,omitempty"`
	LoadProfile    []string                `json:"loadProfile,omitempty"`
	Configurations []*configurationResults `json:"configurations"`
	read           []*recording
}

func experimentResults(ctx context.Context, t Toolbox, arguments json.RawMessage) (any, error) {
	return t.shortResults(ctx, arguments, func(asked *selection) error {
		asked.Experiment, asked.Comparison = cmp.Or(asked.Experiment, t.page.Experiment), ""
		if asked.Experiment == "" {
			return invalidArguments("Give the experiment id or name.")
		}
		return nil
	})
}

func comparisonResults(ctx context.Context, t Toolbox, arguments json.RawMessage) (any, error) {
	return t.shortResults(ctx, arguments, func(asked *selection) error {
		asked.Experiment, asked.Comparison = "", cmp.Or(asked.Comparison, t.page.Comparison)
		if asked.Comparison == "" {
			return invalidArguments("Give the comparison id or name.")
		}
		return nil
	})
}

func (t Toolbox) shortResults(ctx context.Context, arguments json.RawMessage, choose func(*selection) error) (any, error) {
	asked, err := decodeSelection(arguments)
	if err != nil {
		return nil, err
	}
	if err := choose(&asked); err != nil {
		return nil, err
	}
	experiment, err := t.find(ctx, asked)
	if err != nil {
		return nil, err
	}
	view, err := t.results(ctx, experiment, asked)
	if err != nil {
		return nil, err
	}
	t.tell(experiment, view.read)
	view.shorten(resultLimit)
	return view, nil
}

// results measures each configuration of an experiment, over all of its runs or a part.
func (t Toolbox) results(ctx context.Context, experiment domain.Experiment, asked selection) (*experimentView, error) {
	view := &experimentView{ID: experiment.ID, Name: truncate(experiment.Name, nameLimit), Status: experiment.Status, Configurations: []*configurationResults{}}
	if !experiment.CreatedAt.IsZero() {
		view.Created = date(experiment.CreatedAt)
	}
	for _, variant := range experiment.Variants {
		entry := &configurationResults{Name: truncate(label(variant), nameLimit), Runs: map[string]int{}, LoadProfile: loadProfile(variant.Configuration), Autoscalers: t.autoscalers(ctx, variant.Configuration)}
		view.Configurations = append(view.Configurations, entry)
		for _, trial := range variant.Trials {
			if trial.Pilot {
				entry.Runs["pilot"]++
				continue
			}
			entry.Runs[trial.Status]++
			if trial.Error != "" && len(entry.FailedRuns) < 3 {
				entry.FailedRuns = append(entry.FailedRuns, failedRun{trial.Position, truncate(trial.Error, 300)})
			}
		}
		ids := []string{}
		for _, trial := range measuredRuns(variant) {
			ids = append(ids, trial.ResultArtifactID)
		}
		read, err := t.recordings(ctx, ids[:min(len(ids), runsRead)])
		if err != nil {
			return nil, err
		}
		view.read = append(view.read, read...)
		if len(read) < len(ids) {
			entry.Notes = append(entry.Notes, "Results of some succeeded runs were not read: they are missing, unreadable or beyond the first ten.")
		}
		if len(read) == 0 {
			continue
		}
		length := longest(read)
		w, err := asked.window(length)
		if err != nil {
			return nil, err
		}
		if asked.From != nil || asked.To != nil {
			view.Interval = w.String()
		}
		entry.measure(read, w)
	}
	if first := view.Configurations; len(first) > 1 && first[0].Figures != nil {
		for _, other := range first[1:] {
			other.Changes = changes(first[0].Figures, other.Figures)
		}
	}
	// One load profile for all is said once.
	if all := view.Configurations; len(all) > 1 && !slices.ContainsFunc(all, func(item *configurationResults) bool { return !slices.Equal(item.LoadProfile, all[0].LoadProfile) }) {
		view.LoadProfile = all[0].LoadProfile
		for _, item := range all {
			item.LoadProfile = nil
		}
	}
	return view, nil
}

func (c *configurationResults) measure(read []*recording, w window) {
	measured := []figures{}
	for _, run := range read {
		// A run that ended early is measured until then.
		part := w
		if w.to >= run.length {
			part.to = run.length
		}
		if part.from < part.to {
			measured = append(measured, run.application(part))
		}
		c.Objective = run.objective
	}
	if slices.ContainsFunc(read, func(run *recording) bool { return run.otherLoad }) {
		c.Notes = append(c.Notes, "Other load generators were active on the cluster during a run.")
	}
	c.RunsRead, c.Length = len(read), lasting(longest(read))
	c.Figures = overRuns(measured)
	c.WorstMoment = worst(read, w)
	// The moments of different runs are not the same moments.
	if len(read) == 1 {
		c.Events = read[0].events(w)
	}
	c.TopErrors = topErrors(read, 3)
	for name, note := range map[string]string{
		"slowRequestsPercent": "The share of slow requests was not recorded: windowsOverObjectivePercent counts moments, not requests.",
		"cpuReservedCores":    "The reserved CPU was not recorded.",
		"memoryReservedMiB":   "The reserved memory was not recorded.",
	} {
		if _, recorded := c.Figures[name]; !recorded {
			c.Notes = append(c.Notes, note)
		}
	}
	if c.Objective <= 0 {
		c.Notes = append(c.Notes, "No latency objective was set, so nothing can be said to have gone over it.")
	}
	slices.Sort(c.Notes)
}

func changes(first, other map[string]Stat) map[string]float64 {
	result := map[string]float64{}
	for _, name := range compared {
		before, known := first[name]
		after, measured := other[name]
		if known && measured && before.Mean != 0 {
			result[name] = round(100 * (after.Mean - before.Mean) / before.Mean)
		}
	}
	return result
}

// shorten leaves out details until the results fit, the least important first.
func (v *experimentView) shorten(limit int) {
	each := func(change func(*configurationResults)) func() {
		return func() {
			for _, item := range v.Configurations {
				change(item)
			}
		}
	}
	for _, step := range []func(){
		each(func(c *configurationResults) { c.TopErrors = c.TopErrors[:min(len(c.TopErrors), 1)] }),
		each(func(c *configurationResults) {
			for index := range c.Autoscalers {
				c.Autoscalers[index].Settings = nil
			}
		}),
		each(func(c *configurationResults) {
			if c.WorstMoment != nil {
				c.WorstMoment.Services = nil
			}
		}),
		each(func(c *configurationResults) { c.Events = nil }),
		each(func(c *configurationResults) { c.LoadProfile, c.Notes = nil, nil }),
		each(func(c *configurationResults) {
			for name, stat := range c.Figures {
				c.Figures[name] = Stat{stat.Mean, stat.Mean, stat.Mean}
			}
		}),
		each(func(c *configurationResults) { c.WorstMoment, c.FailedRuns, c.TopErrors = nil, nil, nil }),
		func() { v.Configurations = v.Configurations[:min(len(v.Configurations), 10)] },
	} {
		if encoded, err := json.Marshal(v); err != nil || len(encoded) <= limit {
			return
		}
		step()
	}
}

// segments cuts a window into at most count equal parts, none shorter than a measurement.
func segments(w window, count int, step time.Duration) []window {
	length := w.to - w.from
	count = max(1, min(count, int(length/max(step, 1))))
	parts := make([]window, count)
	for index := range parts {
		parts[index] = window{w.from + length*time.Duration(index)/time.Duration(count), w.from + length*time.Duration(index+1)/time.Duration(count)}
	}
	return parts
}

// timeline measures each part of a window, for the application or for one service.
func timeline(read []*recording, w window, count int, service string) ([]window, []figures) {
	parts := segments(w, count, read[0].step)
	rows := make([]figures, len(parts))
	for index, part := range parts {
		measured := []figures{}
		for _, run := range read {
			if service == "" {
				measured = append(measured, run.application(part))
			} else {
				measured = append(measured, run.service(service, part))
			}
		}
		rows[index] = typical(measured)
	}
	return parts, rows
}

func timelineTable(parts []window, rows []figures) table {
	names := make([]string, len(parts))
	for index, part := range parts {
		names[index] = part.String()
	}
	return tabulate("interval", names, rows, timelineColumns)
}

type runLines struct {
	Experiment    string   `json:"experiment"`
	Configuration string   `json:"configuration"`
	Runs          []int    `json:"runs"`
	Note          string   `json:"note,omitempty"`
	Length        string   `json:"length"`
	Interval      string   `json:"interval,omitempty"`
	Objective     float64  `json:"objectiveMs,omitempty"`
	Service       string   `json:"service,omitempty"`
	Timeline      *table   `json:"timeline,omitempty"`
	Events        []string `json:"events,omitempty"`
	Services      *table   `json:"services,omitempty"`
	MoreServices  int      `json:"moreServices,omitempty"`
}

// describe reads the runs a tool is asked about and says which they are.
func (t Toolbox) describe(ctx context.Context, asked selection) (runs, window, *runLines, error) {
	experiment, err := t.find(ctx, asked)
	if err != nil {
		return runs{}, window{}, nil, err
	}
	chosen, err := t.runs(ctx, experiment, asked)
	if err != nil {
		return runs{}, window{}, nil, err
	}
	t.tell(experiment, chosen.read)
	w, err := asked.window(chosen.length)
	if err != nil {
		return runs{}, window{}, nil, err
	}
	lines := &runLines{Experiment: truncate(experiment.Name, nameLimit), Configuration: chosen.configuration, Runs: chosen.numbers, Length: lasting(chosen.length), Objective: chosen.read[0].objective}
	if len(chosen.read) > 1 {
		lines.Note = "Means over the runs."
	}
	if asked.From != nil || asked.To != nil {
		lines.Interval = w.String()
	}
	return chosen, w, lines, nil
}

func runTimeline(ctx context.Context, t Toolbox, arguments json.RawMessage) (any, error) {
	asked, err := decodeSelection(arguments)
	if err != nil {
		return nil, err
	}
	chosen, w, lines, err := t.describe(ctx, asked)
	if err != nil {
		return nil, err
	}
	if asked.Service != "" {
		if lines.Service, err = serviceNamed(chosen.read, asked.Service); err != nil {
			return nil, err
		}
	}
	result := timelineTable(timeline(chosen.read, w, timelineRows, lines.Service))
	lines.Timeline = &result
	if len(chosen.read) == 1 && lines.Service == "" {
		lines.Events = chosen.read[0].events(w)
	}
	return lines, nil
}

func serviceResults(ctx context.Context, t Toolbox, arguments json.RawMessage) (any, error) {
	asked, err := decodeSelection(arguments)
	if err != nil {
		return nil, err
	}
	chosen, w, lines, err := t.describe(ctx, asked)
	if err != nil {
		return nil, err
	}
	names := servicesOf(chosen.read)
	if asked.Service != "" {
		name, err := serviceNamed(chosen.read, asked.Service)
		if err != nil {
			return nil, err
		}
		names = []string{name}
	}
	result, more := servicesTable(chosen.read, names, w, servicesRows)
	lines.Services, lines.MoreServices = &result, more
	return lines, nil
}

// servicesOf are the services of the application, without the mesh around them.
func servicesOf(read []*recording) []string {
	names := []string{}
	for _, run := range read {
		for name := range run.services {
			if !isInfrastructure(name) && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names
}

func serviceNamed(read []*recording, asked string) (string, error) {
	names := servicesOf(read)
	for _, run := range read {
		for name := range run.services {
			if strings.EqualFold(name, asked) {
				return name, nil
			}
		}
	}
	return "", invalidArguments("There is no such service. The services are: " + strings.Join(names[:min(len(names), 60)], ", ") + ".")
}

func measureService(read []*recording, name string, w window) figures {
	measured := []figures{}
	for _, run := range read {
		if run.services[name] != nil {
			measured = append(measured, run.service(name, w))
		}
	}
	return typical(measured)
}

// servicesTable tells the services, the slowest first.
func servicesTable(read []*recording, names []string, w window, limit int) (table, int) {
	measured := map[string]figures{}
	for _, name := range names {
		if row := measureService(read, name, w); len(row) > 0 {
			measured[name] = row
		}
	}
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return measured[name] == nil })
	slices.SortStableFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(measured[b]["p95Ms"], measured[a]["p95Ms"]), cmp.Compare(measured[b]["cpuUsedCores"], measured[a]["cpuUsedCores"]))
	})
	more := max(0, len(names)-limit)
	names = names[:len(names)-more]
	rows := []figures{}
	for _, name := range names {
		rows = append(rows, measured[name])
	}
	return tabulate("service", names, rows, serviceColumns), more
}

// worstMoment is the part of a run with the most slow requests, or the slowest one when they
// were not counted, with the services whose latency grew the most then.
type worstMoment struct {
	Interval string `json:"interval"`
	Figures  table  `json:"figures"`
	Services *table `json:"servicesThatSlowedTheMost,omitempty"`
}

func worst(read []*recording, w window) *worstMoment {
	parts, rows := timeline(read, w, momentsCompared, "")
	if len(parts) < 2 {
		return nil
	}
	by := "slowRequestsPercent"
	if !slices.ContainsFunc(rows, func(row figures) bool { return row[by] > 0 }) {
		by = "p95Ms"
	}
	at := 0
	for index, row := range rows {
		if row[by] > rows[at][by] {
			at = index
		}
	}
	if rows[at][by] == 0 {
		return nil
	}
	moment := &worstMoment{Interval: parts[at].String(), Figures: tabulate("interval", []string{parts[at].String()}, rows[at:at+1], timelineColumns)}
	if names, measured := slowed(read, servicesOf(read), parts[at], w); len(names) > 0 {
		names, measured = names[:min(len(names), 3)], measured[:min(len(names), 3)]
		result := tabulate("service", names, measured, []string{"p95Ms", "usualP95Ms", "cpuUsedOfReservedPercent", "podsMin", "podsMax"})
		moment.Services = &result
	}
	return moment
}

// slowed are the services that were slower in a part of a window than usually in it, the one
// whose latency grew the most first.
func slowed(read []*recording, services []string, then, w window) ([]string, []figures) {
	names, measured := []string{}, map[string]figures{}
	for _, name := range services {
		found, usual := measureService(read, name, then), measureService(read, name, w)["p95Ms"]
		if usual > 0 && found["p95Ms"] > usual {
			found["usualP95Ms"] = usual
			names, measured[name] = append(names, name), found
		}
	}
	growth := func(name string) float64 { return measured[name]["p95Ms"] - measured[name]["usualP95Ms"] }
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(growth(b), growth(a)) })
	rows := []figures{}
	for _, name := range names {
		rows = append(rows, measured[name])
	}
	return names, rows
}

// topErrors adds up the same error over the runs and keeps the most frequent.
func topErrors(read []*recording, limit int) []runError {
	byError := map[string]*runError{}
	for _, run := range read {
		if run.summary == nil {
			continue
		}
		for _, failure := range run.summary.Errors {
			key := failure.Endpoint + "\x00" + failure.Error
			if existing := byError[key]; existing != nil {
				existing.Occurrences += failure.Occurrences
			} else {
				copied := failure
				byError[key] = &copied
			}
		}
	}
	result := []runError{}
	for _, failure := range byError {
		result = append(result, *failure)
	}
	slices.SortFunc(result, func(a, b runError) int {
		return cmp.Or(cmp.Compare(b.Occurrences, a.Occurrences), cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Error, b.Error))
	})
	return result[:min(len(result), limit)]
}

type component struct {
	StrategyID    string `json:"strategyId"`
	PluginID      string `json:"pluginId"`
	Capability    string `json:"capability"`
	Configuration map[string]any
	Targets       struct {
		Include []string `json:"include"`
		Exclude []string `json:"exclude"`
	} `json:"targets"`
}

func components(configuration json.RawMessage, capability string) []component {
	var value struct {
		Components []component `json:"components"`
	}
	if json.Unmarshal(configuration, &value) != nil {
		return nil
	}
	return slices.DeleteFunc(value.Components, func(item component) bool { return !strings.HasPrefix(item.Capability, capability) })
}

// autoscaler is an autoscaler of a configuration, with its settings.
type autoscaler struct {
	Name     string         `json:"name"`
	Settings map[string]any `json:"settings,omitempty"`
	Only     []string       `json:"onlyServices,omitempty"`
	Except   []string       `json:"exceptServices,omitempty"`
}

func (t Toolbox) autoscalers(ctx context.Context, configuration json.RawMessage) []autoscaler {
	result := []autoscaler{}
	for _, item := range components(configuration, "autoscaler.") {
		name := item.PluginID[strings.LastIndex(item.PluginID, ".")+1:]
		if item.StrategyID != "" {
			name = cmp.Or(t.data.StrategyName(ctx, item.StrategyID), name)
		}
		result = append(result, autoscaler{truncate(name, nameLimit), settings(item.Configuration), firstOf(item.Targets.Include), firstOf(item.Targets.Exclude)})
	}
	return result
}

func firstOf(names []string) []string { return names[:min(len(names), 20)] }

const settingsKept = 30

// settings keeps the short values of an autoscaler, and those of the JSON objects written in
// its text fields. References to other items and anything that may be a secret are left out.
func settings(configuration map[string]any) map[string]any {
	result := map[string]any{}
	var add func(prefix string, values map[string]any)
	add = func(prefix string, values map[string]any) {
		names := []string{}
		for name := range values {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			lower := strings.ToLower(name)
			if strings.HasSuffix(name, "Ref") || slices.ContainsFunc([]string{"secret", "token", "password", "credential", "key"}, func(word string) bool { return strings.Contains(lower, word) }) || len(result) >= settingsKept {
				continue
			}
			switch value := values[name].(type) {
			case map[string]any:
				add(prefix+name+".", value)
			case string:
				var nested map[string]any
				switch {
				case json.Unmarshal([]byte(value), &nested) == nil:
					add(prefix+name+".", nested)
				case value != "":
					result[prefix+truncate(name, 60)] = truncate(value, 80)
				}
			case float64, bool:
				result[prefix+truncate(name, 60)] = value
			}
		}
	}
	add("", configuration)
	return result
}

func rate(value float64) string { return strconv.FormatFloat(round(value), 'f', -1, 64) + " req/s" }

// loadProfile tells the phases of the load, with the minutes they last.
func loadProfile(configuration json.RawMessage) []string {
	number := func(step map[string]any, name string) float64 { value, _ := step[name].(float64); return value }
	result, at := []string{}, time.Duration(0)
	for _, item := range components(configuration, "load.") {
		steps, _ := item.Configuration["steps"].([]any)
		for index, raw := range steps {
			step, _ := raw.(map[string]any)
			length := time.Duration(number(step, "durationSeconds") * float64(time.Second))
			if length <= 0 {
				continue
			}
			if index == 12 {
				return append(result, fmt.Sprintf("and %d more phases", len(steps)-index))
			}
			shape := "constant " + rate(number(step, "rps"))
			switch step["type"] {
			case "sinusoidal":
				shape = "wave from " + rate(max(0, number(step, "baselineRps")-number(step, "amplitudeRps"))) + " to " + rate(number(step, "baselineRps")+number(step, "amplitudeRps")) + " every " + lasting(time.Duration(number(step, "periodSeconds"))*time.Second)
			case "exponential", "ramp":
				shape = "from " + rate(number(step, "startRps")) + " to " + rate(number(step, "endRps"))
			}
			result = append(result, window{at, at + length}.String()+" "+shape)
			at += length
		}
	}
	return result
}
