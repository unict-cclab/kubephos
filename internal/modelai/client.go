// Package modelai talks to a model server through its OpenAI-compatible API under /v1:
// either one the administrator already runs, or the AI server KubePhos creates for Angelo.
// Its errors are written for the people who read them in KubePhos.
package modelai

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// DefaultURL is where a model server usually listens on its own machine.
const DefaultURL = "http://localhost:8080/v1"

// ValidURL accepts an absolute http or https address without credentials, query or fragment.
func ValidURL(raw string) bool {
	address, err := url.Parse(raw)
	return err == nil && (address.Scheme == "http" || address.Scheme == "https") && address.Host != "" && address.User == nil && address.RawQuery == "" && address.Fragment == ""
}

// Endpoint is where and how to reach a service. With a certificate fingerprint, the
// connection must use TLS 1.3 and present exactly that certificate: the AI servers KubePhos
// creates sign their own, and pinning it shuts out anyone in between.
type Endpoint struct {
	BaseURL           string
	APIKey            string
	CertificateSHA256 string
}

// Message is one turn of a conversation: system, user, assistant, or tool for the result
// of a tool the assistant called.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// Sampling is how the model picks each word of its answer among those it finds likely,
// and whether it thinks before answering.
type Sampling struct {
	Temperature     float64
	TopP            float64
	TopK            int
	PresencePenalty float64
	Thinking        bool
	// Effort is the OpenAI reasoning_effort to ask for, where the model needs it to switch
	// its thinking; empty leaves it out, as some services refuse it for other models.
	Effort string
}

// SamplingFor is the sampling the models of the AI server recommend with and without
// reasoning. Left to a server's warmer defaults, the small Qwen 3 builds drift into other
// languages in the middle of an answer, Chinese above all.
func SamplingFor(model string, reasoning bool) Sampling {
	if isGemma4(model) {
		// LM Studio, which often serves Gemma, ignores the chat template switch and follows
		// the effort alone.
		if reasoning {
			return Sampling{Temperature: 1.0, TopP: 0.95, TopK: 64, Thinking: true, Effort: "medium"}
		}
		return Sampling{Temperature: 1.0, TopP: 0.95, TopK: 64, Effort: "none"}
	}
	if strings.Contains(strings.ToLower(model), "qwen4") {
		if reasoning {
			return Sampling{Temperature: 1.0, TopP: 0.95, TopK: 20, Thinking: true}
		}
		return Sampling{Temperature: 0.7, TopP: 0.8, TopK: 20, PresencePenalty: 1.5}
	}
	if reasoning {
		return Sampling{Temperature: 0.6, TopP: 0.95, TopK: 20, Thinking: true}
	}
	return Sampling{Temperature: 0.7, TopP: 0.8, TopK: 20}
}

// isGemma4 recognizes Gemma 4 however its service names it, such as google/gemma-4-12b or
// gemma4:12b. Earlier Gemma models cannot think.
func isGemma4(model string) bool {
	return strings.Contains(strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToLower(model)), "gemma4")
}

// Client calls the service. Callers bound each call with its context: a model list takes
// seconds, an answer may stream for minutes.
type Client struct {
	HTTP *http.Client
}

// Models lists the models the service offers, sorted by name.
func (c Client) Models(ctx context.Context, endpoint Endpoint) ([]string, error) {
	response, err := c.send(ctx, http.MethodGet, endpoint, "/models", nil, "No OpenAI-compatible API answers at this address. Check that it ends with /v1.")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&body) != nil {
		return nil, errors.New("The service does not answer like an OpenAI-compatible model server. Check that the address ends with /v1.")
	}
	models := []string{}
	for _, model := range body.Data {
		if model.ID != "" {
			models = append(models, model.ID)
		}
	}
	slices.Sort(models)
	return models, nil
}

// Chat asks the model to continue the conversation and hands each piece of the answer to
// write as the service streams it. A reasoning model's thinking is written between <think>
// tags, whether the model writes them itself or the service sends the thinking apart, as
// reasoning_content or reasoning. With tools, the model may instead ask to call some of
// them: Chat returns those calls, for the caller to run and answer with tool messages.
func (c Client) Chat(ctx context.Context, endpoint Endpoint, model string, sampling Sampling, messages []Message, tools []Tool, write func(string) error) ([]ToolCall, error) {
	request := map[string]any{"model": model, "messages": messages, "stream": true, "temperature": sampling.Temperature, "top_p": sampling.TopP, "top_k": sampling.TopK,
		// Turns thinking on or off through the model's own chat template. Qwen 4 thinks at
		// length by default and ignores the /no_think of Qwen 3, which follows both.
		"chat_template_kwargs": map[string]any{"enable_thinking": sampling.Thinking}}
	if sampling.PresencePenalty > 0 {
		request["presence_penalty"] = sampling.PresencePenalty
	}
	if sampling.Effort != "" {
		request["reasoning_effort"] = sampling.Effort
	}
	if len(tools) > 0 {
		request["tools"] = tools
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	response, err := c.send(ctx, http.MethodPost, endpoint, "/chat/completions", body, "The service does not have the model "+model+" anymore. Choose another one in the Angelo settings.")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	calls := toolCalls{}
	answer := answerWriter{write: write}
	done := func() ([]ToolCall, error) {
		if err := answer.endThinking(); err != nil {
			return nil, err
		}
		return calls.complete()
	}
	// Server-sent events: one "data:" line per piece, then "data: [DONE]".
	lines := bufio.NewScanner(response.Body)
	lines.Buffer(make([]byte, 64<<10), 1<<20)
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data:")
		if !ok {
			continue
		}
		if data = strings.TrimSpace(data); data == "[DONE]" {
			return done()
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string          `json:"content"`
					ReasoningContent string          `json:"reasoning_content"`
					Reasoning        string          `json:"reasoning"`
					ToolCalls        []toolCallDelta `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			return nil, errors.New("The service sent an answer that could not be read.")
		}
		if chunk.Error != nil {
			return nil, fmt.Errorf("The model could not answer: %s", chunk.Error.Message)
		}
		for _, choice := range chunk.Choices {
			calls.add(choice.Delta.ToolCalls)
			if err := answer.thinking(choice.Delta.ReasoningContent + choice.Delta.Reasoning); err != nil {
				return nil, err
			}
			if err := answer.content(choice.Delta.Content); err != nil {
				return nil, err
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if lines.Err() != nil {
		return nil, errors.New("The connection to the service broke off before the answer was complete.")
	}
	return done()
}

// answerWriter writes the answer, with any thinking the service sends apart between <think>
// tags, as the model would write it itself.
type answerWriter struct {
	write func(string) error
	open  bool
}

func (a *answerWriter) thinking(text string) error {
	if text == "" {
		return nil
	}
	if !a.open {
		a.open = true
		text = "<think>" + text
	}
	return a.write(text)
}

func (a *answerWriter) content(text string) error {
	if text == "" {
		return nil
	}
	if err := a.endThinking(); err != nil {
		return err
	}
	return a.write(text)
}

func (a *answerWriter) endThinking() error {
	if !a.open {
		return nil
	}
	a.open = false
	return a.write("</think>")
}

// send makes a request and turns failures into explanations: notFound says what a 404
// means for this call.
func (c Client) send(ctx context.Context, method string, endpoint Endpoint, path string, body []byte, notFound string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(endpoint.BaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("Enter a valid service address.")
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if endpoint.APIKey != "" {
		request.Header.Set("Authorization", "Bearer "+endpoint.APIKey)
	}
	response, err := c.client(endpoint).Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, errCertificateMismatch) {
			return nil, errors.New("The AI server presented an unexpected certificate, so KubePhos refused to talk to it.")
		}
		return nil, errors.New("Could not reach the service. Check the address, and that the service is running and reachable from the KubePhos server.")
	}
	if response.StatusCode < 300 {
		return response, nil
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errors.New("The service rejected the API key.")
	case http.StatusNotFound:
		return nil, errors.New(notFound)
	}
	if message := serviceMessage(response.Body); message != "" {
		return nil, fmt.Errorf("The service answered with status %d: %s", response.StatusCode, message)
	}
	return nil, fmt.Errorf("The service answered with status %d.", response.StatusCode)
}

var errCertificateMismatch = errors.New("certificate does not match the pinned fingerprint")

// pinnedClients keeps one client per pinned certificate, so connections are reused.
var pinnedClients sync.Map

// client returns the HTTP client for an endpoint: the configured one, or for a pinned
// certificate one that accepts only TLS 1.3 connections presenting that certificate.
func (c Client) client(endpoint Endpoint) *http.Client {
	if endpoint.CertificateSHA256 == "" {
		if c.HTTP != nil {
			return c.HTTP
		}
		return http.DefaultClient
	}
	pinned := strings.ToLower(endpoint.CertificateSHA256)
	if client, ok := pinnedClients.Load(pinned); ok {
		return client.(*http.Client)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS13,
		// The chain is self-signed: the pin below is the verification.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || CertificateFingerprint(state.PeerCertificates[0].Raw) != pinned {
				return errCertificateMismatch
			}
			return nil
		},
	}
	client, _ := pinnedClients.LoadOrStore(pinned, &http.Client{Transport: transport})
	return client.(*http.Client)
}

// CertificateFingerprint is the SHA-256 of a certificate's DER encoding, in lowercase hex.
func CertificateFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// serviceMessage reads the explanation services put in their error body, in either the
// OpenAI form {"error":{"message":…}} or the plain {"error":"…"}.
func serviceMessage(body io.Reader) string {
	var failure struct {
		Error json.RawMessage `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(body, 64<<10)).Decode(&failure) != nil {
		return ""
	}
	var detailed struct {
		Message string `json:"message"`
	}
	var plain string
	switch {
	case json.Unmarshal(failure.Error, &detailed) == nil && detailed.Message != "":
		plain = detailed.Message
	case json.Unmarshal(failure.Error, &plain) != nil:
		return ""
	}
	if len(plain) > 300 {
		plain = plain[:300] + "…"
	}
	return plain
}
