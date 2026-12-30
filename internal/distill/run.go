// Package distill turns a section of a saved conversation into memories.
//
// It only has a trial mode: lookups go to the mem4j server, and changes are
// recorded without being saved.
package distill

import (
	"encoding/json"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/openaiprice"
	"github.com/nil-park/mem4j/internal/siwc"
)

type Conversation struct {
	Harness   conversation.Harness
	SessionID string
	WorkDirs  []string
	Items     []conversation.Item
}

type Status string

const (
	StatusRunning Status = "running"
	StatusOK      Status = "ok"
	StatusError   Status = "error"
)

// Run is the record of one section, saved as run.json.
type Run struct {
	Mode       string               `json:"mode"`
	Harness    conversation.Harness `json:"harness"`
	SessionID  string               `json:"sessionId"`
	WorkDirs   []string             `json:"workDirs"`
	Section    Section              `json:"section"`
	Model      string               `json:"model"`
	Effort     string               `json:"effort"`
	StartedAt  time.Time            `json:"startedAt"`
	FinishedAt *time.Time           `json:"finishedAt,omitempty"`
	Status     Status               `json:"status"`
	Error      string               `json:"error,omitempty"`
	CostUSD    float64              `json:"costUsd"`
	ModelCalls []ModelCall          `json:"modelCalls"`
	ToolCalls  []ToolCall           `json:"toolCalls"`
	Report     string               `json:"report,omitempty"`
}

type ModelCall struct {
	DurationMs int64  `json:"durationMs"`
	Retries    int    `json:"retries,omitempty"`
	Tokens     Tokens `json:"tokens"`
	// CostUSD is an estimate at API rates. It is 0 for an unknown model.
	CostUSD float64 `json:"costUsd"`
	Text    string  `json:"text,omitempty"`
	Error   string  `json:"error,omitempty"`
}

// Tokens counts every input token once.
type Tokens struct {
	Input      int `json:"input"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
	Output     int `json:"output"`
}

type ToolCall struct {
	ModelCall  int             `json:"modelCall"` // counted from 1
	Tool       string          `json:"tool"`
	Arguments  json.RawMessage `json:"arguments"` // a string when the model wrote invalid JSON
	Output     string          `json:"output,omitempty"`
	Error      string          `json:"error,omitempty"`
	DurationMs int64           `json:"durationMs"`
	Change     *Change         `json:"change,omitempty"`
}

// Change has no Before for a new memory and no After for a deleted one.
type Change struct {
	Tool            string    `json:"tool"`
	Reason          string    `json:"reason"`
	EvidencePrompts []int     `json:"evidencePrompts"`
	Before          *Snapshot `json:"before"`
	After           *Snapshot `json:"after"`
}

func (r Run) Changes() []Change {
	var changes []Change
	for _, call := range r.ToolCalls {
		if call.Change != nil {
			changes = append(changes, *call.Change)
		}
	}
	return changes
}

func newModelCall(model string, usage siwc.ResponsesUsage, text string) ModelCall {
	call := ModelCall{Text: text, Tokens: Tokens{
		Input:     usage.InputTokens - usage.CachedTokens - usage.CacheWriteTokens,
		CacheRead: usage.CachedTokens, CacheWrite: usage.CacheWriteTokens, Output: usage.OutputTokens,
	}}
	if price, ok := openaiprice.Lookup(model, usage.InputTokens); ok {
		const cacheWriteRate = 1.25 // compared with ordinary input
		call.CostUSD = (float64(call.Tokens.Input)*price.InputPerM +
			float64(call.Tokens.CacheRead)*price.CacheReadPerM +
			float64(call.Tokens.CacheWrite)*price.InputPerM*cacheWriteRate +
			float64(call.Tokens.Output)*price.OutputPerM) / 1_000_000
	}
	return call
}
