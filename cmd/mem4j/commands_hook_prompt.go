package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/recall"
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
	RootConversationID    string   `json:"rootConversationId"`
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
	rootSessionID  string
	transcriptPath string
}

type agyPromptDeps struct {
	fetchSession func(ctx context.Context, credPath string, activeScopes, excludedScopes []string, entityState sessionEntityState, statePath string) (string, []string, []string, error, error)
	recall       promptRecallFunc
}

func defaultAgyPromptDeps() agyPromptDeps {
	return agyPromptDeps{
		fetchSession: func(ctx context.Context, credPath string, activeScopes, excludedScopes []string, entityState sessionEntityState, statePath string) (string, []string, []string, error, error) {
			s, closeStore, err := openStore(ctx, credPath)
			if err != nil {
				return "", nil, nil, nil, err
			}
			defer closeStore()
			return fetchSessionContext(ctx, s, activeScopes, excludedScopes, entityState, statePath, 0)
		},
		recall: recallFromServer,
	}
}

func parsePromptHook(action string, args []string, stdin io.Reader) (parsedCommand, error) {
	opts, err := parsePromptHookFlags(action, args)
	if err != nil {
		return parsedCommand{}, err
	}
	return parsedCommand{
		exec: func(stdout, stderr io.Writer) error {
			runPromptHook(action, opts, stdin, stdout, stderr)
			return nil
		},
	}, nil
}

func parsePromptHookFlags(action string, args []string) (hookOptions, error) {
	fs := newFlagSet("hook " + action)
	cred := fs.String("credentials", "", "Aura credential file (KEY=VALUE; default ~/.config/mem4j/.secrets/neo4j.txt)")
	cfgPath := fs.String("config", "", "hook config file (default ~/.config/mem4j/config.json)")
	logPath := fs.String("log", "", "hook JSONL log file (default ~/.config/mem4j/hook.log)")
	stateDir := fs.String("state-dir", "", "override directory for session state files")
	threshold := fs.Float64("threshold", graph.DefaultThreshold, "minimum cosine similarity score (-1..1)")
	limit := fs.Int("limit", graph.DefaultLimit, "maximum number of items per category to return")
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
		configPath: *cfgPath, credPath: *cred,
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
		runAgyPromptHook(opts, in, statePath, &entry, stdout, stderr, defaultAgyPromptDeps())
		return
	}
	runSynchronousPromptHook(action, opts, in, statePath, &entry, stdout, stderr, recallFromServer)
}

func runAgyPromptHook(opts hookOptions, in promptHookInput, statePath string, entry *hookLogEntry, stdout, stderr io.Writer, deps agyPromptDeps) {
	var userInputs, checkpoints int
	var turns []query.Turn
	hasTranscript := false
	if in.transcriptPath != "" {
		var scanErr error
		userInputs, checkpoints, turns, scanErr = scanAgyTranscript(in.transcriptPath, in.prompt)
		if scanErr != nil {
			appendEntryError(entry, fmt.Errorf("read transcript turns: %w", scanErr))
			fmt.Fprintln(stderr, "mem4j hook:", scanErr)
		} else {
			hasTranscript = true
		}
	}
	turnKey := agyTurnKeyFromCount(userInputs, hasTranscript, in.prompt)

	prev, _ := loadSessionState(statePath)
	needReload := hasTranscript && checkpoints > prev.LastCheckpointCount
	sameTurn := turnKey != "" && prev.LastTurnKey == turnKey
	isSubagent := in.rootSessionID != "" && in.rootSessionID != in.sessionID
	if isSubagent && !needReload {
		entry.Turn = prev.Turn.Index
		entry.Status = "skipped"
		entry.Reason = nonUserPromptReasonSubagent
		writeAgyEmptyOutput(stdout)
		return
	}
	if !isSubagent && !needReload && sameTurn {
		entry.Turn = prev.Turn.Index
		entry.Status = "skipped"
		entry.Reason = "duplicate_turn"
		writeAgyEmptyOutput(stdout)
		return
	}

	cfg := resolvePromptConfig(opts, in.workDirs, entry, stderr)
	newTurn := !isSubagent && !sameTurn
	doRecall := newTurn && shouldRecallPrompt(in.prompt)

	var st sessionState
	if err := updateSessionState(statePath, func(cur *sessionState) {
		if cfg.loaded {
			cur.ExcludedScopes = cfg.excluded
			cur.applyConfiguredEntities(cfg.entityFilter, cfg.defaultEntities)
		}
		if newTurn {
			cur.Turn = turnState{
				Index:  cur.Turn.Index + 1,
				Prompt: in.prompt,
			}
			cur.LastTurnKey = turnKey
		}
		if needReload {
			cur.InjectedKeys = nil
		}
		st = *cur
	}); err != nil {
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
		st, _ = loadSessionState(statePath)
		if cfg.loaded {
			st.ExcludedScopes = cfg.excluded
			st.applyConfiguredEntities(cfg.entityFilter, cfg.defaultEntities)
		}
		if needReload {
			st.InjectedKeys = nil
		}
	}
	entry.Turn = st.Turn.Index
	activeScopes := st.activeScopes(cfg.add)
	entry.ActiveScopes = activeScopes
	defaultEntities := st.DefaultEntities
	if len(defaultEntities) > 0 {
		entry.ActiveEntities = defaultEntities
	}
	entityState := st.entityState()

	if !doRecall && !needReload {
		if entry.Status != "error" {
			entry.Status = "skipped"
		}
		entry.Reason = "short_prompt"
		writeAgyEmptyOutput(stdout)
		return
	}
	if isSubagent && len(activeScopes) == 0 {
		advanceAgyCheckpoint(statePath, checkpoints, nil, entry, stderr)
		entry.Status = "skipped"
		entry.Reason = nonUserPromptReasonSubagent
		writeAgyEmptyOutput(stdout)
		return
	}

	hookCtx, hookCancel := context.WithTimeout(context.Background(), promptRecallTimeout)
	defer hookCancel()

	var sessionMsg, promptMsg, authWarn string
	var recallOut recall.Output
	if needReload {
		if len(activeScopes) == 0 {
			advanceAgyCheckpoint(statePath, checkpoints, nil, entry, stderr)
		} else {
			sessCtx, sessCancel := context.WithTimeout(hookCtx, hookTimeout)
			text, missingEntities, entityNames, cacheErr, sessErr := deps.fetchSession(sessCtx, opts.credPath, activeScopes, st.ExcludedScopes, entityState, statePath)
			sessCancel()
			if sessErr != nil {
				entry.Status = "error"
				appendEntryError(entry, sessErr)
				fmt.Fprintln(stderr, "mem4j hook:", sessErr)
			} else {
				sessionMsg = text
				recordMissingEntities(entry, stderr, missingEntities)
				if cacheErr != nil {
					appendEntryError(entry, fmt.Errorf("cache known entities: %w", cacheErr))
					fmt.Fprintln(stderr, "mem4j hook:", cacheErr)
				}
				if entityNames != nil {
					st.KnownEntities = entityNames
				}
				advanceAgyCheckpoint(statePath, checkpoints, entityNames, entry, stderr)
			}
		}
	}
	if doRecall {
		out, recallErr := deps.recall(hookCtx, cfg.serverURL, buildPromptRecallInput(opts, in, st, activeScopes, defaultEntities, turns))
		if recallErr != nil {
			entry.Status = "error"
			appendEntryError(entry, recallErr)
			fmt.Fprintln(stderr, "mem4j hook:", recallErr)
		} else {
			if len(out.MissingEntities) > 0 && slices.Equal(entry.MissingEntities, out.MissingEntities) {
				out.MissingEntities = nil
			}
			promptMsg = recordPromptRecallResult(statePath, activeScopes, out, entry, stderr)
			recallOut = out
			authWarn = pendingSIWCAuthWarning(out, st.SIWCAuthWarned)
			promptMsg = prependAgyUserNotice(authWarn, promptMsg)
		}
	}
	if isSubagent {
		entry.Reason = nonUserPromptReasonSubagent
	}
	if err := writeAgyStepsOutput(stdout, sessionMsg, promptMsg); err != nil {
		entry.Status = "error"
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
	} else {
		updateSIWCAuthWarned(statePath, st.SIWCAuthWarned, authWarn, recallOut, entry, stderr)
	}
}

func advanceAgyCheckpoint(statePath string, checkpoints int, entityNames []string, entry *hookLogEntry, stderr io.Writer) {
	if err := updateSessionState(statePath, func(cur *sessionState) {
		if checkpoints > cur.LastCheckpointCount {
			cur.LastCheckpointCount = checkpoints
		}
		if entityNames != nil {
			cur.KnownEntities = entityNames
		}
	}); err != nil {
		appendEntryError(entry, err)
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
			sessionDir: in.ArtifactDirectoryPath, sessionID: in.ConversationID,
			rootSessionID: in.RootConversationID, transcriptPath: in.TranscriptPath,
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
