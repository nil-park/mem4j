package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

func scanCodexSessions(root string, add func(viewSessionEntry)) {
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		entry := viewSessionEntry{Harness: "codex"}
		var parentID string
		scanJSONLLines(path, func(line []byte) {
			var raw struct {
				Type      string `json:"type"`
				Timestamp string `json:"timestamp"`
				Payload   struct {
					ID              string `json:"id"`
					CWD             string `json:"cwd"`
					ParentThreadID  string `json:"parent_thread_id"`
					Model           string `json:"model"`
					Type            string `json:"type"`
					TurnAttribution struct {
						TurnTrigger string `json:"turn_trigger"`
					} `json:"turn_attribution"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &raw) != nil {
				return
			}
			entry.noteTime(raw.Timestamp)
			switch raw.Type {
			case "session_meta":
				entry.SessionID, entry.CWD = raw.Payload.ID, raw.Payload.CWD
				parentID = raw.Payload.ParentThreadID
			case "turn_context":
				if raw.Payload.Model != "" {
					entry.Model = raw.Payload.Model
				}
			case "event_msg":
				if raw.Payload.Type == "task_started" && raw.Payload.TurnAttribution.TurnTrigger == "user" {
					entry.PromptCount++
				}
			}
		})
		if parentID == "" {
			add(entry)
		}
		return nil
	})
}
