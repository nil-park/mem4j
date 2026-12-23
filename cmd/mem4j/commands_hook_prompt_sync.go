package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/nil-park/mem4j/internal/claudecli"
)

const promptRecallTimeout = 25 * time.Second

type promptHookConfig struct {
	loaded          bool
	add             []string
	excluded        []string
	entityFilter    bool
	defaultEntities []string
	queryBackend    string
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
		queryBackend:    cfg.queryBackend(),
	}
}

func buildPromptRecallInput(opts hookOptions, in promptHookInput, st sessionState, activeScopes, defaultEntities []string, turns []claudecli.QueryTurn, queryBackend string) promptRecallInput {
	workDir := ""
	if len(in.workDirs) > 0 {
		workDir = in.workDirs[0]
	}
	return promptRecallInput{
		Prompt:          in.prompt,
		RecentTurns:     turns,
		WorkingDir:      workDir,
		ActiveScopes:    activeScopes,
		DefaultEntities: defaultEntities,
		KnownEntities:   st.KnownEntities,
		InjectedKeys:    st.InjectedKeys,
		QueryBackend:    queryBackend,
		Threshold:       opts.threshold,
		Limit:           opts.limit,
	}
}

func recordPromptRecallResult(statePath string, activeScopes []string, out promptRecallOutput, entry *hookLogEntry, stderr io.Writer) string {
	recordMissingEntities(entry, stderr, out.MissingEntities)
	applyPromptRecallLog(entry, out)
	if out.RawSearchFailed {
		entry.Status = "error"
	}
	for _, recErr := range out.Errors {
		appendEntryError(entry, recErr)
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

	return formatPromptContext(activeScopes, out.Reminders, out.Statements, out.Events)
}

func recallWithStore(ctx context.Context, s *store, opts hookOptions, action string, in promptRecallInput) (promptRecallOutput, error) {
	emb, err := newVertexEmbedder(ctx, opts.gcpCredPath)
	if err != nil {
		return promptRecallOutput{}, err
	}
	return runPromptRecall(ctx, in, defaultPromptRecallDeps(s, emb, action, in.QueryBackend)), nil
}

func runSynchronousPromptHook(action string, opts hookOptions, in promptHookInput, statePath string, entry *hookLogEntry, stdout, stderr io.Writer, recallFn func(context.Context, hookOptions, string, promptRecallInput) (promptRecallOutput, error)) {
	var turns []claudecli.QueryTurn
	var reason string
	if action == "codex-user-prompt" {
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
		if turnErr != nil {
			appendEntryError(entry, fmt.Errorf("read transcript turns: %w", turnErr))
			fmt.Fprintln(stderr, "mem4j hook:", turnErr)
		}
	}

	// Single ceiling below the 30s hook timeout so consumed
	// notifications and fallback recall items are always written before exit.
	hookCtx, hookCancel := context.WithTimeout(context.Background(), promptRecallTimeout)
	defer hookCancel()

	out, err := recallFn(hookCtx, opts, action, buildPromptRecallInput(opts, in, st, activeScopes, defaultEntities, turns, cfg.queryBackend))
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

func recallSynchronousPrompt(ctx context.Context, opts hookOptions, action string, in promptRecallInput) (promptRecallOutput, error) {
	storeCtx, storeCancel := context.WithTimeout(ctx, hookTimeout)
	s, closeStore, err := openStore(storeCtx, opts.credPath)
	storeCancel()
	if err != nil {
		return promptRecallOutput{}, err
	}
	defer closeStore()
	return recallWithStore(ctx, s, opts, action, in)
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
