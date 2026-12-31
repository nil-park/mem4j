package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
	"unicode/utf8"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/recalllog"
	"github.com/nil-park/mem4j/internal/remote"
)

const promptRecallTimeout = 25 * time.Second

type promptHookConfig struct {
	loaded          bool
	add             []string
	excluded        []string
	entityFilter    bool
	defaultEntities []string
	serverURL       string
}

func resolvePromptConfig(opts hookOptions, workDirs []string, entry *hookLogEntry, stderr io.Writer) promptHookConfig {
	cfg, ok := loadPromptHookConfig(opts.configPath, entry, stderr)
	if !ok {
		return promptHookConfig{}
	}
	add, excluded := resolveConfiguredScopeSets(cfg, workDirs)
	entityFilter, defaultEntities := resolveConfiguredEntityFilter(cfg, workDirs)
	return promptHookConfig{
		loaded:          true,
		add:             add,
		excluded:        excluded,
		entityFilter:    entityFilter,
		defaultEntities: defaultEntities,
		serverURL:       cfg.ServerURL,
	}
}

func buildPromptRecallRequest(opts hookOptions, in promptHookInput, harness conversation.Harness, recallID string, st sessionState, activeScopes, defaultEntities []string, turns []query.Turn) remote.RecallRequest {
	workDir := ""
	if len(in.workDirs) > 0 {
		workDir = in.workDirs[0]
	}
	return remote.RecallRequest{Harness: harness, SessionID: in.sessionID, RecallID: recallID, Input: recall.Input{
		Prompt:          in.prompt,
		RecentTurns:     turns,
		WorkingDir:      workDir,
		ActiveScopes:    activeScopes,
		DefaultEntities: defaultEntities,
		KnownEntities:   st.KnownEntities,
		InjectedKeys:    st.InjectedKeys,
		Threshold:       opts.threshold,
		Limit:           opts.limit,
	}}
}

func recordPromptRecallResult(statePath string, activeScopes []string, out recall.Output, entry *hookLogEntry, stderr io.Writer) string {
	recordMissingEntities(entry, stderr, out.MissingEntities)
	applyPromptRecallLog(entry, out)
	if out.RawSearchFailed {
		entry.Status = "error"
	}
	for _, recErr := range out.Errors {
		appendEntryError(entry, errors.New(recErr))
		fmt.Fprintln(stderr, "mem4j hook:", recErr)
	}

	injectedKeys := typedKeysForItems(out.Reminders, out.Statements, out.Events)
	if len(injectedKeys) > 0 || out.KnownEntities != nil {
		if err := updateSessionState(statePath, func(cur *sessionState) {
			if len(injectedKeys) > 0 {
				cur.InjectedKeys = appendUniqueStrings(cur.InjectedKeys, injectedKeys)
				cur.Turn.InjectedKeys = appendUniqueStrings(cur.Turn.InjectedKeys, injectedKeys)
			}
			if out.KnownEntities != nil {
				cur.KnownEntities = out.KnownEntities
			}
		}); err != nil {
			appendEntryError(entry, err)
			fmt.Fprintln(stderr, "mem4j hook:", err)
		}
	}

	text := addRecallID(formatPromptContext(activeScopes, out.Reminders, out.Statements, out.Events), entry.RecallID)
	entry.InjectedChars += utf8.RuneCountInString(text)
	return text
}

type promptRecallFunc func(ctx context.Context, serverURL string, in remote.RecallRequest) (recall.Output, error)

func recallFromServer(ctx context.Context, serverURL string, in remote.RecallRequest) (recall.Output, error) {
	server, err := openServer(serverURL)
	if err != nil {
		return recall.Output{}, err
	}
	return server.PromptRecall(ctx, in)
}

func runSynchronousPromptHook(action string, opts hookOptions, in promptHookInput, statePath string, entry *hookLogEntry, stdout, stderr io.Writer, recallFn promptRecallFunc) {
	var turns []query.Turn
	var reason string
	harness := conversation.Claude
	if action == "codex-user-prompt" {
		harness = conversation.Codex
		recent, ordinal, skipReason, err := extractCodexPromptTurns(in.transcriptPath, in.prompt)
		if err != nil {
			appendEntryError(entry, fmt.Errorf("read transcript turns: %w", err))
			fmt.Fprintln(stderr, "mem4j hook:", err)
		} else {
			turns, entry.PromptOrdinal, reason = recent, ordinal, skipReason
		}
	} else {
		reason = nonUserPromptReason(in.prompt)
	}
	if reason != "" {
		st, _ := loadSessionState(statePath)
		entry.Turn = st.Turn.Index
		entry.Status = "skipped"
		entry.Reason = reason
		return
	}

	cfg := resolvePromptConfig(opts, in.workDirs, entry, stderr)

	var st sessionState
	if err := updateSessionState(statePath, func(cur *sessionState) {
		cur.Turn = turnState{
			Index:  cur.Turn.Index + 1,
			Prompt: in.prompt,
		}
		if cfg.loaded {
			cur.ExcludedScopes = cfg.excluded
			cur.applyConfiguredEntities(cfg.entityFilter, cfg.defaultEntities)
		}
		st = *cur
	}); err != nil {
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
		st, _ = loadSessionState(statePath)
	}
	if cfg.loaded {
		st.ExcludedScopes = cfg.excluded
		st.applyConfiguredEntities(cfg.entityFilter, cfg.defaultEntities)
	}
	entry.Turn = st.Turn.Index
	entry.PromptHash = promptHash(in.prompt)
	activeScopes := st.activeScopes(cfg.add)
	entry.ActiveScopes = activeScopes
	defaultEntities := st.DefaultEntities
	if len(defaultEntities) > 0 {
		entry.ActiveEntities = defaultEntities
	}

	var notifBlock string
	if action == "claude-user-prompt" {
		notifBlock = consumePromptNotifications(statePath, entry, stderr)
	}

	if !shouldRecallPrompt(in.prompt) {
		if notifBlock == "" {
			if entry.Status != "error" {
				entry.Status = "skipped"
			}
			entry.Reason = "short_prompt"
			return
		}
		if err := writeHookEventOutput(stdout, "UserPromptSubmit", notifBlock, ""); err != nil {
			entry.Status = "error"
			appendEntryError(entry, err)
			fmt.Fprintln(stderr, "mem4j hook:", err)
		}
		return
	}

	if action == "claude-user-prompt" {
		var turnErr error
		turns, turnErr = extractRecentTranscriptTurns(in.transcriptPath, in.prompt)
		// Claude Code may not have written the transcript yet at the first prompt.
		if turnErr != nil && !(st.Turn.Index == 1 && errors.Is(turnErr, os.ErrNotExist)) {
			appendEntryError(entry, fmt.Errorf("read transcript turns: %w", turnErr))
			fmt.Fprintln(stderr, "mem4j hook:", turnErr)
		}
	}

	// Single ceiling below the 30s hook timeout so consumed
	// notifications and fallback recall items are always written before exit.
	hookCtx, hookCancel := context.WithTimeout(context.Background(), promptRecallTimeout)
	defer hookCancel()

	entry.RecallID = recalllog.NewID()
	out, err := recallFn(hookCtx, cfg.serverURL, buildPromptRecallRequest(opts, in, harness, entry.RecallID, st, activeScopes, defaultEntities, turns))
	if err != nil {
		failOpenHook(false, entry, stdout, stderr, err)
		if notifBlock != "" {
			_ = writeHookEventOutput(stdout, "UserPromptSubmit", notifBlock, "")
		}
		return
	}

	promptMsg := recordPromptRecallResult(statePath, activeScopes, out, entry, stderr)
	authWarn := pendingSIWCAuthWarning(out, st.SIWCAuthWarned)
	if err := writeHookEventOutput(stdout, "UserPromptSubmit", prependNotificationBlock(notifBlock, promptMsg), authWarn); err != nil {
		entry.Status = "error"
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
	} else {
		updateSIWCAuthWarned(statePath, st.SIWCAuthWarned, authWarn, out, entry, stderr)
	}
}

func consumePromptNotifications(statePath string, entry *hookLogEntry, stderr io.Writer) string {
	notifs, notifErr := consumeNotifications(notificationPathForState(statePath))
	if notifErr != nil {
		entry.Status = "error"
		appendEntryError(entry, notifErr)
		fmt.Fprintln(stderr, "mem4j hook:", notifErr)
	}
	pending, pendingErr := consumePendingInstructions(pendingInstructionPathForState(statePath))
	if pendingErr != nil {
		entry.Status = "error"
		appendEntryError(entry, pendingErr)
		fmt.Fprintln(stderr, "mem4j hook:", pendingErr)
	}
	return prependNotificationBlock(formatNotificationBlock(notifs), formatPendingInstructionBlock(pending))
}
