package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/recalllog"
)

// recall is one hook run with the records that it left.
type recall struct {
	ID       string        `json:"id"`
	Time     time.Time     `json:"time"`
	Query    *recallRecord `json:"query,omitempty"`
	Decision *recallRecord `json:"decision,omitempty"`
	Inject   *recallRecord `json:"inject,omitempty"`
	// InConversation is false for a prompt that the conversation does not have.
	InConversation bool `json:"inConversation"`
	// Pending means that the conversation was not saved since the recall.
	Pending bool `json:"pending"`
}

type recallRecord struct {
	Time     time.Time `json:"time"`
	RecallID string    `json:"-"`
	Message  string    `json:"-"`
	Failed   bool      `json:"failed"`

	Model     string            `json:"model,omitempty"`
	Ms        float64           `json:"ms,omitempty"`
	Tokens    *recalllog.Tokens `json:"tokens,omitempty"`
	CostUSD   float64           `json:"costUsd,omitempty"`
	Threshold float64           `json:"threshold,omitempty"`

	HookEvent           string  `json:"hookEvent,omitempty"`
	DurationMs          float64 `json:"durationMs,omitempty"`
	PromptID            string  `json:"-"`
	Cancelled           bool    `json:"cancelled,omitempty"`
	InstructionsOmitted bool    `json:"instructionsOmitted,omitempty"`
	// CutFile holds the whole text when the harness cut it.
	CutFile       string `json:"cutFile,omitempty"`
	CutFileOpened bool   `json:"cutFileOpened,omitempty"`

	// Body is nil when it could not be decrypted.
	Body *recalllog.Body `json:"body"`
}

// groupRecalls joins the records of each hook run. The entries are in ascending
// order of time, and a record that was sent twice counts once.
func (s *Server) groupRecalls(entries []logEntry, items []conversation.Item, savedAt time.Time) []*recall {
	prompts := map[string]bool{}
	for _, item := range items {
		if item.Kind == conversation.KindPrompt && item.ID != "" {
			prompts[item.ID] = true
		}
	}
	byID := map[string]*recall{}
	var recalls []*recall
	unreadable := 0
	var lastErr error
	for _, entry := range entries {
		record, err := s.readRecord(entry)
		if err != nil {
			unreadable, lastErr = unreadable+1, err
		}
		if record == nil {
			continue
		}
		r := byID[record.RecallID]
		if r == nil {
			r = &recall{ID: record.RecallID, Time: record.Time}
			byID[r.ID] = r
			recalls = append(recalls, r)
		}
		var slot **recallRecord
		switch record.Message {
		case recalllog.Query:
			slot = &r.Query
		case recalllog.Decision:
			slot = &r.Decision
		case recalllog.Inject:
			slot = &r.Inject
		}
		if *slot != nil {
			continue
		}
		*slot = record
		if record.Message == recalllog.Inject {
			record.CutFileOpened = record.CutFile != "" && isFileOpened(items, record.CutFile)
			r.InConversation = prompts[record.PromptID]
		}
	}
	for _, r := range recalls {
		r.Pending = r.Inject == nil && r.Time.After(savedAt)
	}
	if unreadable > 0 {
		s.Logger.Warn("some recall records could not be read", "count", unreadable, "lastError", lastErr)
	}
	return recalls
}

// readRecord still returns the plain fields when it cannot decrypt the body.
func (s *Server) readRecord(entry logEntry) (*recallRecord, error) {
	var payload struct {
		recallRecord
		RecallID, Message, PromptID string
		Body                        string `json:"body"`
	}
	if err := json.Unmarshal(entry.JSONPayload, &payload); err != nil {
		return nil, fmt.Errorf("decode recall record: %w", err)
	}
	if !recalllog.ValidID(payload.RecallID) {
		return nil, errors.New("recall record has no valid ID")
	}
	switch payload.Message {
	case recalllog.Query, recalllog.Decision, recalllog.Inject:
	default:
		return nil, fmt.Errorf("unknown recall record %q", payload.Message)
	}
	record := payload.recallRecord
	record.Time, record.RecallID, record.Message, record.PromptID = entry.Timestamp, payload.RecallID, payload.Message, payload.PromptID
	body, err := s.Cipher.Open(payload.Message, payload.RecallID, payload.Body)
	if err != nil {
		return &record, err
	}
	record.Body = &body
	return &record, nil
}

func isFileOpened(items []conversation.Item, name string) bool {
	for _, item := range items {
		if item.Kind == conversation.KindToolCall && strings.Contains(item.Text, name) {
			return true
		}
	}
	return false
}
