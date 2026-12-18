package modelai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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

func TestChatOffersToolsAndReassemblesTheCallsItStreams(t *testing.T) {
	var request struct {
		Temperature float64 `json:"temperature"`
		TopP        float64 `json:"top_p"`
		TopK        int     `json:"top_k"`
		Template    struct {
			Thinking *bool `json:"enable_thinking"`
		} `json:"chat_template_kwargs"`
		Tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name       string          `json:"name"`
				Parameters json.RawMessage `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		for _, chunk := range []string{
			`{"choices":[{"delta":{"content":"Let me check."}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_x","function":{"name":"list_experiments","arguments":"{\"lim"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"it\":5}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"name":"search_guide","arguments":"{}"}}]}}]}`,
		} {
			_, _ = w.Write([]byte("data: " + chunk + "\n\n"))
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()
	written := ""
	tools := []Tool{{Name: "list_experiments", Description: "List experiments.", Parameters: json.RawMessage(`{"type":"object"}`)}}
	calls, err := Client{}.Chat(context.Background(), Endpoint{BaseURL: server.URL}, "qwen3-8b", SamplingFor("qwen3-8b", false), []Message{{Role: "user", Content: "Hi"}}, tools, func(piece string) error { written += piece; return nil })
	if err != nil || written != "Let me check." {
		t.Fatalf("answer: %q %v", written, err)
	}
	if request.Temperature != 0.7 || request.TopP != 0.8 || request.TopK != 20 || request.Template.Thinking == nil || *request.Template.Thinking {
		t.Fatalf("sampling: %+v", request)
	}
	if len(request.Tools) != 1 || request.Tools[0].Type != "function" || request.Tools[0].Function.Name != "list_experiments" || string(request.Tools[0].Function.Parameters) != `{"type":"object"}` {
		t.Fatalf("tools offered: %+v", request.Tools)
	}
	want := []ToolCall{{ID: "call_x", Type: "function", Function: FunctionCall{Name: "list_experiments", Arguments: `{"limit":5}`}}, {ID: "call_2", Type: "function", Function: FunctionCall{Name: "search_guide", Arguments: "{}"}}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls: %+v", calls)
	}
}

// Servers that send the thinking apart, under either name, get it written as the model would.
func TestThinkingSentApartIsWrittenBetweenThinkTags(t *testing.T) {
	for _, field := range []string{"reasoning_content", "reasoning"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, chunk := range []string{
				`{"choices":[{"delta":{"` + field + `":"The user"}}]}`,
				`{"choices":[{"delta":{"` + field + `":" asks who I am."}}]}`,
				`{"choices":[{"delta":{"content":"I am Angelo."}}]}`,
			} {
				_, _ = w.Write([]byte("data: " + chunk + "\n\n"))
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		}))
		written := ""
		_, err := Client{}.Chat(context.Background(), Endpoint{BaseURL: server.URL}, "qwen3-8b", SamplingFor("qwen3-8b", true), []Message{{Role: "user", Content: "Hi"}}, nil, func(piece string) error { written += piece; return nil })
		server.Close()
		if err != nil || written != "<think>The user asks who I am.</think>I am Angelo." {
			t.Fatalf("%s: %q %v", field, written, err)
		}
	}
}

func TestQwen4ThinksOnlyWhenAskedWithItsOwnSampling(t *testing.T) {
	if quick := SamplingFor("qwen4-35b-a3b", false); quick.Thinking || quick.Temperature != 0.7 || quick.TopP != 0.8 || quick.PresencePenalty != 1.5 {
		t.Fatalf("without reasoning: %+v", quick)
	}
	if thorough := SamplingFor("qwen4-35b-a3b", true); !thorough.Thinking || thorough.Temperature != 1.0 || thorough.TopP != 0.95 {
		t.Fatalf("with reasoning: %+v", thorough)
	}
	if qwen3 := SamplingFor("qwen3-8b", false); qwen3.Thinking || qwen3.PresencePenalty != 0 || qwen3.Temperature != 0.7 {
		t.Fatalf("Qwen 3 without reasoning: %+v", qwen3)
	}
}

// LM Studio switches Gemma 4's thinking by the reasoning effort alone; other models do not get one.
func TestGemma4ThinksOnlyWhenAskedThroughTheReasoningEffort(t *testing.T) {
	for _, test := range []struct {
		model     string
		reasoning bool
		effort    any
	}{
		{"google/gemma-4-12b", false, "none"},
		{"google/gemma-4-12b", true, "medium"},
		{"gemma4:12b", false, "none"},
		{"gemma-3-4b", false, nil},
		{"qwen3-8b", false, nil},
	} {
		var request map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&request)
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		}))
		_, err := Client{}.Chat(context.Background(), Endpoint{BaseURL: server.URL}, test.model, SamplingFor(test.model, test.reasoning), []Message{{Role: "user", Content: "Hi"}}, nil, func(string) error { return nil })
		server.Close()
		if err != nil || request["reasoning_effort"] != test.effort {
			t.Fatalf("%s, reasoning %t: effort %v, %v", test.model, test.reasoning, request["reasoning_effort"], err)
		}
	}
}
