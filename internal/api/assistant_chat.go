package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/angelo"
	"kubephos.dev/kubephos/internal/angelo/mcp"
	"kubephos.dev/kubephos/internal/modelai"
	"kubephos.dev/kubephos/internal/storage"
)

const (
	assistantChatPath    = "/api/v1/assistant/chat"
	assistantTurns       = 40
	assistantTurnLength  = 8000
	assistantAnswerLimit = 5 * time.Minute
	// A model that reasons thinks before every answer and every lookup, on a CPU too.
	assistantReasoningLimit = 15 * time.Minute
	// assistantToolRounds bounds how many times Angelo looks something up before answering.
	assistantToolRounds = 5
)

// assistantChat streams Angelo's answer to a conversation, one JSON object per line:
// {"delta": "…"} for each piece, {"tool": "…"} when Angelo looks something up, and
// {"error": "…"} if the answer cannot be completed. Each user has one answer at a time, so
// a local model is not flooded. With reasoning, a model that can think does so before it
// answers, and has longer to do it.
func (s *Server) assistantChat(w http.ResponseWriter, r *http.Request) {
	user := requestUser(r)
	if !s.assistantAllowed(w, r, user) {
		return
	}
	var input struct {
		Messages  []modelai.Message `json:"messages"`
		Reasoning bool              `json:"reasoning"`
		// Page is the page of results the person has open.
		Page mcp.Page `json:"page"`
	}
	if decodeJSON(r, &input) != nil || !validConversation(input.Messages) {
		writeError(w, 422, "invalid_conversation", "The conversation is invalid. Start a new one.")
		return
	}
	connection, err := s.store.AssistantConnection(r.Context())
	if errors.Is(err, storage.ErrNotFound) || err == nil && !connection.Enabled {
		writeError(w, 409, "assistant_unavailable", "Angelo is not connected to a model server.")
		return
	}
	if err != nil {
		writeError(w, 500, "database_error", "Could not load the assistant settings.")
		return
	}
	endpoint, err := s.assistantEndpoint(r.Context(), connection)
	if err != nil {
		writeError(w, 409, "assistant_unavailable", "Angelo’s AI server is not ready.")
		return
	}
	if _, busy := s.assistantAnswers.LoadOrStore(user.ID, true); busy {
		writeError(w, 429, "assistant_busy", "Angelo is still answering your previous message.")
		return
	}
	defer s.assistantAnswers.Delete(user.ID)

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)
	encoder := json.NewEncoder(w)
	send := func(line map[string]any) error {
		if err := encoder.Encode(line); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}
	limit, tooLong := assistantAnswerLimit, "The model took too long to answer."
	if input.Reasoning {
		limit, tooLong = assistantReasoningLimit, "The model took too long to answer. Turn reasoning off for a faster answer."
	}
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()
	// Angelo knows whom it talks to, and tells that person only of what they may see.
	data := assistantData{s: s, user: user, request: r}
	person := angelo.Person{Name: user.Username, Administrator: data.Administrator()}
	tools, opened := mcp.NewToolbox(data, &s.assistantRecordings).Open(ctx, input.Page)
	// The answer links to the charts of the experiment it was read from.
	tools = tools.OnRead(func(source mcp.Source) { _ = send(map[string]any{"about": source}) })
	conversation := assistantConversation(person, opened, input.Messages, input.Reasoning)
	err = s.answer(ctx, endpoint, connection.Model, modelai.SamplingFor(connection.Model, input.Reasoning), conversation, tools, send)
	switch {
	case err == nil, r.Context().Err() != nil:
		// Done, or the user stopped the answer.
	case errors.Is(err, context.DeadlineExceeded):
		_ = send(map[string]any{"error": tooLong})
	default:
		_ = send(map[string]any{"error": err.Error()})
	}
}

// assistantConversation is what the model reads: its instructions with the open page, then the
// conversation. What changes with each question comes last, so that a model server which keeps
// what it already read has little left to read.
func assistantConversation(person angelo.Person, opened string, messages []modelai.Message, reasoning bool) []modelai.Message {
	instructions := angelo.Instructions(person)
	if opened != "" {
		instructions += "\n\n" + opened
	}
	instructions += "\n\n" + angelo.ReasoningSwitch(reasoning)
	conversation := append([]modelai.Message{{Role: "system", Content: instructions}}, messages...)
	question := &conversation[len(conversation)-1]
	question.Content = mcp.WithGuide(question.Content, person.Administrator, opened != "")
	return conversation
}

// answer lets the model look things up with its tools until it answers. Each round streams
// what the model writes; when it asks for tools, they run and their results go back to it.
// The last round offers no tools, so the model has to answer with what it found.
func (s *Server) answer(ctx context.Context, endpoint modelai.Endpoint, model string, sampling modelai.Sampling, conversation []modelai.Message, tools mcp.Toolbox, send func(map[string]any) error) error {
	for round := 0; ; round++ {
		offered := tools.Definitions()
		if round == assistantToolRounds {
			offered = nil
		}
		var written strings.Builder
		calls, err := s.modelServer.Chat(ctx, endpoint, model, sampling, conversation, offered, func(piece string) error {
			written.WriteString(piece)
			return send(map[string]any{"delta": piece})
		})
		if err != nil || len(calls) == 0 {
			return err
		}
		// What the model wrote before looking something up stays a paragraph of its own.
		if written.Len() > 0 {
			if err := send(map[string]any{"delta": "\n\n"}); err != nil {
				return err
			}
		}
		conversation = append(conversation, modelai.Message{Role: "assistant", Content: written.String(), ToolCalls: calls})
		for _, call := range calls {
			if err := send(map[string]any{"tool": tools.Activity(call.Function.Name)}); err != nil {
				return err
			}
			result := tools.Call(ctx, call.Function.Name, call.Function.Arguments)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			conversation = append(conversation, modelai.Message{Role: "tool", ToolCallID: call.ID, Content: result})
		}
	}
}

// validConversation accepts user and assistant turns that end with a question. Tool calls
// and their results happen only on the server, within one answer.
func validConversation(messages []modelai.Message) bool {
	if len(messages) == 0 || len(messages) > assistantTurns || messages[len(messages)-1].Role != "user" {
		return false
	}
	for _, message := range messages {
		content := strings.TrimSpace(message.Content)
		if message.Role != "user" && message.Role != "assistant" || content == "" || len(content) > assistantTurnLength || len(message.ToolCalls) > 0 || message.ToolCallID != "" {
			return false
		}
	}
	return true
}
