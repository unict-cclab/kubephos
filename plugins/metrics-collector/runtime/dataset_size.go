package metricscollector

import (
	"context"
	"encoding/json"
	"slices"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/pluginio"
	"kubephos.dev/kubephos/internal/plugins"
)

func (p Plugin) Execute(ctx context.Context, step domain.PlanStep, log plugins.Logger) (json.RawMessage, error) {
	raw, err := p.collect(ctx, step, log)
	if err != nil {
		return nil, err
	}
	return fitDataset(raw, pluginio.MaxOutputBytes, log)
}

// fitDataset leaves out the memory requests and limits of a dataset that would not fit the
// output limit: they are optional, and a long run must not be lost because of them.
func fitDataset(raw json.RawMessage, limit int, log plugins.Logger) (json.RawMessage, error) {
	// The limit also covers the newline that ends the plugin's output.
	if len(raw) < limit {
		return raw, nil
	}
	var value result
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	spec := &value.Dataset.Spec
	spec.Series = slices.DeleteFunc(spec.Series, func(series metricSeries) bool {
		return series.Metric == "memory.request_bytes" || series.Metric == "memory.limit_bytes"
	})
	spec.Metrics = buildCatalog(spec.Metrics, spec.Series)
	spec.Summary = summarizeSeries(spec.Series)
	if err := log("warning", "Memory requests and limits were left out: with them the dataset exceeds the size limit."); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}
