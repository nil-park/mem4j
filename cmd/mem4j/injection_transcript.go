package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/nil-park/mem4j/internal/conversation"
)

const recallIDLabel = "회상 ID: "

// addRecallID puts the ID right after the header, because harnesses keep the
// start of a text that they cut.
func addRecallID(text, recallID string) string {
	header, rest, ok := strings.Cut(text, "\n")
	if !ok {
		return text
	}
	return header + "\n" + recallIDLabel + recallID + "\n" + rest
}

var injectedRecallID = regexp.MustCompile(
	`(?:` + regexp.QuoteMeta(mem4jSessionContextHeader) + `|` + regexp.QuoteMeta(mem4jPromptContextHeader) + `)\r?\n` +
		recallIDLabel + `([A-Z2-7]{26})`)

func recallIDIn(text string) string {
	if m := injectedRecallID.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

func promptHash(prompt string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(prompt)))
	return hex.EncodeToString(sum[:])
}

type transcriptInjection struct {
	time    string
	text    string
	cutFile string
}

// findInjections returns what the transcript shows for each recall ID.
func findInjections(harness conversation.Harness, transcriptPath, sessionID string) (map[string]transcriptInjection, error) {
	found := map[string]transcriptInjection{}
	add := func(timestamp, text string) {
		id := recallIDIn(text)
		if id == "" {
			return
		}
		first, seen := found[id]
		if !seen {
			found[id] = transcriptInjection{time: timestamp, text: text, cutFile: cutFileName(harness, text, sessionID)}
			return
		}
		// After a compaction, agy gets the instructions and the memories of
		// one hook run as two messages.
		if harness == conversation.Agy {
			first.text += "\n\n" + text
			found[id] = first
		}
	}
	readLine := addClaudeInjections
	switch harness {
	case conversation.Codex:
		readLine = addCodexInjections
	case conversation.Agy:
		readLine, transcriptPath = addAgyInjections, fullAgyTranscriptPath(transcriptPath)
	}
	err := eachTranscriptLine(transcriptPath, func(line []byte) error {
		readLine(line, add)
		return nil
	})
	return found, err
}

// addClaudeInjections reads hook_additional_context and not hook_success,
// because only the former shows the text after Claude Code cut it.
func addClaudeInjections(line []byte, add func(timestamp, text string)) {
	var raw struct {
		Timestamp   string `json:"timestamp"`
		IsSidechain bool   `json:"isSidechain"`
		Attachment  struct {
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
		} `json:"attachment"`
	}
	if json.Unmarshal(line, &raw) != nil || raw.IsSidechain || raw.Attachment.Type != "hook_additional_context" {
		return
	}
	var texts []string
	if json.Unmarshal(raw.Attachment.Content, &texts) != nil {
		return
	}
	for _, text := range texts {
		add(raw.Timestamp, text)
	}
}

func addCodexInjections(line []byte, add func(timestamp, text string)) {
	raw, ok := parseCodexRolloutLine(line)
	if !ok || raw.Type != "response_item" || raw.Payload.Type != "message" || raw.Payload.Role != "developer" {
		return
	}
	for _, block := range raw.Payload.Content {
		add(raw.Timestamp, block.Text)
	}
}

func addAgyInjections(line []byte, add func(timestamp, text string)) {
	var raw agyTranscriptLine
	if json.Unmarshal(line, &raw) != nil || raw.Type != "SYSTEM_MESSAGE" {
		return
	}
	if _, body, ok := agyMem4jSystemMessage(raw.Source, raw.Content); ok {
		add(raw.CreatedAt, body)
	}
}

var claudeCutFile = regexp.MustCompile(`^<persisted-output>\r?\nOutput too large [^\n]*Full output saved to: ([^\r\n]+)`)

// cutFileName leaves out the folder, which names the user of the PC.
func cutFileName(harness conversation.Harness, text, sessionID string) string {
	pattern := claudeCutFile
	if harness == conversation.Codex {
		pattern = regexp.MustCompile(`hook_outputs[/\\]+` + regexp.QuoteMeta(sessionID) + `[/\\]+([0-9A-Za-z-]+\.txt)`)
	}
	m := pattern.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1][strings.LastIndexAny(m[1], `/\`)+1:])
}
