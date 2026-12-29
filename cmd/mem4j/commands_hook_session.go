package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/remote"
)

type sessionStartDeps struct {
	openStore   func(ctx context.Context, credPath string) (*graph.Store, func(), error)
	checkSignIn func(ctx context.Context, serverURL string) (remote.SignInCheck, error)
}

func defaultSessionStartDeps() sessionStartDeps {
	return sessionStartDeps{
		openStore:   openStore,
		checkSignIn: checkSignInOnServer,
	}
}

type sessionStartJSONInput struct {
	SessionID     string `json:"session_id"`
	ScratchpadDir string `json:"scratchpad_dir"`
	Cwd           string `json:"cwd"`
	Source        string `json:"source"`
	Model         string `json:"model"`
}

type agySessionStartInput struct {
	ConversationID        string   `json:"conversationId"`
	ArtifactDirectoryPath string   `json:"artifactDirectoryPath"`
	WorkspacePaths        []string `json:"workspacePaths"`
}

type sessionStartInput struct {
	workDirs   []string
	sessionDir string
	sessionID  string
	source     string
	model      string
}

func parseSessionStartHook(action string, args []string, stdin io.Reader) (parsedCommand, error) {
	fs := newFlagSet("hook " + action)
	cred := fs.String("credentials", "", "Aura credential file (KEY=VALUE; default ~/.config/mem4j/.secrets/neo4j.txt)")
	cfgPath := fs.String("config", "", "hook config file (default ~/.config/mem4j/config.json)")
	logPath := fs.String("log", "", "hook JSONL log file (default ~/.config/mem4j/hook.log)")
	stateDir := fs.String("state-dir", "", "override directory for session state files")
	if err := parseFlags(fs, args); err != nil {
		return parsedCommand{}, err
	}
	opts := hookOptions{configPath: *cfgPath, credPath: *cred, logPath: *logPath, stateDir: *stateDir}
	return parsedCommand{
		exec: func(stdout, stderr io.Writer) error {
			runSessionStartHook(action, opts, stdin, stdout, stderr)
			return nil
		},
	}, nil
}

func runSessionStartHook(action string, opts hookOptions, stdin io.Reader, stdout, stderr io.Writer) {
	runSessionStartHookWithDeps(action, opts, stdin, stdout, stderr, defaultSessionStartDeps())
}

func runSessionStartHookWithDeps(action string, opts hookOptions, stdin io.Reader, stdout, stderr io.Writer, deps sessionStartDeps) {
	isAgy := action == "agy-session-start"
	start := time.Now()
	entry := hookLogEntry{Event: action, Status: "ok"}
	sessionID := ""
	defer func() {
		entry.DurationMs = time.Since(start).Milliseconds()
		appendHookLog(opts.logPath, sessionID, entry)
	}()

	in, err := decodeSessionStartInput(action, stdin)
	if err != nil {
		failOpenHook(isAgy, &entry, stdout, stderr, fmt.Errorf("decode stdin: %w", err))
		return
	}
	sessionID = in.sessionID
	cfg, err := loadHookConfig(opts.configPath)
	if err != nil {
		_ = emitSessionStartFailure(isAgy, &entry, stdout, stderr, err, formatConfigLoadError(err))
		return
	}
	if !cfg.autoMemoryEnabledFor(in.workDirs) {
		entry.Status = "skipped"
		entry.Reason = "memory_disabled"
		if isAgy {
			writeAgyEmptyOutput(stdout)
		}
		return
	}
	var warning string
	if isAgy || in.source == "startup" {
		warning = formatUnregisteredDirWarning(cfg, in.workDirs)
	}

	shouldCheckSIWC := isAgy || in.source == "startup" || in.source == "resume"
	siwcCheck := startSessionSIWCCheck(shouldCheckSIWC, cfg.ServerURL, deps.checkSignIn)
	defer siwcCheck.stop()

	statePath, _ := resolveSessionStatePath(isAgy, in.sessionDir, in.sessionID, opts.stateDir)
	cfgAdd, cfgExcluded := resolveConfiguredScopeSets(cfg, in.workDirs)
	cfgEntityFilter, cfgDefaultEntities := resolveConfiguredEntityFilter(cfg, in.workDirs)
	var activeScopes, excludedScopes []string
	var entityState sessionEntityState
	if isAgy {
		st, _ := loadSessionState(statePath)
		st.applyConfiguredScopes(cfgAdd, cfgExcluded)
		st.applyConfiguredEntities(cfgEntityFilter, cfgDefaultEntities)
		activeScopes = st.activeScopes(nil)
		excludedScopes = st.ExcludedScopes
		entityState = st.entityState()
		_ = saveSessionState(statePath, st)
		if len(activeScopes) == 0 {
			entry.Status = "skipped"
			entry.Reason = "no_scopes"
			_ = siwcCheck.emit(statePath, &entry, stderr, func(authWarn string) error {
				return emitSessionWarning(true, stdout, joinWarnings(warning, authWarn))
			})
			return
		}
		entry.ActiveScopes = activeScopes
	} else {
		if err := updateSessionState(statePath, func(st *sessionState) {
			st.applyConfiguredScopes(cfgAdd, cfgExcluded)
			st.applyConfiguredEntities(cfgEntityFilter, cfgDefaultEntities)
			activeScopes = st.activeScopes(nil)
			excludedScopes = st.ExcludedScopes
			entityState = st.entityState()
			st.SessionEnded = false
			if in.model != "" {
				st.Model = in.model
			}
			if in.source == "compact" {
				st.InjectedKeys = nil
			}
		}); err != nil {
			appendEntryError(&entry, err)
			fmt.Fprintln(stderr, "mem4j hook:", err)
			st, _ := loadSessionState(statePath)
			st.applyConfiguredScopes(cfgAdd, cfgExcluded)
			st.applyConfiguredEntities(cfgEntityFilter, cfgDefaultEntities)
			activeScopes = st.activeScopes(nil)
			excludedScopes = st.ExcludedScopes
			entityState = st.entityState()
		}
		if len(activeScopes) == 0 {
			entry.Status = "skipped"
			entry.Reason = "no_scopes"
			_ = siwcCheck.emit(statePath, &entry, stderr, func(authWarn string) error {
				return emitSessionWarning(false, stdout, joinWarnings(warning, authWarn))
			})
			return
		}
		entry.ActiveScopes = activeScopes
	}
	if len(entityState.Defaults) > 0 {
		entry.ActiveEntities = entityState.Defaults
	}
	if opts.stateDir == "" {
		pruneStaleStateFiles("", statePath, stateRetention, start)
	}

	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	s, closeStore, err := deps.openStore(ctx, opts.credPath)
	if err != nil {
		_ = siwcCheck.emit(statePath, &entry, stderr, func(authWarn string) error {
			return emitSessionStartFailure(isAgy, &entry, stdout, stderr, err, joinWarnings(warning, authWarn))
		})
		return
	}
	defer closeStore()

	maxRunes := 0
	if action == "claude-session-start" {
		maxRunes = claudeSessionSoftLimit
	}
	text, missingEntities, entityNames, cacheErr, err := fetchSessionContext(ctx, s, activeScopes, excludedScopes, entityState, statePath, maxRunes)
	if err != nil {
		_ = siwcCheck.emit(statePath, &entry, stderr, func(authWarn string) error {
			return emitSessionStartFailure(isAgy, &entry, stdout, stderr, err, joinWarnings(warning, authWarn))
		})
		return
	}
	if cacheErr != nil {
		appendEntryError(&entry, fmt.Errorf("cache known entities: %w", cacheErr))
		fmt.Fprintln(stderr, "mem4j hook:", cacheErr)
	}
	if entityNames != nil {
		persistKnownEntities(statePath, entityNames, &entry, stderr)
	}
	recordMissingEntities(&entry, stderr, missingEntities)
	if err := siwcCheck.emit(statePath, &entry, stderr, func(authWarn string) error {
		combinedWarn := joinWarnings(warning, authWarn)
		if isAgy {
			return writeAgySessionOutput(stdout, prependAgyUserNotice(combinedWarn, text))
		}
		return writeHookSessionOutput(stdout, text, combinedWarn)
	}); err != nil {
		entry.Status = "error"
		entry.Error = err.Error()
		fmt.Fprintln(stderr, "mem4j hook:", err)
	}
}

func resolveSessionEntities(ctx context.Context, entityState sessionEntityState, listFn func(context.Context) ([]graph.Entity, error)) (sessionEntityContext, []string, error, error) {
	allEntities, err := listFn(ctx)
	if err != nil {
		if entityState.Enabled {
			return sessionEntityContext{}, nil, err, nil
		}
		return sessionEntityContext{}, nil, nil, err
	}
	fullCtx := recall.ResolveEntities(entityState, allEntities)
	names := fullCtx.AllNames
	if names == nil {
		names = []string{}
	}
	if entityState.Enabled {
		return fullCtx, names, nil, nil
	}
	return sessionEntityContext{}, names, nil, nil
}

func persistKnownEntities(statePath string, entityNames []string, entry *hookLogEntry, stderr io.Writer) {
	if err := updateSessionState(statePath, func(st *sessionState) {
		st.KnownEntities = entityNames
	}); err != nil {
		appendEntryError(entry, fmt.Errorf("save known entities: %w", err))
		fmt.Fprintln(stderr, "mem4j hook:", err)
	}
}

func fetchSessionContext(ctx context.Context, s *graph.Store, activeScopes, excludedScopes []string, entityState sessionEntityState, statePath string, maxRunes int) (string, []string, []string, error, error) {
	candidates, err := s.InstructionCandidates(ctx, activeScopes)
	if err != nil {
		return "", nil, nil, nil, err
	}
	allScopes, err := s.ListScopes(ctx)
	if err != nil {
		return "", nil, nil, nil, err
	}
	allScopes = filterExcludedScopes(allScopes, excludedScopes)
	entityCtx, entityNames, fatalErr, cacheErr := resolveSessionEntities(ctx, entityState, s.ListEntities)
	if fatalErr != nil {
		return "", nil, nil, nil, fatalErr
	}
	merged := graph.Merge(candidates, activeScopes)
	return formatSessionContext(activeScopes, statePath, merged, allScopes, entityCtx, maxRunes), entityCtx.Missing, entityNames, cacheErr, nil
}

func decodeSessionStartInput(action string, stdin io.Reader) (sessionStartInput, error) {
	if action == "agy-session-start" {
		var in agySessionStartInput
		if err := json.NewDecoder(stdin).Decode(&in); err != nil {
			return sessionStartInput{}, err
		}
		return sessionStartInput{
			workDirs:   in.WorkspacePaths,
			sessionDir: in.ArtifactDirectoryPath,
			sessionID:  in.ConversationID,
		}, nil
	}
	var in sessionStartJSONInput
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		return sessionStartInput{}, err
	}
	var workDirs []string
	var sessionDir string
	if action == "claude-session-start" {
		workDirs = claudeWorkDirs(in.Cwd)
		sessionDir = in.ScratchpadDir
	} else if in.Cwd != "" {
		workDirs = []string{in.Cwd}
	}
	return sessionStartInput{
		workDirs:   workDirs,
		sessionDir: sessionDir,
		sessionID:  in.SessionID,
		source:     in.Source,
		model:      in.Model,
	}, nil
}
