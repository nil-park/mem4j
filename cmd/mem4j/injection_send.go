package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/remote"
)

// promptClockSlack covers prompt times that are earlier than the hook. Codex
// gives a prompt the start time of its turn, which includes the SessionStart hook.
const promptClockSlack = time.Minute

// sendInjections reports the hook runs whose outcome is settled. The rest
// stay in the hook log until a later turn ends.
func sendInjections(ctx context.Context, serverURL string, job uploadJob, items []conversation.Item, entry *hookLogEntry, deps uploadDeps) error {
	runs, err := readHookLog(job.logPath, job.sessionID)
	if err != nil {
		return err
	}
	if !hasUnsentRecall(runs) {
		return nil
	}
	found, err := findInjections(job.harness, job.transcriptPath, job.sessionID)
	if err != nil {
		return fmt.Errorf("read transcript: %w", err)
	}
	for batch := range slices.Chunk(settledInjections(runs, items, found), remote.MaxInjections) {
		if err := deps.saveInjections(ctx, serverURL, remote.SaveInjectionsRequest{
			Harness: job.harness, SessionID: job.sessionID, Injections: batch,
		}); err != nil {
			return err
		}
		for _, inj := range batch {
			entry.SentRecallIDs = append(entry.SentRecallIDs, inj.RecallID)
		}
	}
	return nil
}

func readHookLog(logPath, sessionID string) ([]hookLogEntry, error) {
	path, _, err := resolveHookLogPath(logPath, sessionID)
	if err != nil {
		return nil, err
	}
	var runs []hookLogEntry
	err = eachTranscriptLine(path, func(line []byte) error {
		var run hookLogEntry
		if json.Unmarshal(line, &run) == nil {
			runs = append(runs, run)
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return runs, err
}

func sentRecalls(runs []hookLogEntry) map[string]bool {
	sent := map[string]bool{}
	for _, run := range runs {
		for _, id := range run.SentRecallIDs {
			sent[id] = true
		}
	}
	return sent
}

func hasUnsentRecall(runs []hookLogEntry) bool {
	sent := sentRecalls(runs)
	return slices.ContainsFunc(runs, func(run hookLogEntry) bool { return run.RecallID != "" && !sent[run.RecallID] })
}

func settledInjections(runs []hookLogEntry, items []conversation.Item, found map[string]transcriptInjection) []remote.Injection {
	sent := sentRecalls(runs)
	promptIDs := matchPrompts(runs, items, found)
	lastMatched := -1
	for i := range promptIDs {
		lastMatched = max(lastMatched, i)
	}
	var settled []remote.Injection
	for i, run := range runs {
		if run.RecallID == "" || sent[run.RecallID] {
			continue
		}
		promptID, inConversation := promptIDs[i]
		injection := found[run.RecallID]
		missingPrompt := run.PromptHash != "" && !inConversation
		missingText := textMissing(run, found)
		if (missingPrompt || missingText) && i >= lastMatched {
			continue // Without a later prompt, the harness can still write it.
		}
		at, err := time.Parse(time.RFC3339Nano, injection.time)
		if err != nil {
			if at, err = time.Parse(time.RFC3339Nano, run.Timestamp); err != nil {
				continue
			}
		}
		settled = append(settled, remote.Injection{
			RecallID: run.RecallID, Time: at.UTC(), HookEvent: harnessHookEvent(run.Event), DurationMs: run.DurationMs,
			Error: run.Error, Text: injection.text, CutFile: injection.cutFile, InstructionsOmitted: run.InstructionsOmitted,
			PromptID: promptID, Cancelled: missingPrompt,
		})
	}
	return settled
}

// textMissing reports that the transcript does not show what the hook returned.
func textMissing(run hookLogEntry, found map[string]transcriptInjection) bool {
	return run.InjectedChars > 0 && found[run.RecallID].text == ""
}

func harnessHookEvent(event string) string {
	switch {
	case strings.HasSuffix(event, "-session-start"):
		return "SessionStart"
	case event == "agy-pre-invocation":
		return "PreInvocation"
	default:
		return "UserPromptSubmit"
	}
}

// matchPrompts maps the index of a hook run to the ID of its prompt. A prompt
// takes the unused run with the same text that started closest to it, but a run
// that can still wait in the queue comes last. It starts from the last prompt,
// so that repeated prompts that waited in the queue keep their order.
func matchPrompts(runs []hookLogEntry, items []conversation.Item, found map[string]transcriptInjection) map[int]string {
	byHash := map[string][]int{}
	starts := map[int]time.Time{}
	for i, run := range runs {
		end, err := time.Parse(time.RFC3339Nano, run.Timestamp)
		if run.PromptHash == "" || err != nil {
			continue
		}
		byHash[run.PromptHash] = append(byHash[run.PromptHash], i)
		starts[i] = end.Add(-time.Duration(run.DurationMs) * time.Millisecond)
	}
	matched := map[int]string{}
	for _, item := range slices.Backward(items) {
		if item.Kind != conversation.KindPrompt {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, item.Time)
		if err != nil {
			continue
		}
		best := -1
		for _, i := range byHash[promptHash(item.Text)] {
			if _, used := matched[i]; used || starts[i].After(at.Add(promptClockSlack)) {
				continue
			}
			if best < 0 {
				best = i
				continue
			}
			waiting, bestWaiting := textMissing(runs[i], found), textMissing(runs[best], found)
			closer := at.Sub(starts[i]).Abs() < at.Sub(starts[best]).Abs()
			if (bestWaiting && !waiting) || (bestWaiting == waiting && closer) {
				best = i
			}
		}
		if best >= 0 {
			matched[best] = item.ID
		}
	}
	return matched
}
