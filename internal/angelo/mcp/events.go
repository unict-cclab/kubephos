package mcp

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"
)

const (
	latencyEvents = 5
	failureEvents = 2
	restartEvents = 2
	scalingEvents = 4
	resizeEvents  = 2
	// failingPercent is from when failed requests are worth telling.
	failingPercent = 1
)

// event is something that happened in a run, from one moment to another. The larger its
// weight, the more it matters among those of its kind.
type event struct {
	window
	text   string
	weight float64
}

// events tell what happened in a window of a run and when, in the order it happened: the
// most important latency problems, failures, restarts and changes of the pods. They keep the
// short peaks that the means of a timeline hide.
func (r *recording) events(w window) []string {
	names := servicesOf([]*recording{r})
	found := slices.Concat(
		foremost(r.slowdowns(w, names), latencyEvents),
		foremost(r.failures(w), failureEvents),
		foremost(r.restarts(w, names), restartEvents),
		foremost(r.changes(w, names, "deployment.ready_replicas", 1, "pods", difference), scalingEvents),
		foremost(r.changes(w, names, podOf+"cpu.limit_cores", millicores, "millicores of CPU limit per pod", ratio), resizeEvents),
	)
	slices.SortStableFunc(found, func(a, b event) int { return cmp.Compare(a.from, b.from) })
	texts := []string{}
	for _, item := range found {
		texts = append(texts, item.when()+": "+item.text)
	}
	return texts
}

func (e event) when() string {
	if clock(e.from) == clock(e.to) {
		return clock(e.from)
	}
	return e.String()
}

func foremost(found []event, limit int) []event {
	slices.SortStableFunc(found, func(a, b event) int { return cmp.Compare(b.weight, a.weight) })
	return found[:min(len(found), limit)]
}

// lull is how long something may pause and still be the same event.
func (r *recording) lull(w window) time.Duration { return max(4*r.step, (w.to-w.from)/60) }

func (r *recording) at(index int) time.Duration { return r.first + time.Duration(index)*r.step }

// spans are the parts of a window where a curve is above a threshold.
func (r *recording) spans(curve []float64, w window, threshold float64) []window {
	from, to := r.steps(w)
	found := []window{}
	for index := from; index < min(to, len(curve)); index++ {
		if !(curve[index] > threshold) {
			continue
		}
		at := r.at(index)
		if last := len(found) - 1; last >= 0 && at-found[last].to <= r.lull(w) {
			found[last].to = min(at+r.step, w.to)
		} else {
			found = append(found, window{at, min(at+r.step, w.to)})
		}
	}
	return found
}

func (r *recording) slowdowns(w window, services []string) []event {
	threshold, over := r.objective, "the objective"
	if threshold <= 0 {
		// Without an objective, slow is relative to the run itself.
		from, to := r.steps(r.whole())
		all := part{r.load, from, to}.values("load.p95_response_time")
		if len(all) == 0 {
			return nil
		}
		slices.Sort(all)
		usual := all[len(all)/2]
		threshold, over = 2*usual, fmt.Sprintf("twice its usual %v ms", round(usual))
	}
	found := []event{}
	for _, span := range r.spans(r.load["load.p95_response_time"], w, threshold) {
		from, to := r.steps(span)
		values := part{r.load, from, to}.values("load.p95_response_time")
		weight := 0.0
		for _, value := range values {
			weight += max(0, value-threshold)
		}
		text := fmt.Sprintf("P95 over %s, up to %v ms", over, round(slices.Max(values)))
		if names, measured := slowed([]*recording{r}, services, span, w); len(names) > 0 {
			text += fmt.Sprintf("; slowed most: %s, P95 %v ms (usually %v)%s", names[0], round(measured[0]["p95Ms"]), round(measured[0]["usualP95Ms"]), r.podsDuring(names[0], span))
		}
		// The first time is always told, however short.
		if len(found) == 0 {
			weight = math.Inf(1)
		}
		found = append(found, event{span, text, weight})
	}
	return found
}

// podsDuring tells the pods of a service during an event, and when it got more.
func (r *recording) podsDuring(service string, w window) string {
	for _, move := range r.moves(r.services[service]["deployment.ready_replicas"], w) {
		if move.after > move.before {
			return fmt.Sprintf(", pods %v → %v at %s", move.before, move.after, event{window: move.window}.when())
		}
	}
	from, to := r.steps(w)
	pods := part{r.services[service], from, to}.values("deployment.ready_replicas")
	if len(pods) == 0 || slices.Min(pods) != slices.Max(pods) {
		return ""
	}
	return fmt.Sprintf(", pods stayed %v", pods[0])
}

func (r *recording) failures(w window) []event {
	found := []event{}
	curve := r.load["load.failure_percentage"]
	for _, span := range r.spans(curve, w, failingPercent) {
		from, to := r.steps(span)
		highest := slices.Max(part{r.load, from, to}.values("load.failure_percentage"))
		found = append(found, event{span, fmt.Sprintf("failed requests up to %v %%", round(highest)), highest})
	}
	return found
}

func (r *recording) restarts(w window, services []string) []event {
	found := []event{}
	for _, name := range services {
		for _, span := range r.spans(r.services[name]["pod.restarts"], w, 0) {
			from, to := r.steps(span)
			count := 0.0
			for _, value := range (part{r.services[name], from, to}).values("pod.restarts") {
				count += value
			}
			found = append(found, event{span, fmt.Sprintf("%s: %v pod restarts", name, count), count})
		}
	}
	return found
}

// move is a curve going up or down, in one or more steps in a row.
type move struct {
	window
	before, after float64
}

func (r *recording) moves(curve []float64, w window) []move {
	from, to := r.steps(w)
	found, previous := []move{}, math.NaN()
	for index := from; index < min(to, len(curve)); index++ {
		value := curve[index]
		if math.IsNaN(value) {
			continue
		}
		if !math.IsNaN(previous) && value != previous {
			at := r.at(index)
			last := len(found) - 1
			if last >= 0 && at-found[last].to <= r.lull(w) && (value > previous) == (found[last].after > found[last].before) {
				found[last].to, found[last].after = at, value
			} else {
				found = append(found, move{window{at, at}, previous, value})
			}
		}
		previous = value
	}
	return found
}

func difference(m move) float64 { return math.Abs(m.after - m.before) }

func ratio(m move) float64 { return math.Abs(math.Log(m.after / m.before)) }

// changes are the largest move of each service: more of the same one would hide the others.
func (r *recording) changes(w window, services []string, metric string, scale float64, what string, size func(move) float64) []event {
	found := []event{}
	for _, name := range services {
		moves := r.moves(r.services[name][metric], w)
		if len(moves) == 0 {
			continue
		}
		largest := slices.MaxFunc(moves, func(a, b move) int { return cmp.Compare(size(a), size(b)) })
		found = append(found, event{largest.window, fmt.Sprintf("%s: %v → %v %s", name, round(largest.before*scale), round(largest.after*scale), what), size(largest)})
	}
	return found
}
