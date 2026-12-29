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
		ID              string `json:"id"`
		CWD             string `json:"cwd"`
		ParentThreadID  string `json:"parent_thread_id"`
		Model           string `json:"model"`
		Type            string `json:"type"`
		Role            string `json:"role"`
		ResponseID      string `json:"response_id"`
		TurnAttribution struct {
			TurnTrigger string `json:"turn_trigger"`
		} `json:"turn_attribution"`
		Item struct {
			ID      string           `json:"id"`
			Type    string           `json:"type"`
			Content []codexTextBlock `json:"content"`
		} `json:"item"`
		Content []codexTextBlock `json:"content"`
		Usage   *struct {
			InputTokens           int `json:"input_tokens"`
			CachedInputTokens     int `json:"cached_input_tokens"`
			CacheWriteInputTokens int `json:"cache_write_input_tokens"`
			OutputTokens          int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"payload"`
}

func parseCodexRolloutLine(line []byte) (codexRolloutLine, bool) {
	var raw codexRolloutLine
	return raw, json.Unmarshal(line, &raw) == nil
}

// codexPromptTracker decides which UserMessage items count as prompts, so the
// session list and the detail view always agree. Turns started by `codex
// queue` carry peer messages and are skipped; files before 0.177 record no
// turn trigger at all.
type codexPromptTracker struct {
	turnTrigger   string
	turnStartedAt string
	turnHasPrompt bool
}

type codexPrompt struct {
	Timestamp string
	Text      string
	Kind      string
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
		prompt := codexPrompt{Timestamp: raw.Timestamp, Text: text, Kind: "user"}
		if t.turnHasPrompt {
			prompt.Kind = "queued"
		} else if t.turnStartedAt != "" {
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

func codexMem4jInjection(raw *codexRolloutLine) (id, event, body string, ok bool) {
	p := &raw.Payload
	if raw.Type != "response_item" || p.Type != "message" || p.Role != "developer" || strings.TrimSpace(p.ID) == "" {
		return "", "", "", false
	}
	for _, blk := range p.Content {
		if blk.Type != "input_text" {
			continue
		}
		if strings.HasPrefix(blk.Text, mem4jSessionContextHeader) {
			return p.ID, "SessionStart", blk.Text, true
		}
		if strings.HasPrefix(blk.Text, mem4jPromptContextHeader) {
			return p.ID, "UserPromptSubmit", blk.Text, true
		}
	}
	return "", "", "", false
}

func (b *viewStateBuilder) ingestCodexTranscriptLine(line string) bool {
	raw, ok := parseCodexRolloutLine([]byte(line))
	if !ok {
		return false
	}
	prevModel, prevStart, prevLast := b.model, b.startedAt, b.lastAt
	b.noteTime(raw.Timestamp)
	changed := false
	switch raw.Type {
	case "session_meta":
		if b.cwd == "" {
			b.cwd = strings.TrimSpace(raw.Payload.CWD)
		}
	case "turn_context":
		if m := strings.TrimSpace(raw.Payload.Model); m != "" {
			b.codexTurnModel = m
			b.model = m
		}
	case "event_msg":
		if prompt, ok := b.codexPrompts.observe(&raw); ok {
			b.prompts = append(b.prompts, viewPrompt{
				Turn:      len(b.prompts) + 1,
				Timestamp: prompt.Timestamp,
				Text:      truncatePromptPreview(prompt.Text, 160),
				Kind:      prompt.Kind,
			})
			b.noteTime(prompt.Timestamp)
			changed = true
		}
	case "response_item":
		if id, event, body, ok := codexMem4jInjection(&raw); ok {
			if event == "SessionStart" || (b.codexPrompts.isUserTurn() && b.codexPrompts.turnHasPrompt) {
				if b.recordInjectAttachment(id, event, raw.Timestamp, body, false) {
					if event == "SessionStart" {
						b.attachments[len(b.attachments)-1].Turn = -1
					}
					changed = true
				}
			}
		}
	case "token_usage_record":
		changed = b.ingestCodexTokenUsage(&raw)
	case "compacted":
		b.addItem(viewItem{
			Turn:      len(b.prompts),
			Timestamp: raw.Timestamp,
			Badge:     "hook",
			Mode:      "sync",
			Event:     "codex-compacted",
			Message:   "compaction checkpoint",
		})
		changed = true
	}
	return changed || b.model != prevModel || b.startedAt != prevStart || b.lastAt != prevLast
}

func (b *viewStateBuilder) ingestCodexTokenUsage(raw *codexRolloutLine) bool {
	u := raw.Payload.Usage
	if u == nil {
		return false
	}
	if rid := strings.TrimSpace(raw.Payload.ResponseID); rid != "" {
		if b.seenMsgIDs[rid] {
			return false
		}
		b.seenMsgIDs[rid] = true
	}
	model := strings.TrimSpace(raw.Payload.Model)
	if model == "" {
		model = b.codexTurnModel
	}
	if model != "" {
		b.model = model
	}
	cacheRead := max(u.CachedInputTokens, 0)
	cacheWrite := max(u.CacheWriteInputTokens, 0)
	tok := viewTokens{
		Input:        max(u.InputTokens-cacheRead-cacheWrite, 0),
		CacheWrite5m: cacheWrite,
		CacheRead:    cacheRead,
		Output:       max(u.OutputTokens, 0),
	}
	if tok.isZero() {
		return false
	}
	var costPtr *float64
	if c, ok := estimateCostUSD(model, tok, false); ok {
		costPtr = &c
	}
	b.addItem(viewItem{
		Turn:      len(b.prompts),
		Timestamp: raw.Timestamp,
		Badge:     "main",
		Mode:      "sync",
		Category:  "main",
		Event:     "assistant",
		Message:   formatTokenSummary(tok),
		Tokens:    &tok,
		CostUSD:   costPtr,
	})
	return true
}

// alignCodexState gives each successful codex-session-start hook row the time
// of the mem4j injection it produced, pairing them in order. The hook log
// keeps only whole seconds, so its own time can fall into the previous turn.
func alignCodexState(prompts []viewPrompt, items []viewItem, attachments []viewInjectAttachment) ([]viewItem, []viewInjectAttachment) {
	paired := make([]viewItem, len(items))
	copy(paired, items)
	next := 0
	for i := range paired {
		if paired[i].Event != "codex-session-start" || paired[i].HookStatus != "ok" {
			continue
		}
		for next < len(attachments) && attachments[next].HookEvent != "SessionStart" {
			next++
		}
		if next == len(attachments) {
			break
		}
		paired[i].Timestamp = attachments[next].Timestamp
		next++
	}
	return alignByTimestamp(prompts, paired, attachments)
}
