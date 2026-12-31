package main

import (
	"encoding/json"
	"strings"
)

type codexTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type codexRolloutLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Payload   struct {
		ParentThreadID  string `json:"parent_thread_id"`
		Type            string `json:"type"`
		Role            string `json:"role"`
		TurnAttribution struct {
			TurnTrigger string `json:"turn_trigger"`
		} `json:"turn_attribution"`
		Item struct {
			ID      string           `json:"id"`
			Type    string           `json:"type"`
			Content []codexTextBlock `json:"content"`
		} `json:"item"`
		Content []codexTextBlock `json:"content"`
	} `json:"payload"`
}

func parseCodexRolloutLine(line []byte) (codexRolloutLine, bool) {
	var raw codexRolloutLine
	return raw, json.Unmarshal(line, &raw) == nil
}

// codexPromptTracker decides which UserMessage items count as prompts, so the
// prompt hook and the uploaded conversation always agree. Turns started by
// `codex queue` carry peer messages and are skipped; files before 0.177 record
// no turn trigger at all.
type codexPromptTracker struct {
	turnTrigger   string
	turnStartedAt string
	turnHasPrompt bool
}

type codexPrompt struct {
	Timestamp string
	Text      string
}

func (t *codexPromptTracker) observe(raw *codexRolloutLine) (codexPrompt, bool) {
	if raw.Type != "event_msg" {
		return codexPrompt{}, false
	}
	switch raw.Payload.Type {
	case "task_started":
		t.turnTrigger = raw.Payload.TurnAttribution.TurnTrigger
		t.turnStartedAt = raw.Timestamp
		t.turnHasPrompt = false
	case "item_completed":
		if raw.Payload.Item.Type != "UserMessage" || !t.isUserTurn() {
			return codexPrompt{}, false
		}
		text := codexJoinText(raw.Payload.Item.Content, "text")
		if strings.TrimSpace(text) == "" {
			return codexPrompt{}, false
		}
		// The first prompt of a turn takes the turn start time, because Codex
		// writes the SessionStart injection of a resumed session just before
		// the UserMessage. Steering messages keep their own time.
		prompt := codexPrompt{Timestamp: raw.Timestamp, Text: text}
		if !t.turnHasPrompt && t.turnStartedAt != "" {
			prompt.Timestamp = t.turnStartedAt
		}
		t.turnHasPrompt = true
		return prompt, true
	}
	return codexPrompt{}, false
}

func (t *codexPromptTracker) isUserTurn() bool {
	return t.turnTrigger == "" || t.turnTrigger == "user"
}

func codexJoinText(blocks []codexTextBlock, blockType string) string {
	var parts []string
	for _, blk := range blocks {
		if blk.Type == blockType && strings.TrimSpace(blk.Text) != "" {
			parts = append(parts, blk.Text)
		}
	}
	return strings.Join(parts, " ")
}
