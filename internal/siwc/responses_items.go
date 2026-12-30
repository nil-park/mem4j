package siwc

import (
	"encoding/json"
	"errors"
	"fmt"
)

// InputItem is an InputMessage, a FunctionCallOutput, or an OutputItem of an
// earlier response.
type InputItem interface{ inputItem() }

type InputMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// FunctionCallOutput answers the FunctionCall that has the same CallID.
type FunctionCallOutput struct {
	CallID string
	Output string
}

// OutputItem keeps the JSON that the API sent. Responses are not stored, so the
// next request must repeat every item, including encrypted reasoning.
type OutputItem struct {
	Type string
	raw  json.RawMessage
}

func (InputMessage) inputItem()       {}
func (FunctionCallOutput) inputItem() {}
func (OutputItem) inputItem()         {}

func (o FunctionCallOutput) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type   string `json:"type"`
		CallID string `json:"call_id"`
		Output string `json:"output"`
	}{"function_call_output", o.CallID, o.Output})
}

func (o OutputItem) MarshalJSON() ([]byte, error) {
	if len(o.raw) == 0 {
		return nil, errors.New("output item is empty")
	}
	return o.raw, nil
}

func (o *OutputItem) UnmarshalJSON(data []byte) error {
	var item struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &item); err != nil {
		return err
	}
	o.Type, o.raw = item.Type, append(json.RawMessage(nil), data...)
	return nil
}

// ToolNamespace groups functions. ChatGPT plan usage rejects functions that
// are not in a namespace.
type ToolNamespace struct {
	Name        string
	Description string
	Functions   []FunctionTool
}

type FunctionTool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	// Strict is always sent, because the API otherwise tries to rewrite the
	// schema so that optional parameters become required.
	Strict bool
}

func (n ToolNamespace) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type        string         `json:"type"`
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Tools       []FunctionTool `json:"tools"`
	}{"namespace", n.Name, n.Description, n.Functions})
}

func (f FunctionTool) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type        string          `json:"type"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
		Strict      bool            `json:"strict"`
	}{"function", f.Name, f.Description, f.Parameters, f.Strict})
}

type FunctionCall struct {
	CallID    string `json:"call_id"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON that the model wrote, so it can be invalid.
}

// FunctionCalls returns every call that the next request must answer.
func (r ResponsesResult) FunctionCalls() ([]FunctionCall, error) {
	var calls []FunctionCall
	for _, item := range r.Output {
		if item.Type != "function_call" {
			continue
		}
		var call FunctionCall
		if err := json.Unmarshal(item.raw, &call); err != nil {
			return nil, fmt.Errorf("parse function call: %w", err)
		}
		if call.CallID == "" || call.Name == "" {
			return nil, errors.New("function call has no call_id or name")
		}
		calls = append(calls, call)
	}
	return calls, nil
}

// text returns the text that the model wrote in a message item.
func (o OutputItem) text() string {
	var message struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(o.raw, &message) != nil {
		return "" // Other item types can use content differently.
	}
	var text string
	for _, part := range message.Content {
		if part.Type == "output_text" {
			text += part.Text
		}
	}
	return text
}
