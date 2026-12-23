package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

type userPromptSubmitInput struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	ScratchpadDir  string `json:"scratchpad_dir"`
	Cwd            string `json:"cwd"`
	Prompt         string `json:"prompt"`
}

type agyPreInvocationInput struct {
	ConversationID        string   `json:"conversationId"`
	ArtifactDirectoryPath string   `json:"artifactDirectoryPath"`
	WorkspacePaths        []string `json:"workspacePaths"`
	TranscriptPath        string   `json:"transcriptPath"`
	LastUserInput         string   `json:"lastUserInput"`
}

type promptHookInput struct {
	prompt         string
	workDirs       []string
	sessionDir     string
	sessionID      string
	transcriptPath string
}

func parsePromptHook(action string, args []string, stdin io.Reader) (parsedCommand, error) {
	opts, err := parsePromptHookFlags(action, args)
	if err != nil {
		return parsedCommand{}, err
	}
	return parsedCommand{
		execNoStore: func(stdout, stderr io.Writer) error {
			runPromptHook(action, opts, stdin, stdout, stderr)
			return nil
		},
	}, nil
}

func parsePromptHookFlags(action string, args []string) (hookOptions, error) {
	fs, cred := newFlagSet("hook " + action)
	cfgPath := fs.String("config", "", "hook config file (default ~/.config/mem4j/config.json)")
	gcpCred := fs.String("gcp-credentials", "", "GCP service account JSON (default ~/.config/mem4j/.secrets/gcp.json)")
	logPath := fs.String("log", "", "hook JSONL log file (default ~/.config/mem4j/hook.log)")
	stateDir := fs.String("state-dir", "", "override directory for session state files")
	threshold := fs.Float64("threshold", defaultReminderThreshold, "minimum cosine similarity score (-1..1)")
	limit := fs.Int("limit", defaultReminderLimit, "maximum number of items per category to return")
	if err := parseFlags(fs, args); err != nil {
		return hookOptions{}, err
	}
	if *threshold < -1 || *threshold > 1 {
		return hookOptions{}, fmt.Errorf("hook %s: -threshold must be between -1 and 1", action)
	}
	if *limit < 1 {
		return hookOptions{}, fmt.Errorf("hook %s: -limit must be at least 1", action)
	}
	return hookOptions{
		configPath: *cfgPath, credPath: *cred, gcpCredPath: *gcpCred,
		logPath: *logPath, stateDir: *stateDir, threshold: *threshold, limit: *limit,
	}, nil
}

func runPromptHook(action string, opts hookOptions, stdin io.Reader, stdout, stderr io.Writer) {
	isAgy := action == "agy-pre-invocation"
	start := time.Now()
	entry := hookLogEntry{Event: action, Status: "ok"}
	sessionID := ""
	defer func() {
		entry.DurationMs = time.Since(start).Milliseconds()
		appendHookLog(opts.logPath, sessionID, entry)
	}()

	in, err := decodePromptInput(action, stdin)
	if err != nil {
		failOpenHook(isAgy, &entry, stdout, stderr, fmt.Errorf("decode stdin: %w", err))
		return
	}
	sessionID = in.sessionID
	if !loadHookConfigBestEffort(opts.configPath).autoMemoryEnabledFor(in.workDirs) {
		entry.Status = "skipped"
		entry.Reason = "memory_disabled"
		if isAgy {
			writeAgyEmptyOutput(stdout)
		}
		return
	}
	statePath, _ := resolveSessionStatePath(isAgy, in.sessionDir, in.sessionID, opts.stateDir)
	if isAgy {
		runAgyPromptHook(opts, in, statePath, &entry, stdout, stderr)
		return
	}
	runSynchronousPromptHook(action, opts, in, statePath, &entry, stdout, stderr, recallSynchronousPrompt)
}

func runAgyPromptHook(opts hookOptions, in promptHookInput, statePath string, entry *hookLogEntry, stdout, stderr io.Writer) {
	st, _ := loadSessionState(statePath)
	userInputs, checkpoints, scanErr := scanAgyTranscript(in.transcriptPath)
	turnKey := agyTurnKeyFromCount(userInputs, scanErr == nil, in.prompt)
	needReload := scanErr == nil && checkpoints > st.LastCheckpointCount
	if !needReload && turnKey != "" && st.LastTurnKey == turnKey {
		entry.Status = "skipped"
		entry.Reason = "duplicate_turn"
		writeAgyEmptyOutput(stdout)
		return
	}
	cfg, cfgLoaded := loadPromptHookConfig(opts.configPath, entry, stderr)
	if cfgLoaded {
		cfgAdd, cfgExcluded := resolveConfiguredScopeSets(cfg, in.workDirs)
		st.applyConfiguredScopes(cfgAdd, cfgExcluded)
		cfgEntityFilter, cfgDefaultEntities := resolveConfiguredEntityFilter(cfg, in.workDirs)
		st.applyConfiguredEntities(cfgEntityFilter, cfgDefaultEntities)
	}
	activeScopes := st.activeScopes(nil)
	entry.ActiveScopes = activeScopes
	entityState := st.entityState()
	recordEntityFilterLog(entry, entityState)

	doRecall := shouldRecallPrompt(in.prompt)
	if !doRecall && !needReload {
		if entry.Status != "error" {
			entry.Status = "skipped"
		}
		entry.Reason = "short_prompt"
		st.LastTurnKey = turnKey
		_ = saveSessionState(statePath, st)
		writeAgyEmptyOutput(stdout)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	s, closeStore, err := openStore(ctx, opts.credPath)
	if err != nil {
		failOpenHook(true, entry, stdout, stderr, err)
		return
	}
	defer closeStore()

	var sessionMsg, promptMsg string
	if needReload && len(activeScopes) > 0 {
		var missingEntities []string
		sessionMsg, missingEntities, _, _, err = fetchSessionContext(ctx, s, activeScopes, st.ExcludedScopes, entityState, statePath, 0, true, entityState.enabled)
		if err != nil {
			failOpenHook(true, entry, stdout, stderr, err)
			return
		}
		recordMissingEntities(entry, stderr, missingEntities)
	}
	if doRecall {
		promptMsg, err = recallPromptContext(ctx, s, opts, activeScopes, entityState, in.prompt, entry)
		if err != nil {
			failOpenHook(true, entry, stdout, stderr, err)
			return
		}
	}
	st.LastTurnKey = turnKey
	if checkpoints > st.LastCheckpointCount {
		st.LastCheckpointCount = checkpoints
	}
	_ = saveSessionState(statePath, st)
	if err := writeAgyStepsOutput(stdout, sessionMsg, promptMsg); err != nil {
		entry.Status = "error"
		entry.Error = err.Error()
		fmt.Fprintln(stderr, "mem4j hook:", err)
	}
}

func loadPromptHookConfig(configPath string, entry *hookLogEntry, stderr io.Writer) (hookConfig, bool) {
	cfg, cfgErr := loadHookConfig(configPath)
	if cfgErr != nil {
		if !errors.Is(cfgErr, os.ErrNotExist) {
			entry.Status = "error"
			appendEntryError(entry, cfgErr)
			fmt.Fprintln(stderr, "mem4j hook:", cfgErr)
		}
		return hookConfig{}, false
	}
	return cfg, true
}

func decodePromptInput(action string, stdin io.Reader) (promptHookInput, error) {
	if action == "agy-pre-invocation" {
		var in agyPreInvocationInput
		if err := json.NewDecoder(stdin).Decode(&in); err != nil {
			return promptHookInput{}, err
		}
		return promptHookInput{
			prompt: in.LastUserInput, workDirs: in.WorkspacePaths,
			sessionDir: in.ArtifactDirectoryPath, sessionID: in.ConversationID, transcriptPath: in.TranscriptPath,
		}, nil
	}
	var in userPromptSubmitInput
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		return promptHookInput{}, err
	}
	decoded := promptHookInput{prompt: in.Prompt, sessionID: in.SessionID, transcriptPath: in.TranscriptPath}
	if action == "codex-user-prompt" {
		if in.Cwd != "" {
			decoded.workDirs = []string{in.Cwd}
		}
	} else {
		decoded.workDirs = claudeWorkDirs(in.Cwd)
		decoded.sessionDir = in.ScratchpadDir
	}
	return decoded, nil
}
