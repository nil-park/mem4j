package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/nil-park/mem4j/internal/query"
)

const (
	recentTurnCount                     = 3
	maxTurnUserRunes                    = 2000
	maxTurnAssistantRunes               = 2000
	nonUserPromptReasonPeer             = "peer_prompt"
	nonUserPromptReasonTaskNotification = "task_notification"
	peerPromptTranscriptPreamble        = "Another Claude session sent a message:"
)

func nonUserPromptReason(prompt string) string {
	trimmed := strings.TrimSpace(prompt)
	if (strings.HasPrefix(trimmed, "<cross-session-message ") || strings.HasPrefix(trimmed, "<cross-session-message>")) &&
		strings.HasSuffix(trimmed, "</cross-session-message>") {
		return nonUserPromptReasonPeer
	}
	if strings.HasPrefix(trimmed, "<task-notification>") && strings.HasSuffix(trimmed, "</task-notification>") {
		return nonUserPromptReasonTaskNotification
	}
	return ""
}

func isNonUserTranscriptPrompt(text string) bool {
	if nonUserPromptReason(text) != "" {
		return true
	}
	trimmed := strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(trimmed, peerPromptTranscriptPreamble); ok {
		return nonUserPromptReason(rest) == nonUserPromptReasonPeer
	}
	return false
}

// Claude Code records "!" bash-mode commands and their output as user messages,
// but they fire no UserPromptSubmit hook and are not turn prompts.
func isBashModeTranscriptText(trimmed string) bool {
	return strings.HasPrefix(trimmed, "<bash-input>") ||
		strings.HasPrefix(trimmed, "<bash-stdout>") ||
		strings.HasPrefix(trimmed, "<bash-stderr>")
}

func isExcludedUserPromptText(text string) bool {
	trimmed := strings.TrimLeft(text, " \t\r\n")
	return strings.HasPrefix(trimmed, "<local-command-") ||
		strings.HasPrefix(trimmed, "<command-name>") ||
		isBashModeTranscriptText(trimmed) ||
		strings.HasPrefix(trimmed, "[Request interrupted by user") ||
		isNonUserTranscriptPrompt(text)
}

type transcriptPromptEntry struct {
	Type             string
	Operation        string
	IsSidechain      bool
	IsMeta           bool
	IsCompactSummary bool
	Content          json.RawMessage
	MessageContent   json.RawMessage
	HasMessage       bool
}

// classifyTranscriptPrompt returns the prompt text when the transcript entry
// counts as a user-typed turn prompt. The conversation upload and the prompt
// recall turn extractor share this rule so turn counting stays aligned.
func classifyTranscriptPrompt(e transcriptPromptEntry) (text string, ok bool) {
	if e.Type == "queue-operation" && e.Operation == "remove" {
		t := extractJSONString(e.Content)
		if strings.TrimSpace(t) == "" || isNonUserTranscriptPrompt(t) {
			return "", false
		}
		return t, true
	}
	if e.Type == "user" && !e.IsCompactSummary && !e.IsSidechain && !e.IsMeta && e.HasMessage {
		t, isToolOnly := extractUserPromptText(e.MessageContent)
		if isToolOnly || strings.TrimSpace(t) == "" {
			return "", false
		}
		if isExcludedUserPromptText(t) {
			return "", false
		}
		return t, true
	}
	return "", false
}

func extractJSONString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func extractUserPromptText(raw json.RawMessage) (string, bool) {
	if s := extractJSONString(raw); s != "" {
		return s, false
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil || len(blocks) == 0 {
		return "", false
	}
	allToolResults := true
	var parts []string
	for _, blk := range blocks {
		if blk.Type != "tool_result" {
			allToolResults = false
		}
		if blk.Type == "text" && strings.TrimSpace(blk.Text) != "" {
			parts = append(parts, blk.Text)
		}
	}
	if allToolResults {
		return "", true
	}
	return strings.Join(parts, " "), false
}

func extractAssistantTextBlocks(raw json.RawMessage) string {
	if s := strings.TrimSpace(extractJSONString(raw)); s != "" {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil || len(blocks) == 0 {
		return ""
	}
	var parts []string
	for _, blk := range blocks {
		if blk.Type == "text" {
			if t := strings.TrimSpace(blk.Text); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func truncateHeadRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

func truncateTailRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[len(runes)-maxRunes:])
}

func extractRecentTranscriptTurns(path, currentPrompt string) ([]query.Turn, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	const ringCap = recentTurnCount + 1
	turns := make([]query.Turn, 0, ringCap)

	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var raw struct {
				Type             string          `json:"type"`
				Operation        string          `json:"operation"`
				IsSidechain      bool            `json:"isSidechain"`
				IsMeta           bool            `json:"isMeta"`
				IsCompactSummary bool            `json:"isCompactSummary"`
				Content          json.RawMessage `json:"content"`
				Message          *struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(trimmed, &raw) == nil {
				var msgContent json.RawMessage
				if raw.Message != nil {
					msgContent = raw.Message.Content
				}
				if text, ok := classifyTranscriptPrompt(transcriptPromptEntry{
					Type:             raw.Type,
					Operation:        raw.Operation,
					IsSidechain:      raw.IsSidechain,
					IsMeta:           raw.IsMeta,
					IsCompactSummary: raw.IsCompactSummary,
					Content:          raw.Content,
					MessageContent:   msgContent,
					HasMessage:       raw.Message != nil,
				}); ok {
					turn := query.Turn{
						User: truncateHeadRunes(strings.TrimSpace(text), maxTurnUserRunes),
					}
					if len(turns) == ringCap {
						copy(turns, turns[1:])
						turns[ringCap-1] = turn
					} else {
						turns = append(turns, turn)
					}
				} else if raw.Type == "assistant" && !raw.IsSidechain && raw.Message != nil && len(turns) > 0 {
					if text := extractAssistantTextBlocks(raw.Message.Content); text != "" {
						cur := &turns[len(turns)-1]
						if cur.Assistant == "" {
							cur.Assistant = text
						} else {
							cur.Assistant += "\n" + text
						}
						cur.Assistant = truncateTailRunes(cur.Assistant, maxTurnAssistantRunes)
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}

	curPrompt := truncateHeadRunes(strings.TrimSpace(currentPrompt), maxTurnUserRunes)
	if len(turns) > 0 && curPrompt != "" && turns[len(turns)-1].User == curPrompt {
		turns = turns[:len(turns)-1]
	}
	if len(turns) > recentTurnCount {
		turns = turns[len(turns)-recentTurnCount:]
	}
	return turns, nil
}
