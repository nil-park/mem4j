package main

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
)

type claudeUploadInput struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	ScratchpadDir  string `json:"scratchpad_dir"`
	Cwd            string `json:"cwd"`
}

func parseClaudeUploadHook(action string, args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet("hook " + action)
	cfgPath := fs.String("config", "", "hook config file (default ~/.config/mem4j/config.json)")
	logPath := fs.String("log", "", "hook JSONL log file (default ~/.config/mem4j/hook.log)")
	stateDir := fs.String("state-dir", "", "override directory for session state files")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	return parsedCommand{
		exec: func(_, stderr io.Writer) error {
			runClaudeUploadHook(action, *cfgPath, *logPath, *stateDir, stdin, stderr)
			return nil
		},
	}, nil
}

func runClaudeUploadHook(action, configPath, logPath, stateDir string, stdin io.Reader, stderr io.Writer) {
	start := time.Now()
	entry := hookLogEntry{Event: action, Status: "ok"}
	sessionID := ""
	defer func() {
		entry.DurationMs = time.Since(start).Milliseconds()
		appendHookLog(logPath, sessionID, entry)
	}()

	var in claudeUploadInput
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
	st, err := loadSessionState(statePath)
	if err != nil {
		appendEntryError(&entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
	}
	entry.Turn = st.Turn.Index
	launchConversationUpload(uploadJob{
		harness: conversation.Claude, sessionID: in.SessionID, transcriptPath: in.TranscriptPath,
		workDirs: workDirs, turn: st.Turn.Index, configPath: configPath, logPath: logPath,
	}, &entry, stderr)
}
