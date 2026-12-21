package main

import (
	"os"
	"path/filepath"
	"strings"
)

func scanCodexSessions(root string, add func(viewSessionEntry)) {
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		entry := viewSessionEntry{Harness: "codex", Clickable: true}
		var parentID string
		var prompts codexPromptTracker
		scanJSONLLines(path, func(line []byte) {
			raw, ok := parseCodexRolloutLine(line)
			if !ok {
				return
			}
			entry.noteTime(raw.Timestamp)
			switch raw.Type {
			case "session_meta":
				entry.SessionID, entry.CWD = raw.Payload.ID, raw.Payload.CWD
				parentID = raw.Payload.ParentThreadID
			case "turn_context", "token_usage_record":
				if m := strings.TrimSpace(raw.Payload.Model); m != "" {
					entry.Model = m
				}
			case "event_msg":
				if _, ok := prompts.observe(&raw); ok {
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
