package main

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/nil-park/mem4j/internal/claudecli"
)

const (
	nonUserPromptReasonSubagent = "subagent_prompt"
	nonUserPromptReasonSystem   = "non_user_prompt"
)

func extractCodexPromptTurns(path, currentPrompt string) ([]claudecli.QueryTurn, int, string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, 0, "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, "", err
	}
	defer f.Close()

	const ringCap = recentTurnCount + 1
	turns := make([]claudecli.QueryTurn, 0, ringCap)
	var tracker codexPromptTracker
	var parentID, lastPrompt string
	var promptCount int
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		if raw, ok := parseCodexRolloutLine(line); ok {
			if raw.Type == "session_meta" {
				parentID = raw.Payload.ParentThreadID
			}
			if prompt, ok := tracker.observe(&raw); ok {
				promptCount++
				lastPrompt = strings.TrimSpace(prompt.Text)
				turn := claudecli.QueryTurn{User: truncateHeadRunes(lastPrompt, maxTurnUserRunes)}
				if len(turns) == ringCap {
					copy(turns, turns[1:])
					turns[ringCap-1] = turn
				} else {
					turns = append(turns, turn)
				}
			} else if tracker.isUserTurn() && tracker.turnHasPrompt && len(turns) > 0 &&
				raw.Type == "event_msg" && raw.Payload.Type == "item_completed" && raw.Payload.Item.Type == "AgentMessage" {
				if text := strings.TrimSpace(codexJoinText(raw.Payload.Item.Content, "Text")); text != "" {
					cur := &turns[len(turns)-1]
					if cur.Assistant != "" {
						cur.Assistant += "\n"
					}
					cur.Assistant = truncateTailRunes(cur.Assistant+text, maxTurnAssistantRunes)
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, 0, "", readErr
		}
	}
	if parentID != "" || tracker.turnTrigger == "guardian_review" {
		return nil, 0, nonUserPromptReasonSubagent, nil
	}
	if tracker.turnTrigger == "queue" {
		return nil, 0, nonUserPromptReasonPeer, nil
	}
	if !tracker.isUserTurn() {
		return nil, 0, nonUserPromptReasonSystem, nil
	}

	ordinal := promptCount + 1
	if tracker.turnHasPrompt && len(turns) > 0 && lastPrompt == strings.TrimSpace(currentPrompt) && turns[len(turns)-1].Assistant == "" {
		turns = turns[:len(turns)-1]
		ordinal = promptCount
	}
	if len(turns) > recentTurnCount {
		turns = turns[len(turns)-recentTurnCount:]
	}
	return turns, ordinal, "", nil
}
