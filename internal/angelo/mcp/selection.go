package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/domain"
)

// selection is what a tool is asked about. Without an experiment or a comparison it is what
// the person has open.
type selection struct {
	Experiment    string  `json:"experiment"`
	Comparison    string  `json:"comparison"`
	Configuration string  `json:"configuration"`
	Run           int     `json:"run"`
	Service       string  `json:"service"`
	From          *moment `json:"from"`
	To            *moment `json:"to"`
}

// moment is a time since the run began: "35:00", "1:05:00", or a number of minutes.
type moment time.Duration

func (m *moment) UnmarshalJSON(raw []byte) error {
	total := 0.0
	parts := strings.Split(strings.Trim(string(raw), `" `), ":")
	if len(parts) > 3 {
		return errors.New("not a moment")
	}
	for _, text := range parts {
		value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil || !(value >= 0 && value <= 1e6) {
			return errors.New("not a moment")
		}
		total = total*60 + value
	}
	if len(parts) == 1 {
		total *= 60
	}
	*m = moment(total * float64(time.Second))
	return nil
}

func decodeSelection(arguments json.RawMessage) (selection, error) {
	var input selection
	if json.Unmarshal(arguments, &input) != nil {
		return input, invalidArguments(`The arguments are not valid for this tool. Write "from" and "to" as minutes and seconds since the run began, for example "35:00", and "run" as a number.`)
	}
	for _, text := range []*string{&input.Experiment, &input.Comparison, &input.Configuration, &input.Service} {
		if *text = strings.TrimSpace(*text); len(*text) > 200 {
			return input, invalidArguments("Names have at most 200 characters.")
		}
	}
	return input, nil
}

// window is the interval asked for within a run that long, or all of it.
func (s selection) window(length time.Duration) (window, error) {
	result := window{0, length}
	if s.From != nil {
		result.from = time.Duration(*s.From)
	}
	if s.To != nil {
		// What was measured exactly at its end belongs to the interval too.
		result.to = min(time.Duration(*s.To)+1, length)
	}
	if result.from >= result.to {
		return result, invalidArguments("The interval is outside the run, which lasts " + lasting(length) + ".")
	}
	return result, nil
}

// find gives the experiment asked for, by id or by name. A comparison reads as an experiment
// with a configuration for each of its series.
func (t Toolbox) find(ctx context.Context, asked selection) (domain.Experiment, error) {
	if asked.Experiment == "" && asked.Comparison == "" {
		asked.Experiment, asked.Comparison = t.page.Experiment, t.page.Comparison
	}
	switch {
	case asked.Experiment != "":
		return findExperiment(ctx, t.data, asked.Experiment)
	case asked.Comparison != "":
		return findComparison(ctx, t.data, asked.Comparison)
	}
	return domain.Experiment{}, invalidArguments("Give the experiment id or name.")
}

// findExperiment takes an id, or else a name: the exact one, or the only one containing it.
func findExperiment(ctx context.Context, data Data, reference string) (domain.Experiment, error) {
	experiment, err := data.Experiment(ctx, reference)
	if !errors.Is(err, ErrNotFound) {
		return experiment, err
	}
	experiments, err := data.Experiments(ctx, 200)
	if err != nil {
		return domain.Experiment{}, err
	}
	names := map[string]string{}
	for _, item := range slices.Backward(experiments) {
		names[item.ID] = item.Name
		if strings.EqualFold(item.Name, reference) {
			names = map[string]string{item.ID: item.Name}
		}
	}
	id, err := byName(names, reference, "Several experiments match that name. Use list_experiments and give the id.")
	if err != nil {
		return domain.Experiment{}, err
	}
	return data.Experiment(ctx, id)
}

func findComparison(ctx context.Context, data Data, reference string) (domain.Experiment, error) {
	comparisons, err := data.Comparisons(ctx)
	if err != nil {
		return domain.Experiment{}, err
	}
	names := map[string]string{}
	for _, item := range comparisons {
		if item.ID == reference {
			return data.Comparison(ctx, item.ID)
		}
		names[item.ID] = item.Name
	}
	id, err := byName(names, reference, "Several comparisons match that name. Use list_comparisons and give the id.")
	if err != nil {
		return domain.Experiment{}, err
	}
	return data.Comparison(ctx, id)
}

// byName is the id of the item with that name, or of the only one containing it.
func byName(names map[string]string, reference, several string) (string, error) {
	matches := []string{}
	for id, name := range names {
		if strings.EqualFold(name, reference) {
			return id, nil
		}
		if strings.Contains(strings.ToLower(name), strings.ToLower(reference)) {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 0:
		return "", ErrNotFound
	case 1:
		return matches[0], nil
	}
	return "", invalidArguments(several)
}

// label is the name a configuration has on the results page.
func label(variant domain.ExperimentVariant) string {
	if variant.Alias != "" {
		return variant.Alias
	}
	return variant.Name
}

// measuredRuns are the runs of a configuration whose results can be read. Pilot runs are a
// warm-up: they do not count.
func measuredRuns(variant domain.ExperimentVariant) []domain.ExperimentTrial {
	return slices.DeleteFunc(slices.Clone(variant.Trials), func(trial domain.ExperimentTrial) bool {
		return trial.Pilot || trial.Status != domain.OperationSucceeded || trial.ResultArtifactID == ""
	})
}

// runs are the runs of one configuration that a question is about, already read.
type runs struct {
	configuration string
	read          []*recording
	// numbers are the runs read, as the page numbers them.
	numbers []int
	length  time.Duration
}

// runs picks one configuration, and one run of it when asked or when it is the one open.
func (t Toolbox) runs(ctx context.Context, experiment domain.Experiment, asked selection) (runs, error) {
	opened := domain.ExperimentTrial{}
	candidates, names := []domain.ExperimentVariant{}, []string{}
	for _, variant := range experiment.Variants {
		if len(measuredRuns(variant)) == 0 {
			continue
		}
		names = append(names, strconv.Quote(truncate(label(variant), 60)))
		if asked.Configuration != "" && !strings.EqualFold(label(variant), asked.Configuration) && !strings.EqualFold(variant.Name, asked.Configuration) {
			continue
		}
		for _, trial := range measuredRuns(variant) {
			if trial.ID != "" && trial.ID == t.page.Run && asked.Configuration == "" {
				candidates, opened = []domain.ExperimentVariant{variant}, trial
			}
		}
		if opened.ID == "" {
			candidates = append(candidates, variant)
		}
	}
	switch {
	case len(names) == 0:
		return runs{}, invalidArguments("It has no results yet.")
	case len(candidates) != 1:
		return runs{}, invalidArguments("Say which configuration: " + strings.Join(names[:min(len(names), 20)], ", ") + ".")
	}
	chosen := measuredRuns(candidates[0])
	if asked.Run == 0 && opened.ID != "" {
		asked.Run = opened.Position
	}
	if asked.Run != 0 {
		numbers := []string{}
		for _, trial := range chosen {
			numbers = append(numbers, strconv.Itoa(trial.Position))
		}
		chosen = slices.DeleteFunc(chosen, func(trial domain.ExperimentTrial) bool { return trial.Position != asked.Run })
		if len(chosen) == 0 {
			return runs{}, invalidArguments("There are results only of these runs: " + strings.Join(numbers, ", ") + ".")
		}
	}
	chosen = chosen[:min(len(chosen), runsRead)]
	result := runs{configuration: truncate(label(candidates[0]), nameLimit)}
	ids := []string{}
	for _, trial := range chosen {
		ids = append(ids, trial.ResultArtifactID)
		result.numbers = append(result.numbers, trial.Position)
	}
	read, err := t.recordings(ctx, ids)
	if err != nil {
		return runs{}, err
	}
	if len(read) == 0 {
		return runs{}, errors.New("none of the results could be read")
	}
	result.read, result.length = read, longest(read)
	return result, nil
}

func longest(read []*recording) time.Duration {
	length := time.Duration(0)
	for _, run := range read {
		length = max(length, run.length)
	}
	return length
}
