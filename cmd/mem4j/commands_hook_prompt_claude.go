package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/nil-park/mem4j/internal/claudecli"
)

func runClaudePromptHook(opts hookOptions, in promptHookInput, statePath string, entry *hookLogEntry, stdout, stderr io.Writer) {
	if reason := nonUserPromptReason(in.prompt); reason != "" {
		st, _ := loadSessionState(statePath)
		entry.Turn = st.Turn.Index
		entry.Status = "skipped"
		entry.Reason = reason
		return
	}

	cfg, cfgLoaded := loadPromptHookConfig(opts.configPath, entry, stderr)
	var cfgAdd, cfgExcluded, cfgDefaultEntities []string
	var cfgEntityFilter bool
	if cfgLoaded {
		cfgAdd, cfgExcluded = resolveConfiguredScopeSets(cfg, in.workDirs)
		cfgEntityFilter, cfgDefaultEntities = resolveConfiguredEntityFilter(cfg, in.workDirs)
	}

	var st sessionState
	if err := updateSessionState(statePath, func(cur *sessionState) {
		cur.Turn = turnState{
			Index:  cur.Turn.Index + 1,
			Prompt: in.prompt,
		}
		if cfgLoaded {
			cur.ExcludedScopes = cfgExcluded
			cur.applyConfiguredEntities(cfgEntityFilter, cfgDefaultEntities)
		}
		st = *cur
	}); err != nil {
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
		st, _ = loadSessionState(statePath)
	}
	if cfgLoaded {
		st.ExcludedScopes = cfgExcluded
		st.applyConfiguredEntities(cfgEntityFilter, cfgDefaultEntities)
	}
	entry.Turn = st.Turn.Index
	activeScopes := st.activeScopes(cfgAdd)
	entry.ActiveScopes = activeScopes
	entityState := st.entityState()
	recordEntityFilterLog(entry, entityState)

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
	notifBlock := prependNotificationBlock(formatNotificationBlock(notifs), formatPendingInstructionBlock(pending))

	if !shouldRecallPrompt(in.prompt) {
		asyncBlock := drainPromptAsyncRecall(statePath, entry, stderr)
		out := prependNotificationBlock(notifBlock, asyncBlock)
		if out == "" {
			if entry.Status != "error" {
				entry.Status = "skipped"
			}
			entry.Reason = "short_prompt"
			return
		}
		if err := writeHookAdditionalContext(stdout, "UserPromptSubmit", out); err != nil {
			entry.Status = "error"
			appendEntryError(entry, err)
			fmt.Fprintln(stderr, "mem4j hook:", err)
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	s, closeStore, err := openStore(ctx, opts.credPath)
	if err != nil {
		failOpenHook(false, entry, stdout, stderr, err)
		asyncBlock := drainPromptAsyncRecall(statePath, entry, stderr)
		if out := prependNotificationBlock(notifBlock, asyncBlock); out != "" {
			_ = writeHookAdditionalContext(stdout, "UserPromptSubmit", out)
		}
		return
	}
	defer closeStore()

	reminders, statements, events, err := recallPromptItems(ctx, s, opts, activeScopes, entityState, in.prompt)
	if err != nil {
		failOpenHook(false, entry, stdout, stderr, err)
		asyncBlock := drainPromptAsyncRecall(statePath, entry, stderr)
		if out := prependNotificationBlock(notifBlock, asyncBlock); out != "" {
			_ = writeHookAdditionalContext(stdout, "UserPromptSubmit", out)
		}
		return
	}
	recordPromptMatches(entry, reminders, statements, events)

	newR, newS, newE, _, dupDropped := filterOutInjected(st.InjectedKeys, reminders, statements, events)
	entry.DroppedKeys = dupDropped

	outcome, judgeErr := runJudgeFilter(context.Background(), in.prompt, activeScopes, newS, newE, claudecli.RunJudge)
	entry.JudgeMs = outcome.judgeMs
	entry.JudgeModel = claudecli.JudgeModel
	entry.JudgeTokens = tokenUsageFromCLI(outcome.metrics.Tokens)
	entry.JudgeCostUSD = outcome.metrics.CostUSD
	entry.JudgeCandidates = outcome.candidateKeys
	entry.JudgeKept = outcome.keptKeys
	entry.JudgeDropped = outcome.droppedKeys
	entry.Augment = boolPtr(outcome.augment)
	if judgeErr != nil {
		appendEntryError(entry, judgeErr)
		fmt.Fprintln(stderr, "mem4j hook:", judgeErr)
	}

	injectedKeys := typedKeysForItems(newR, outcome.keptStatements, outcome.keptEvents)
	if len(injectedKeys) > 0 {
		if err := updateSessionState(statePath, func(cur *sessionState) {
			cur.InjectedKeys = appendUniqueStrings(cur.InjectedKeys, injectedKeys)
			cur.Turn.InjectedKeys = appendUniqueStrings(cur.Turn.InjectedKeys, injectedKeys)
		}); err != nil {
			appendEntryError(entry, err)
			fmt.Fprintln(stderr, "mem4j hook:", err)
		}
	}

	if shouldStartAugmentWorker(cfg, in.workDirs, outcome.augment) {
		launchAugmentWorker(opts, in, statePath, st, activeScopes, entityState, entry, stderr)
	}

	asyncBlock := drainPromptAsyncRecall(statePath, entry, stderr)
	promptMsg := formatPromptContext(activeScopes, newR, outcome.keptStatements, outcome.keptEvents)
	out := prependNotificationBlock(notifBlock, prependNotificationBlock(promptMsg, asyncBlock))
	if err := writeHookAdditionalContext(stdout, "UserPromptSubmit", out); err != nil {
		entry.Status = "error"
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
	}
}

func shouldStartAugmentWorker(cfg hookConfig, workDirs []string, judgeAugment bool) bool {
	return cfg.autoMemoryEnabledFor(workDirs) && judgeAugment
}

func buildAugmentJob(opts hookOptions, in promptHookInput, statePath string, turnIndex int, activeScopes []string, entityState sessionEntityState) augmentJob {
	return augmentJob{
		SessionID:      in.sessionID,
		StatePath:      statePath,
		TranscriptPath: in.transcriptPath,
		WorkDirs:       in.workDirs,
		Prompt:         in.prompt,
		TurnIndex:      turnIndex,
		ActiveScopes:   activeScopes,
		EntityFilter:   entityState.enabled,
		ActiveEntities: entityState.active,
		LogPath:        opts.logPath,
		StateDir:       opts.stateDir,
		ConfigPath:     opts.configPath,
		CredPath:       opts.credPath,
		GCPCredPath:    opts.gcpCredPath,
		Threshold:      opts.threshold,
		Limit:          opts.limit,
	}
}

func launchAugmentWorker(opts hookOptions, in promptHookInput, statePath string, st sessionState, activeScopes []string, entityState sessionEntityState, entry *hookLogEntry, stderr io.Writer) {
	if in.sessionID == "" || statePath == "" {
		return
	}
	jobPath := augmentJobPathForState(statePath, st.Turn.Index)
	job := buildAugmentJob(opts, in, statePath, st.Turn.Index, activeScopes, entityState)
	if err := saveAugmentJob(jobPath, job); err != nil {
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
		return
	}
	if err := startDetachedAugmentWorker(jobPath); err != nil {
		_ = os.Remove(jobPath)
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
		return
	}
	entry.WorkerStarted = true
}
