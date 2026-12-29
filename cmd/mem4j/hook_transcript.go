package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/nil-park/mem4j/internal/memtext"
	"github.com/nil-park/mem4j/internal/query"
)

func agyTurnKeyFromCount(userInputs int, hasTranscript bool, prompt string) string {
	sum := sha256.Sum256([]byte(memtext.NormalizeText(prompt)))
	hash := hex.EncodeToString(sum[:8])
	if hasTranscript {
		return fmt.Sprintf("u:%d:%s", userInputs, hash)
	}
	return "p:" + hash
}

func scanAgyTranscript(path, currentPrompt string) (userInputs, checkpoints int, turns []query.Turn, err error) {
	if path == "" {
		return 0, 0, nil, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, nil, err
	}
	defer f.Close()

	const ringCap = recentTurnCount + 1
	turns = make([]query.Turn, 0, ringCap)
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var step struct {
				Source  string          `json:"source"`
				Type    string          `json:"type"`
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal(trimmed, &step) == nil {
				switch step.Type {
				case "USER_INPUT":
					userInputs++
					if step.Source == "USER_EXPLICIT" {
						if text := strings.TrimSpace(agyUserRequestText(extractJSONString(step.Content))); text != "" {
							turn := query.Turn{User: truncateHeadRunes(text, maxTurnUserRunes)}
							if len(turns) == ringCap {
								copy(turns, turns[1:])
								turns[ringCap-1] = turn
							} else {
								turns = append(turns, turn)
							}
						}
					}
				case "PLANNER_RESPONSE":
					if len(turns) > 0 {
						if text := strings.TrimSpace(extractJSONString(step.Content)); text != "" {
							cur := &turns[len(turns)-1]
							if cur.Assistant == "" {
								cur.Assistant = text
							} else {
								cur.Assistant += "\n" + text
							}
							cur.Assistant = truncateTailRunes(cur.Assistant, maxTurnAssistantRunes)
						}
					}
				case "CHECKPOINT":
					checkpoints++
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return 0, 0, nil, readErr
		}
	}

	curPrompt := truncateHeadRunes(strings.TrimSpace(currentPrompt), maxTurnUserRunes)
	if len(turns) > 0 && curPrompt != "" && turns[len(turns)-1].User == curPrompt && turns[len(turns)-1].Assistant == "" {
		turns = turns[:len(turns)-1]
	}
	if len(turns) > recentTurnCount {
		turns = turns[len(turns)-recentTurnCount:]
	}
	return userInputs, checkpoints, turns, nil
}

func readClaudeTranscriptModel(path string) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	var lastModel string
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var row struct {
				Type        string `json:"type"`
				IsSidechain bool   `json:"isSidechain"`
				Message     struct {
					Model string `json:"model"`
				} `json:"message"`
			}
			if json.Unmarshal(trimmed, &row) == nil && row.Type == "assistant" && !row.IsSidechain {
				if m := strings.TrimSpace(row.Message.Model); m != "" {
					lastModel = m
				}
			}
		}
		if err != nil {
			break
		}
	}
	return lastModel
}

func resolveMainModel(transcriptPath, stateModel string) string {
	if m := readClaudeTranscriptModel(transcriptPath); m != "" {
		return m
	}
	return strings.TrimSpace(stateModel)
}
