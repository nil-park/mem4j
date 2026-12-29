package main

import (
	"encoding/json"
	"strings"

	"github.com/nil-park/mem4j/internal/conversation"
)

type claudeContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

func extractClaudeConversation(path string) (*conversation.Conversation, error) {
	conv := &conversation.Conversation{}
	err := eachTranscriptLine(path, func(line []byte) error {
		var raw struct {
			Type             string          `json:"type"`
			UUID             string          `json:"uuid"`
			Timestamp        string          `json:"timestamp"`
			Operation        string          `json:"operation"`
			IsSidechain      bool            `json:"isSidechain"`
			IsMeta           bool            `json:"isMeta"`
			IsCompactSummary bool            `json:"isCompactSummary"`
			Content          json.RawMessage `json:"content"`
			Message          *struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &raw) != nil || raw.IsSidechain || raw.IsCompactSummary {
			return nil
		}
		entry := transcriptPromptEntry{Type: raw.Type, Operation: raw.Operation, IsMeta: raw.IsMeta, Content: raw.Content}
		if raw.Message != nil {
			entry.HasMessage, entry.MessageContent = true, raw.Message.Content
		}
		if text, _, ok := classifyTranscriptPrompt(entry); ok {
			id := raw.UUID
			if id == "" {
				id = raw.Timestamp // Queued prompts have no ID.
			}
			conv.Add(conversation.Item{Kind: conversation.KindPrompt, Time: raw.Timestamp, ID: id, Text: text})
			return nil
		}
		if raw.Type == "queue-operation" && raw.Operation == "remove" {
			addClaudeNonPrompt(conv, raw.Timestamp, extractJSONString(raw.Content))
			return nil
		}
		if raw.Message == nil || (raw.Type != "user" && raw.Type != "assistant") {
			return nil
		}
		if text := extractJSONString(raw.Message.Content); text != "" {
			if raw.Type == "assistant" {
				addText(conv, conversation.Item{Kind: conversation.KindAssistant, Time: raw.Timestamp, Text: text})
			} else {
				addClaudeNonPrompt(conv, raw.Timestamp, text)
			}
			return nil
		}
		var blocks []claudeContentBlock
		if json.Unmarshal(raw.Message.Content, &blocks) != nil {
			return nil
		}
		for _, blk := range blocks {
			switch blk.Type {
			case "text":
				if raw.Type == "assistant" {
					addText(conv, conversation.Item{Kind: conversation.KindAssistant, Time: raw.Timestamp, Text: blk.Text})
				} else {
					addClaudeNonPrompt(conv, raw.Timestamp, blk.Text)
				}
			case "tool_use":
				conv.Add(conversation.Item{Kind: conversation.KindToolCall, Time: raw.Timestamp, Tool: blk.Name, CallID: blk.ID, Text: string(blk.Input)})
			case "tool_result":
				conv.Add(conversation.Item{Kind: conversation.KindToolResult, Time: raw.Timestamp, CallID: blk.ToolUseID, Text: joinToolOutput(blk.Content)})
			}
		}
		return nil
	})
	return conv, err
}

// addClaudeNonPrompt keeps user entries that carry information although nobody
// typed them as a prompt. It drops the rest, such as skill bodies and slash commands.
func addClaudeNonPrompt(conv *conversation.Conversation, timestamp, text string) {
	trimmed := strings.TrimSpace(text)
	body := strings.TrimSpace(strings.TrimPrefix(trimmed, peerPromptTranscriptPreamble))
	item := conversation.Item{Time: timestamp, Text: trimmed}
	switch {
	case strings.HasPrefix(body, "<cross-session-message"):
		item.Kind, item.Text = conversation.KindMessage, body
	case strings.HasPrefix(trimmed, "<task-notification>"):
		item.Kind = conversation.KindNotice
	case isBashModeTranscriptText(trimmed):
		item.Kind = conversation.KindShell
	default:
		return
	}
	conv.Add(item)
}

// joinToolOutput reads tool output that is either a string or a list of blocks.
// Blocks without text, such as images, leave only their type.
func joinToolOutput(raw json.RawMessage) string {
	if s := extractJSONString(raw); s != "" {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, blk := range blocks {
		if blk.Text == "" && blk.Type != "" && blk.Type != "text" && blk.Type != "input_text" {
			blk.Text = "[" + blk.Type + "]"
		}
		parts = append(parts, blk.Text)
	}
	return strings.Join(parts, "\n")
}
