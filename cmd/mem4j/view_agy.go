package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

type agyTranscriptLine struct {
	StepIndex       int    `json:"step_index"`
	Source          string `json:"source"`
	Type            string `json:"type"`
	CreatedAt       string `json:"created_at"`
	Content         string `json:"content"`
	Model           string `json:"model"`
	InputTokens     int    `json:"input_tokens"`
	CacheReadTokens int    `json:"cache_read_tokens"`
	OutputTokens    int    `json:"output_tokens"`
}

func agyInjectID(stepIndex int) string {
	return "agy-step-" + strconv.Itoa(stepIndex)
}

func agyUserRequestText(content string) string {
	s := strings.TrimSpace(content)
	s = strings.TrimPrefix(s, "<USER_REQUEST>")
	if i := strings.LastIndex(s, "</USER_REQUEST>"); i >= 0 {
		s = s[:i]
	} else if i := strings.LastIndex(s, "<ADDITIONAL_METADATA>"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// agyMem4jSystemMessage returns the mem4j body of an SDK system message,
// starting at the mem4j header and without the SDK wrapper. The header decides
// the hook event because agy labels post-compaction session reloads as
// PreInvocation.
func agyMem4jSystemMessage(source, content string) (hookEvent, body string, ok bool) {
	if source != "SYSTEM_SDK" {
		return "", "", false
	}
	start, hookEvent := strings.Index(content, mem4jSessionContextHeader), "SessionStart"
	if p := strings.Index(content, mem4jPromptContextHeader); p >= 0 && (start < 0 || p < start) {
		start, hookEvent = p, "PreInvocation"
	}
	if start < 0 {
		return "", "", false
	}
	body = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(content[start:]), "</SYSTEM_MESSAGE>"))
	return hookEvent, body, body != ""
}

func (b *viewStateBuilder) ingestAgyTranscriptLine(line string) bool {
	var raw agyTranscriptLine
	if json.Unmarshal([]byte(line), &raw) != nil {
		return false
	}
	switch raw.Type {
	case "USER_INPUT":
		if raw.Source != "USER_EXPLICIT" {
			return false
		}
		b.prompts = append(b.prompts, viewPrompt{
			Turn:      len(b.prompts) + 1,
			Timestamp: raw.CreatedAt,
			Text:      truncatePromptPreview(agyUserRequestText(raw.Content), 160),
			Kind:      "user",
		})
		b.noteTime(raw.CreatedAt)
		return true
	case "PLANNER_RESPONSE":
		prevModel, prevStart, prevLast := b.model, b.startedAt, b.lastAt
		if m := strings.TrimSpace(raw.Model); m != "" {
			b.model = m
		}
		b.noteTime(raw.CreatedAt)
		tok := viewTokens{Input: raw.InputTokens, CacheRead: raw.CacheReadTokens, Output: raw.OutputTokens}
		if tok.isZero() {
			return b.model != prevModel || b.startedAt != prevStart || b.lastAt != prevLast
		}
		var costPtr *float64
		if c, ok := estimateCostUSD(raw.Model, tok, false); ok {
			costPtr = &c
		}
		b.addItem(viewItem{
			Turn:      len(b.prompts),
			Timestamp: raw.CreatedAt,
			Badge:     "main",
			Mode:      "sync",
			Category:  "main",
			Event:     "assistant",
			Message:   formatTokenSummary(tok),
			Tokens:    &tok,
			CostUSD:   costPtr,
		})
		return true
	case "CHECKPOINT":
		b.addItem(viewItem{
			Turn:      len(b.prompts),
			Timestamp: raw.CreatedAt,
			Badge:     "hook",
			Mode:      "sync",
			Event:     "agy-checkpoint",
			Message:   "compaction checkpoint",
		})
		return true
	case "SYSTEM_MESSAGE":
		hookEvent, body, ok := agyMem4jSystemMessage(raw.Source, raw.Content)
		if !ok {
			return false
		}
		if full, ok := b.agyFullBodies[raw.StepIndex]; ok {
			body = full
			delete(b.agyFullBodies, raw.StepIndex)
		}
		if !b.recordInjectAttachment(agyInjectID(raw.StepIndex), hookEvent, raw.CreatedAt, body, false) {
			return false
		}
		idx := len(b.attachments) - 1
		b.attachments[idx].Turn = -1
		b.agyStepAttach[raw.StepIndex] = idx
		return true
	}
	return false
}

// ingestAgyFullTranscriptLine reads the untruncated body of a mem4j system
// message from transcript_full.jsonl. It updates an attachment the compact
// transcript already recorded, or keeps the body until that line arrives.
func (b *viewStateBuilder) ingestAgyFullTranscriptLine(line string) bool {
	if !strings.Contains(line, "SYSTEM_MESSAGE") {
		return false
	}
	var raw agyTranscriptLine
	if json.Unmarshal([]byte(line), &raw) != nil || raw.Type != "SYSTEM_MESSAGE" {
		return false
	}
	_, body, ok := agyMem4jSystemMessage(raw.Source, raw.Content)
	if !ok {
		return false
	}
	idx, attached := b.agyStepAttach[raw.StepIndex]
	if !attached {
		b.agyFullBodies[raw.StepIndex] = body
		return false
	}
	id := agyInjectID(raw.StepIndex)
	if b.injectBodies[id] == body {
		return false
	}
	b.injectBodies[id] = body
	b.attachments[idx].BodyLen = utf8.RuneCountInString(body)
	return true
}
