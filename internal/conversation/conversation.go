// Package conversation defines the conversation text that the CLI extracts from
// harness transcripts and the server stores for distillation.
package conversation

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

type Harness string

const (
	Claude Harness = "claude"
	Codex  Harness = "codex"
	Agy    Harness = "agy"
)

func (h Harness) Valid() bool {
	return h == Claude || h == Codex || h == Agy
}

var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

// ValidSessionID keeps object names from leaving the folder of the harness.
func ValidSessionID(id string) bool { return sessionIDPattern.MatchString(id) }

// Metadata keys of a saved conversation.
const (
	PromptsMetaKey      = "prompts"
	WorkDirsMetaKey     = "workDirs" // a JSON array
	RulesVersionMetaKey = "rulesVersion"
)

// ObjectPrefix is the folder of all conversations in the bucket.
const ObjectPrefix = "transcripts/"

const objectSuffix = ".jsonl.gz"

// ObjectName is where a conversation is saved in the bucket.
func ObjectName(harness Harness, sessionID string) string {
	return ObjectPrefix + string(harness) + "/" + sessionID + objectSuffix
}

// ParseObjectName reverses ObjectName.
func ParseObjectName(name string) (harness Harness, sessionID string, ok bool) {
	rest, inFolder := strings.CutPrefix(name, ObjectPrefix)
	rest, hasSuffix := strings.CutSuffix(rest, objectSuffix)
	folder, sessionID, _ := strings.Cut(rest, "/")
	harness = Harness(folder)
	return harness, sessionID, inFolder && hasSuffix && harness.Valid() && ValidSessionID(sessionID)
}

type Kind string

const (
	KindPrompt     Kind = "prompt"
	KindAssistant  Kind = "assistant"
	KindToolCall   Kind = "tool_call"
	KindToolResult Kind = "tool_result"
	KindShell      Kind = "shell"        // a "!" command that the user ran, or its output
	KindMessage    Kind = "message"      // sent by another session
	KindNotice     Kind = "notification" // a background task ended
)

// RulesVersion must go up when a change to the extraction rules can lower the
// prompt count of an unchanged transcript. The server otherwise refuses it.
const RulesVersion = 1

// Item is one JSON line. Items keep the order of the transcript, because the
// times in Claude Code transcripts are not in order.
type Item struct {
	// Prompt is the number of the latest user prompt, or 0 before the first one.
	Prompt int    `json:"prompt"`
	Kind   Kind   `json:"kind"`
	Time   string `json:"time,omitempty"`
	// ID identifies a prompt in the transcript. Unlike Prompt, it does not
	// change with the extraction rules.
	ID     string `json:"id,omitempty"`
	Tool   string `json:"tool,omitempty"`
	CallID string `json:"callId,omitempty"`
	Text   string `json:"text"`
}

// Conversation numbers the prompts as items are added.
type Conversation struct {
	Items   []Item
	Prompts int
}

func (c *Conversation) Add(item Item) {
	if item.Kind == KindPrompt {
		c.Prompts++
	}
	item.Prompt = c.Prompts
	c.Items = append(c.Items, item)
}

// Encode returns gzip-compressed JSON Lines.
func (c *Conversation) Encode() ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	enc := json.NewEncoder(zw)
	enc.SetEscapeHTML(false)
	for _, item := range c.Items {
		if err := enc.Encode(item); err != nil {
			return nil, fmt.Errorf("encode conversation: %w", err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("compress conversation: %w", err)
	}
	return buf.Bytes(), nil
}

// Decode reads the items that Encode wrote.
func Decode(r io.Reader) ([]Item, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("decompress conversation: %w", err)
	}
	defer zr.Close()
	var items []Item
	for dec := json.NewDecoder(zr); ; {
		var item Item
		err := dec.Decode(&item)
		if errors.Is(err, io.EOF) {
			return items, nil
		}
		if err != nil {
			return nil, fmt.Errorf("decode conversation item %d: %w", len(items)+1, err)
		}
		items = append(items, item)
	}
}
