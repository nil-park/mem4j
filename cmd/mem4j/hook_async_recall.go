package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	asyncRecallFileName       = "mem4j-async-recall.jsonl"
	legacyAsyncRecallFileName = "mem4j-async-recall.json"
)

type asyncRecallResult struct {
	Turn       int         `json:"turn"`
	Query      string      `json:"query"`
	Reminders  []Reminder  `json:"reminders,omitempty"`
	Statements []Statement `json:"statements,omitempty"`
	Events     []Event     `json:"events,omitempty"`
}

func asyncRecallPathForState(statePath string) string {
	if statePath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(statePath), asyncRecallFileName)
}

func removeLegacyAsyncRecallFile(statePath string) {
	if statePath == "" {
		return
	}
	_ = os.Remove(filepath.Join(filepath.Dir(statePath), legacyAsyncRecallFileName))
}

func appendAsyncRecallResult(path string, res asyncRecallResult) error {
	return appendJSONLFile(path, res)
}

func consumeAsyncRecallQueue(path string) ([]asyncRecallResult, error) {
	return consumeJSONLQueue[asyncRecallResult](path, nil)
}

type asyncDeliveredBlock struct {
	query  string
	scopes []string
	keptR  []Reminder
	keptS  []Statement
	keptE  []Event
}

type asyncDrainOutcome struct {
	blocks      []asyncDeliveredBlock
	matchedR    []Reminder
	matchedS    []Statement
	matchedE    []Event
	addedKeys   []string
	droppedKeys []string
	queries     []string
	stale       []hookStaleAsyncRecall
}

func planAsyncQueueDrain(entries []asyncRecallResult, st sessionState) asyncDrainOutcome {
	var out asyncDrainOutcome
	injected := slices.Clone(st.InjectedKeys)
	for _, res := range entries {
		if res.Turn < st.Turn.Index-1 {
			out.stale = append(out.stale, hookStaleAsyncRecall{
				Turn:  res.Turn,
				Query: res.Query,
				Keys:  typedKeysForItems(res.Reminders, res.Statements, res.Events),
			})
			continue
		}
		out.matchedR = append(out.matchedR, res.Reminders...)
		out.matchedS = append(out.matchedS, res.Statements...)
		out.matchedE = append(out.matchedE, res.Events...)
		keptR, keptS, keptE, added, dropped := filterOutInjected(injected, res.Reminders, res.Statements, res.Events)
		out.droppedKeys = appendUniqueStrings(out.droppedKeys, dropped)
		if len(added) == 0 {
			continue
		}
		injected = appendUniqueStrings(injected, added)
		out.addedKeys = appendUniqueStrings(out.addedKeys, added)
		if q := strings.TrimSpace(res.Query); q != "" {
			out.queries = append(out.queries, q)
		}
		out.blocks = append(out.blocks, asyncDeliveredBlock{
			query:  res.Query,
			scopes: st.activeScopes(nil),
			keptR:  keptR,
			keptS:  keptS,
			keptE:  keptE,
		})
	}
	return out
}

func formatAsyncDrainBlocks(blocks []asyncDeliveredBlock) string {
	var parts []string
	for _, b := range blocks {
		if s := formatAsyncPromptContext(b.scopes, b.query, b.keptR, b.keptS, b.keptE); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}

func drainAsyncRecallQueue(statePath string, entry *hookLogEntry, stderr io.Writer) (asyncDrainOutcome, bool) {
	removeLegacyAsyncRecallFile(statePath)
	queuePath := asyncRecallPathForState(statePath)
	if queuePath == "" {
		return asyncDrainOutcome{}, false
	}
	entries, err := consumeAsyncRecallQueue(queuePath)
	if err != nil {
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
	}
	if len(entries) == 0 {
		return asyncDrainOutcome{}, false
	}

	var outcome asyncDrainOutcome
	lockErr := withStateLock(statePath, func() error {
		st, err := loadSessionState(statePath)
		if err != nil {
			return err
		}
		outcome = planAsyncQueueDrain(entries, st)
		if len(outcome.addedKeys) > 0 {
			st.InjectedKeys = appendUniqueStrings(st.InjectedKeys, outcome.addedKeys)
			st.Turn.InjectedKeys = appendUniqueStrings(st.Turn.InjectedKeys, outcome.addedKeys)
			return saveSessionState(statePath, st)
		}
		return nil
	})
	if lockErr != nil {
		appendEntryError(entry, lockErr)
		fmt.Fprintln(stderr, "mem4j hook:", lockErr)
		st, err := loadSessionState(statePath)
		if err != nil {
			return asyncDrainOutcome{}, false
		}
		outcome = planAsyncQueueDrain(entries, st)
	}
	return outcome, true
}

func deliverAsyncRecall(statePath string, entry *hookLogEntry, stdout, stderr io.Writer) bool {
	outcome, consumed := drainAsyncRecallQueue(statePath, entry, stderr)
	if !consumed {
		return false
	}
	if len(outcome.stale) > 0 {
		entry.StaleAsyncRecalls = outcome.stale
	}
	if len(outcome.addedKeys) == 0 {
		entry.DroppedKeys = outcome.droppedKeys
		if len(outcome.stale) > 0 {
			entry.Reason = "stale_async_recall"
		}
		return true
	}

	recordPromptMatches(entry, outcome.matchedR, outcome.matchedS, outcome.matchedE)
	entry.DroppedKeys = outcome.droppedKeys
	out := formatAsyncDrainBlocks(outcome.blocks)
	if err := writeHookAdditionalContext(stdout, "PostToolUse", out); err != nil {
		entry.Status = "error"
		appendEntryError(entry, err)
		fmt.Fprintln(stderr, "mem4j hook:", err)
	}
	return true
}

func drainPromptAsyncRecall(statePath string, entry *hookLogEntry, stderr io.Writer) string {
	outcome, consumed := drainAsyncRecallQueue(statePath, entry, stderr)
	if !consumed {
		return ""
	}
	if len(outcome.stale) > 0 {
		entry.StaleAsyncRecalls = outcome.stale
	}
	if len(outcome.addedKeys) == 0 {
		return ""
	}
	entry.AsyncInjectedKeys = outcome.addedKeys
	entry.AsyncQueries = outcome.queries
	return formatAsyncDrainBlocks(outcome.blocks)
}
