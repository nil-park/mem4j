package main

import (
	"encoding/json"

	"github.com/nil-park/mem4j/internal/conversation"
)

func extractCodexConversation(path string) (*conversation.Conversation, error) {
	conv := &conversation.Conversation{}
	var tracker codexPromptTracker
	err := eachTranscriptLine(path, func(line []byte) error {
		raw, ok := parseCodexRolloutLine(line)
		if !ok {
			return nil
		}
		if prompt, ok := tracker.observe(&raw); ok {
			conv.Add(conversation.Item{Kind: conversation.KindPrompt, Time: prompt.Timestamp, ID: raw.Payload.Item.ID, Text: prompt.Text})
			return nil
		}
		switch raw.Type {
		case "session_meta":
			if raw.Payload.ParentThreadID != "" {
				return errSubagentTranscript
			}
		case "event_msg":
			if tracker.turnTrigger == "guardian_review" {
				return errSubagentTranscript
			}
			if raw.Payload.Type != "item_completed" {
				return nil
			}
			switch raw.Payload.Item.Type {
			case "AgentMessage":
				addText(conv, conversation.Item{Kind: conversation.KindAssistant, Time: raw.Timestamp, Text: codexJoinText(raw.Payload.Item.Content, "Text")})
			case "UserMessage":
				if tracker.turnTrigger == "queue" {
					addText(conv, conversation.Item{Kind: conversation.KindMessage, Time: raw.Timestamp, Text: codexJoinText(raw.Payload.Item.Content, "text")})
				}
			}
		case "response_item":
			addCodexToolItem(conv, raw.Timestamp, line)
		}
		return nil
	})
	return conv, err
}

func addCodexToolItem(conv *conversation.Conversation, timestamp string, line []byte) {
	var raw struct {
		Payload struct {
			Type      string          `json:"type"`
			CallID    string          `json:"call_id"`
			Name      string          `json:"name"`
			Input     string          `json:"input"`
			Arguments string          `json:"arguments"`
			Output    json.RawMessage `json:"output"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &raw) != nil {
		return
	}
	p := raw.Payload
	switch p.Type {
	case "custom_tool_call":
		conv.Add(conversation.Item{Kind: conversation.KindToolCall, Time: timestamp, Tool: p.Name, CallID: p.CallID, Text: p.Input})
	case "function_call":
		conv.Add(conversation.Item{Kind: conversation.KindToolCall, Time: timestamp, Tool: p.Name, CallID: p.CallID, Text: p.Arguments})
	case "custom_tool_call_output", "function_call_output":
		conv.Add(conversation.Item{Kind: conversation.KindToolResult, Time: timestamp, CallID: p.CallID, Text: joinToolOutput(p.Output)})
	}
}
