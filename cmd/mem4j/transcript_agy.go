package main

import "strings"

type agyTranscriptLine struct {
	StepIndex int    `json:"step_index"`
	Source    string `json:"source"`
	Type      string `json:"type"`
	CreatedAt string `json:"created_at"`
	Content   string `json:"content"`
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
// starting at the mem4j header and without the SDK wrapper.
func agyMem4jSystemMessage(source, content string) (string, bool) {
	if source != "SYSTEM_SDK" {
		return "", false
	}
	start := strings.Index(content, mem4jSessionContextHeader)
	if p := strings.Index(content, mem4jPromptContextHeader); p >= 0 && (start < 0 || p < start) {
		start = p
	}
	if start < 0 {
		return "", false
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(content[start:]), "</SYSTEM_MESSAGE>")), true
}
