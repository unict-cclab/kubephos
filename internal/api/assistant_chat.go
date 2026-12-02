package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/modelai"
	"kubephos.dev/kubephos/internal/storage"
)

// assistantPrompt tells the model who it is. Angelo does not read this instance's data
// yet, so it says so rather than inventing clusters or results.
const assistantPrompt = `You are Angelo, the assistant built into KubePhos. KubePhos provisions Kubernetes clusters on Proxmox, deploys applications on them, and runs performance experiments: it applies a load profile, compares schedulers, descheduling and autoscaling strategies, collects metrics, and analyses and compares the results.

You cannot see this KubePhos instance yet: not its clusters, configurations, experiments or results. When asked about them, say so plainly and point to where they are in KubePhos: Kubernetes clusters, Configurations, Runs and Comparisons. Never invent names, numbers or results.

Answer in the language of the question. Be concise and practical, and use Markdown for lists and code.`

const (
	assistantTurns       = 40
	assistantTurnLength  = 8000
	assistantAnswerLimit = 5 * time.Minute
)

// assistantChat streams Angelo's answer to a conversation, one JSON object per line:
// {"delta": "…"} for each piece, {"error": "…"} if the answer cannot be completed. Each
// user has one answer at a time, so a local model is not flooded.
func (s *Server) assistantChat(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Messages []modelai.Message `json:"messages"`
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
	user := requestUser(r).ID
	if _, busy := s.assistantAnswers.LoadOrStore(user, true); busy {
		writeError(w, 429, "assistant_busy", "Angelo is still answering your previous message.")
		return
	}
	defer s.assistantAnswers.Delete(user)

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)
	encoder := json.NewEncoder(w)
	send := func(line map[string]string) error {
		if err := encoder.Encode(line); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), assistantAnswerLimit)
	defer cancel()
	conversation := append([]modelai.Message{{Role: "system", Content: assistantPrompt}}, input.Messages...)
	err = s.modelServer.Chat(ctx, endpoint, connection.Model, conversation, func(piece string) error {
		return send(map[string]string{"delta": piece})
	})
	switch {
	case err == nil, r.Context().Err() != nil:
		// Done, or the user stopped the answer.
	case errors.Is(err, context.DeadlineExceeded):
		_ = send(map[string]string{"error": "The model took too long to answer."})
	default:
		_ = send(map[string]string{"error": err.Error()})
	}
}

// validConversation accepts alternating user and assistant turns that end with a question.
func validConversation(messages []modelai.Message) bool {
	if len(messages) == 0 || len(messages) > assistantTurns || messages[len(messages)-1].Role != "user" {
		return false
	}
	for _, message := range messages {
		content := strings.TrimSpace(message.Content)
		if message.Role != "user" && message.Role != "assistant" || content == "" || len(content) > assistantTurnLength {
			return false
		}
	}
	return true
}
