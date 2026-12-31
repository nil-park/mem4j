package main

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
)

type claudeSessionEndInput struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	ScratchpadDir  string `json:"scratchpad_dir"`
	Cwd            string `json:"cwd"`
}

func parseSessionEndHook(args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet("hook claude-session-end")
	cfgPath := fs.String("config", "", "hook config file (default ~/.config/mem4j/config.json)")
	logPath := fs.String("log", "", "hook JSONL log file (default ~/.config/mem4j/hook.log)")
	stateDir := fs.String("state-dir", "", "override directory for session state files")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return parsedCommand{
		exec: func(_, stderr io.Writer) error {
			runSessionEndHook(*cfgPath, *logPath, *stateDir, stdin, stderr)
			return nil
		},
	}, nil
}

func runSessionEndHook(configPath, logPath, stateDir string, stdin io.Reader, stderr io.Writer) {
	start := time.Now()
	entry := hookLogEntry{Event: "claude-session-end", Status: "ok"}
	sessionID := ""
	defer func() {
		entry.DurationMs = time.Since(start).Milliseconds()
		appendHookLog(logPath, sessionID, entry)
	}()

	var in claudeSessionEndInput
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		entry.Status = "error"
		appendEntryError(&entry, fmt.Errorf("decode stdin: %w", err))
		fmt.Fprintln(stderr, "mem4j hook:", entry.Error)
		return
	}
	workDirs := claudeWorkDirs(in.Cwd)
	if !loadHookConfigBestEffort(configPath).autoMemoryEnabledFor(workDirs) {
		entry.Status, entry.Reason = "skipped", "memory_disabled"
		return
	}
	if in.SessionID == "" {
		entry.Status, entry.Reason = "skipped", "no_session_id"
		return
	}
	sessionID = in.SessionID
	statePath, _ := resolveSessionStatePath(false, in.ScratchpadDir, in.SessionID, stateDir)
	st, _ := loadSessionState(statePath)
	entry.Turn = st.Turn.Index
	launchConversationUpload(uploadJob{
		harness: conversation.Claude, sessionID: in.SessionID, transcriptPath: in.TranscriptPath,
		workDirs: workDirs, turn: st.Turn.Index, configPath: configPath, logPath: logPath,
	}, &entry, stderr)
}
