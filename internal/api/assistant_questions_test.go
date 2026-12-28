package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"kubephos.dev/kubephos/internal/angelo"
	"kubephos.dev/kubephos/internal/angelo/mcp"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/modelai"
)

// TestAngeloAnswersTheUsualQuestions asks a real model the usual questions about a run, to see
// what a change does to its answers and to their speed. It runs only when it is given a model
// server and a dataset, as exported from the results page:
//
//	ANGELO_SERVER=http://host:1234/v1 ANGELO_MODEL=qwen3-8b ANGELO_DATASET=/path/dataset.json \
//	  go test ./internal/api -run UsualQuestions -v -timeout 30m
//
// ANGELO_KEY is the key of the server, if it has one. A model does not always answer the same:
// compare several runs before trusting a small difference.
func TestAngeloAnswersTheUsualQuestions(t *testing.T) {
	endpoint, model := modelai.Endpoint{BaseURL: os.Getenv("ANGELO_SERVER"), APIKey: os.Getenv("ANGELO_KEY")}, os.Getenv("ANGELO_MODEL")
	if endpoint.BaseURL == "" || model == "" || os.Getenv("ANGELO_DATASET") == "" {
		t.Skip("needs ANGELO_SERVER, ANGELO_MODEL and ANGELO_DATASET")
	}
	raw, err := os.ReadFile(os.Getenv("ANGELO_DATASET"))
	if err != nil {
		t.Fatal(err)
	}
	person := angelo.Person{Name: "tester"}
	tools, opened := mcp.NewToolbox(oneRun{raw: raw}, &mcp.Recordings{}).Open(context.Background(), mcp.Page{Experiment: "exp", Run: "run"})
	var results struct {
		Configurations []struct {
			Figures     map[string]float64
			WorstMoment struct {
				Interval string
				Services struct{ Rows [][]any } `json:"servicesThatSlowedTheMost"`
			}
			TopErrors []struct{ Endpoint string }
			Events    []string
		}
	}
	if err := json.Unmarshal([]byte(tools.Call(context.Background(), "get_experiment_results", "{}")), &results); err != nil || opened == "" || len(results.Configurations) != 1 {
		t.Fatalf("the dataset could not be read: %v", err)
	}
	run := results.Configurations[0]
	figure := func(name string) string { return strconv.FormatFloat(run.Figures[name], 'f', -1, 64) }
	worst, _, _ := strings.Cut(run.WorstMoment.Interval, "–")
	wrongEndpoint, firstSlow := "", ""
	if len(run.TopErrors) > 0 {
		wrongEndpoint = run.TopErrors[0].Endpoint
	}
	for _, event := range run.Events {
		if when, _, _ := strings.Cut(event, "–"); firstSlow == "" && strings.Contains(event, "P95 over") {
			firstSlow = when
		}
	}
	// What a service did in a part of the run is not on the page: it has to be looked up.
	service, serviceP95 := "frontend", ""
	if rows := run.WorstMoment.Services.Rows; len(rows) > 0 {
		service = fmt.Sprint(rows[0][0])
	}
	var part struct {
		Services struct {
			Columns []string
			Rows    [][]any
		}
	}
	_ = json.Unmarshal([]byte(tools.Call(context.Background(), "get_service_results", `{"service":"`+service+`","from":"0:00","to":"10:00"}`)), &part)
	if at := slices.Index(part.Services.Columns, "p95Ms"); at >= 0 && len(part.Services.Rows) == 1 {
		serviceP95 = fmt.Sprint(part.Services.Rows[0][at])
	}

	// Each question goes on with the conversation, unless it starts a new one.
	conversation := []modelai.Message{}
	for _, item := range []struct {
		question string
		fresh    bool
		want     []string
	}{
		{"Summarise this run", true, []string{figure("requestsPerSecond"), figure("p95Ms")}},
		{"Qual è il punto più debole?", false, []string{worst}},
		{"Quanti riavvii ci sono stati?", false, []string{figure("podRestarts")}},
		{"Quanti pod al minimo e al massimo?", false, []string{figure("podsMin"), figure("podsMax")}},
		{"Quale errore è stato il più frequente?", false, []string{wrongEndpoint}},
		{"Quando ha superato l’obiettivo di latenza la prima volta?", true, []string{firstSlow}},
		{"Quanta CPU è stata usata rispetto a quella riservata?", false, []string{figure("cpuUsedCores")}},
		{"Qual è stato il P95 di " + service + " tra 0:00 e 10:00?", false, []string{serviceP95}},
		{"Quanto disco è stato usato?", false, []string{"non"}},
		{"Che cos’è un operator di Kubernetes?", true, []string{"KubePhos"}},
		{"Come creo una configurazione con un autoscaler?", true, []string{"Configurations", "Add autoscaler"}},
	} {
		if item.fresh {
			conversation = nil
		}
		conversation = append(conversation, modelai.Message{Role: "user", Content: item.question})
		read := &lastRequest{}
		s := &Server{modelServer: modelai.Client{HTTP: &http.Client{Transport: read}}}
		var answer strings.Builder
		began, first, lookups := time.Now(), time.Duration(0), 0
		err := s.answer(context.Background(), endpoint, model, modelai.SamplingFor(model, false), assistantConversation(person, opened, conversation, false), tools, func(line map[string]any) error {
			if line["tool"] != nil {
				lookups++
			}
			if piece, ok := line["delta"].(string); ok {
				if first == 0 {
					first = time.Since(began)
				}
				answer.WriteString(piece)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s\nfirst word %.1f s, whole answer %.1f s, %d lookups, figures it was not given: %v\n%s\n", item.question, first.Seconds(), time.Since(began).Seconds(), lookups, unknownFigures(answer.String(), read.told), answer.String())
		for _, want := range item.want {
			if !strings.Contains(strings.ReplaceAll(answer.String(), ",", "."), want) && !strings.Contains(answer.String(), want) {
				t.Errorf("%s: the answer does not say %q", item.question, want)
			}
		}
		conversation = append(conversation, modelai.Message{Role: "assistant", Content: answer.String()})
	}
}

// oneRun is an experiment with a single run, that of a dataset.
type oneRun struct {
	mcp.Data
	raw []byte
}

func (d oneRun) Administrator() bool { return false }

func (d oneRun) Experiment(context.Context, string) (domain.Experiment, error) {
	return domain.Experiment{ID: "exp", Name: "Usual questions", Status: "succeeded", Variants: []domain.ExperimentVariant{
		{Name: "tested", Trials: []domain.ExperimentTrial{{ID: "run", Position: 1, Status: "succeeded", ResultArtifactID: "dataset"}}}}}, nil
}

func (d oneRun) Experiments(ctx context.Context, _ int) ([]domain.Experiment, error) {
	experiment, err := d.Experiment(ctx, "")
	return []domain.Experiment{experiment}, err
}

func (d oneRun) Configurations(context.Context) ([]domain.ExperimentConfiguration, error) {
	return nil, nil
}
func (d oneRun) Comparisons(context.Context) ([]domain.ResultComparison, error) { return nil, nil }
func (d oneRun) Clusters(context.Context) ([]mcp.Cluster, error)                { return nil, nil }
func (d oneRun) Dataset(context.Context, string) ([]byte, error)                { return d.raw, nil }

// lastRequest keeps what the model was last given to read, without its own answers.
type lastRequest struct{ told string }

func (l *lastRequest) RoundTrip(request *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, err
	}
	var asked struct{ Messages []modelai.Message }
	if err := json.Unmarshal(raw, &asked); err != nil {
		return nil, err
	}
	l.told = ""
	for _, message := range asked.Messages {
		if message.Role != "assistant" {
			l.told += message.Content + "\n"
		}
	}
	request.Body = io.NopCloser(bytes.NewReader(raw))
	return http.DefaultTransport.RoundTrip(request)
}

var (
	momentText = regexp.MustCompile(`\d+:\d\d(:\d\d)?`)
	listNumber = regexp.MustCompile(`(?m)^\s*\d+\. `)
	figureText = regexp.MustCompile(`\d+(?:[.,]\d+)?`)
)

// unknownFigures are the figures of an answer that are not among what the model read, not
// even rounded. It is a hint for who reads the answers: one worked out correctly is here too.
func unknownFigures(answer, given string) []string {
	known := []float64{}
	for _, text := range figureText.FindAllString(given, -1) {
		value, _ := strconv.ParseFloat(strings.ReplaceAll(text, ",", "."), 64)
		known = append(known, value)
	}
	unknown := []string{}
	for _, text := range figureText.FindAllString(listNumber.ReplaceAllString(momentText.ReplaceAllString(answer, ""), ""), -1) {
		text = strings.ReplaceAll(text, ",", ".")
		_, decimals, _ := strings.Cut(text, ".")
		if !slices.ContainsFunc(known, func(value float64) bool { return fmt.Sprintf("%.*f", len(decimals), value) == text }) {
			unknown = append(unknown, text)
		}
	}
	return unknown
}

func TestFiguresTheModelWasNotGiven(t *testing.T) {
	if found := unknownFigures("1. P95 337,5 ms, about 338, at 1:02:30, not 412.", `{"p95Ms":337.5}`); !slices.Equal(found, []string{"412"}) {
		t.Fatalf("unknown: %v", found)
	}
}
