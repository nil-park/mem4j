package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nil-park/mem4j/internal/conversation"
)

// errSubagentTranscript marks a transcript that belongs to a subagent.
var errSubagentTranscript = errors.New("subagent transcript")

func extractConversation(harness conversation.Harness, transcriptPath string) (*conversation.Conversation, error) {
	switch harness {
	case conversation.Claude:
		return extractClaudeConversation(transcriptPath)
	case conversation.Codex:
		return extractCodexConversation(transcriptPath)
	case conversation.Agy:
		return extractAgyConversation(fullAgyTranscriptPath(transcriptPath))
	}
	return nil, fmt.Errorf("unknown harness %q", harness)
}

// fullAgyTranscriptPath replaces the transcript.jsonl that agy reports, which
// cuts long text.
func fullAgyTranscriptPath(transcriptPath string) string {
	return filepath.Join(filepath.Dir(transcriptPath), "transcript_full.jsonl")
}

// eachTranscriptLine skips lines that are not JSON, such as one that is still
// being written.
func eachTranscriptLine(path string, fn func(line []byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); json.Valid(trimmed) {
			if err := fn(trimmed); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func addText(conv *conversation.Conversation, item conversation.Item) {
	if strings.TrimSpace(item.Text) != "" {
		conv.Add(item)
	}
}
