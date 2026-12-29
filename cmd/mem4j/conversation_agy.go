package main

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/nil-park/mem4j/internal/conversation"
)

func extractAgyConversation(path string) (*conversation.Conversation, error) {
	conv := &conversation.Conversation{}
	err := eachTranscriptLine(path, func(line []byte) error {
		var raw struct {
			agyTranscriptLine
			Error     string `json:"error"`
			ToolCalls []struct {
				Name string          `json:"name"`
				Args json.RawMessage `json:"args"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(line, &raw) != nil {
			return nil
		}
		switch raw.Type {
		case "USER_INPUT":
			if raw.Source == "USER_EXPLICIT" {
				addText(conv, conversation.Item{Kind: conversation.KindPrompt, Time: raw.CreatedAt, ID: strconv.Itoa(raw.StepIndex), Text: agyUserRequestText(raw.Content)})
			}
		case "SYSTEM_MESSAGE":
			// Hook injections come from SYSTEM_SDK instead.
			if start := strings.Index(raw.Content, "[Message]"); raw.Source == "SYSTEM" && start >= 0 {
				text := strings.TrimSuffix(strings.TrimSpace(raw.Content[start:]), "</SYSTEM_MESSAGE>")
				conv.Add(conversation.Item{Kind: conversation.KindMessage, Time: raw.CreatedAt, Text: strings.TrimSpace(text)})
			}
		case "PLANNER_RESPONSE":
			addText(conv, conversation.Item{Kind: conversation.KindAssistant, Time: raw.CreatedAt, Text: raw.Content})
			for _, call := range raw.ToolCalls {
				conv.Add(conversation.Item{Kind: conversation.KindToolCall, Time: raw.CreatedAt, Tool: call.Name, Text: string(call.Args)})
			}
		case "GENERIC":
			text := raw.Content
			if raw.Error != "" {
				text = strings.TrimSpace(text + "\n" + raw.Error)
			}
			addText(conv, conversation.Item{Kind: conversation.KindToolResult, Time: raw.CreatedAt, Text: text})
		}
		return nil
	})
	return conv, err
}
