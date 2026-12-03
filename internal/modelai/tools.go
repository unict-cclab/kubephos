package modelai

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Tool is a function the model may ask to call, described by a JSON Schema of its arguments.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// MarshalJSON writes the tool in the form of the OpenAI chat API.
func (t Tool) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Parameters}})
}

// ToolCall is the model asking to call a tool, with its arguments as a JSON text.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall names the tool and carries its arguments.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// toolCallDelta is a piece of a tool call in a streamed answer: the first piece carries the
// id and name, the following ones more of the arguments.
type toolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// maxToolCalls bounds the calls of one answer, so a confused model cannot ask for thousands.
const maxToolCalls = 16

// toolCalls puts the streamed pieces back together, by their index.
type toolCalls map[int]*ToolCall

func (calls toolCalls) add(deltas []toolCallDelta) {
	for _, delta := range deltas {
		call, ok := calls[delta.Index]
		if !ok {
			call = &ToolCall{Type: "function"}
			calls[delta.Index] = call
		}
		if delta.ID != "" {
			call.ID = delta.ID
		}
		call.Function.Name += delta.Function.Name
		call.Function.Arguments += delta.Function.Arguments
	}
}

// complete returns the calls in order. Services that leave out the id get one, since each
// tool result must name the call it answers.
func (calls toolCalls) complete() ([]ToolCall, error) {
	if len(calls) > maxToolCalls {
		return nil, errors.New("The model asked for too many tools at once.")
	}
	indexes := make([]int, 0, len(calls))
	for index := range calls {
		indexes = append(indexes, index)
	}
	slices.Sort(indexes)
	result := make([]ToolCall, 0, len(calls))
	for position, index := range indexes {
		call := *calls[index]
		if call.Function.Name == "" {
			return nil, errors.New("The model asked for a tool without naming it.")
		}
		if call.ID == "" {
			call.ID = fmt.Sprintf("call_%d", position+1)
		}
		result = append(result, call)
	}
	return result, nil
}
