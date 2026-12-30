// Package distill turns a section of a saved conversation into memories.
//
// Lookups and changes go to the mem4j server. A trial only records the changes.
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
	// Generation and RulesVersion describe the saved copy that was read.
	Generation   string
	RulesVersion int
}

type Status string

const (
	StatusRunning Status = "running"
	StatusOK      Status = "ok"
	StatusError   Status = "error"
)

// Run is the record of one section, saved as run.json.
type Run struct {
	Mode      string               `json:"mode"`
	Harness   conversation.Harness `json:"harness"`
	SessionID string               `json:"sessionId"`
	WorkDirs  []string             `json:"workDirs"`
	Section   Section              `json:"section"`
	// The next run compares these with the conversation to continue from here.
	LastPromptID string `json:"lastPromptId,omitempty"`
	ItemsHash    string `json:"itemsHash"` // items from the first one to Section.LastItem
	Generation   string `json:"generation,omitempty"`
	RulesVersion int    `json:"rulesVersion,omitempty"`

	Model            string      `json:"model"`
	Effort           string      `json:"effort"`
	InstructionsHash string      `json:"instructionsHash"`
	StartedAt        time.Time   `json:"startedAt"`
	FinishedAt       *time.Time  `json:"finishedAt,omitempty"`
	Status           Status      `json:"status"`
	Error            string      `json:"error,omitempty"`
	Note             string      `json:"note,omitempty"` // why the model was not called
	CostUSD          float64     `json:"costUsd"`
	ModelCalls       []ModelCall `json:"modelCalls"`
	ToolCalls        []ToolCall  `json:"toolCalls"`
	Report           string      `json:"report,omitempty"`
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

type ChangeStatus string

const (
	ChangePending     ChangeStatus = "pending"     // sent, but the run ended before the answer
	ChangeOK          ChangeStatus = "ok"          // saved, or recorded in a trial
	ChangeFailed      ChangeStatus = "failed"      // refused, so nothing was saved
	ChangeUnconfirmed ChangeStatus = "unconfirmed" // may have been saved
)

// Change has no Before for a new memory and no After for a deleted one.
type Change struct {
	Status          ChangeStatus `json:"status"`
	Tool            string       `json:"tool"`
	Reason          string       `json:"reason"`
	EvidencePrompts []int        `json:"evidencePrompts"`
	Before          *Snapshot    `json:"before"`
	After           *Snapshot    `json:"after"`
	AfterError      string       `json:"afterError,omitempty"` // why After is missing
}

// newRun starts the record of a section.
func newRun(conv Conversation, section Section) (Run, error) {
	done := conv.Items[:section.LastItem]
	hash, err := itemsHash(done)
	if err != nil {
		return Run{}, err
	}
	return Run{
		Mode: liveMode, Harness: conv.Harness, SessionID: conv.SessionID, WorkDirs: conv.WorkDirs, Section: section,
		LastPromptID: lastPromptID(done), ItemsHash: hash, Generation: conv.Generation, RulesVersion: conv.RulesVersion,
		StartedAt: time.Now().UTC(), Status: StatusRunning, ModelCalls: []ModelCall{}, ToolCalls: []ToolCall{},
	}, nil
}

// Skipped records that everything up to the last item counts as distilled,
// although the model was not called.
func Skipped(conv Conversation, note string) (Run, error) {
	section := Section{LastItem: len(conv.Items)}
	if section.LastItem > 0 {
		section.LastPrompt = conv.Items[section.LastItem-1].Prompt
	}
	run, err := newRun(conv, section)
	if err != nil {
		return Run{}, err
	}
	run.Status, run.Note, run.FinishedAt = StatusOK, note, &run.StartedAt
	return run, nil
}

// Failed records an error that happened before the model could be called.
func Failed(conv Conversation, cause error) (Run, error) {
	run, err := newRun(conv, Section{})
	if err != nil {
		return Run{}, err
	}
	run.Status, run.Error, run.FinishedAt = StatusError, cause.Error(), &run.StartedAt
	return run, nil
}

// SessionDir is the folder of a session below the folder of all records.
func SessionDir(harness conversation.Harness, sessionID string) string {
	return string(harness) + "/" + sessionID
}

// Dir is the folder of the record. Its name sorts by start time and has no
// colons, which Windows does not allow.
func (r Run) Dir() string {
	return SessionDir(r.Harness, r.SessionID) + "/" + r.StartedAt.Format("20060102T150405.000Z")
}

// Changes returns every change that was saved or may have been.
func (r Run) Changes() []Change {
	var changes []Change
	for _, call := range r.ToolCalls {
		if call.Change != nil && call.Change.Status != ChangeFailed {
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
