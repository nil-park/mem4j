package main

import (
	"slices"
	"sort"
	"time"
)

type viewUserPromptLog struct {
	Turn      int
	Timestamp string
}

const cancelledPromptLogGap = time.Second

func parseViewTimestamp(ts string) (time.Time, bool) {
	if ts == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func mapPromptOrdinalsToTurns(prompts []viewPrompt, logs []viewUserPromptLog) []int {
	ordinalToTurn := make([]int, len(prompts)+1)
	logIdx := 0
	prevTurn := 0

	for i, p := range prompts {
		alignTS := p.Timestamp
		if p.alignTimestamp != "" {
			alignTS = p.alignTimestamp
		}
		promptT, okPrompt := parseViewTimestamp(alignTS)

		for logIdx < len(logs) {
			logT, okLog := parseViewTimestamp(logs[logIdx].Timestamp)
			if okPrompt && okLog && promptT.Sub(logT) > cancelledPromptLogGap {
				logIdx++
				continue
			}
			break
		}

		var turn int
		if logIdx < len(logs) {
			turn = logs[logIdx].Turn
			logIdx++
		} else {
			turn = prevTurn + 1
		}
		ordinalToTurn[i+1] = turn
		prevTurn = turn
	}
	return ordinalToTurn
}

func attachHookTurn(turn int, promptTurns []int) int {
	if turn <= 0 {
		return 0
	}
	if len(promptTurns) == 0 {
		return turn
	}
	idx, found := slices.BinarySearch(promptTurns, turn)
	if found {
		return turn
	}
	if idx == 0 {
		return 0
	}
	return promptTurns[idx-1]
}

func alignViewState(
	prompts []viewPrompt,
	items []viewItem,
	attachments []viewInjectAttachment,
	userPromptLogs []viewUserPromptLog,
) ([]viewPrompt, []viewItem, []viewInjectAttachment) {
	ordinalToTurn := mapPromptOrdinalsToTurns(prompts, userPromptLogs)

	mappedPrompts := make([]viewPrompt, len(prompts))
	promptTurns := make([]int, len(prompts))
	for i, p := range prompts {
		turn := ordinalToTurn[i+1]
		p.Turn = turn
		mappedPrompts[i] = p
		promptTurns[i] = turn
	}
	slices.Sort(promptTurns)

	mappedItems := make([]viewItem, len(items))
	for i, it := range items {
		if it.Category == "main" {
			if it.Turn > 0 && it.Turn < len(ordinalToTurn) {
				it.Turn = ordinalToTurn[it.Turn]
			}
		} else {
			it.Turn = attachHookTurn(it.Turn, promptTurns)
		}
		mappedItems[i] = it
	}

	mappedAttachments := make([]viewInjectAttachment, len(attachments))
	for i, att := range attachments {
		if att.Turn > 0 && att.Turn < len(ordinalToTurn) {
			att.Turn = ordinalToTurn[att.Turn]
		}
		mappedAttachments[i] = att
	}

	return mappedPrompts, mappedItems, mappedAttachments
}

// alignByTimestamp assigns hook log rows and mem4j attachments (Turn -1) to the
// last prompt created at or before their time. agy and Codex SessionStart logs
// carry no turn number, and an agy prompt queued during a turn is written to the
// transcript after the recall it triggered.
func alignByTimestamp(prompts []viewPrompt, items []viewItem, attachments []viewInjectAttachment) ([]viewItem, []viewInjectAttachment) {
	type promptTime struct {
		turn int
		at   time.Time
	}
	times := make([]promptTime, 0, len(prompts))
	for _, p := range prompts {
		if t, ok := parseViewTimestamp(p.Timestamp); ok {
			times = append(times, promptTime{turn: p.Turn, at: t})
		}
	}
	slices.SortStableFunc(times, func(a, b promptTime) int { return a.at.Compare(b.at) })
	turnAt := func(turn int, ts string) int {
		if turn >= 0 {
			return turn
		}
		if t, ok := parseViewTimestamp(ts); ok {
			if n := sort.Search(len(times), func(k int) bool { return times[k].at.After(t) }); n > 0 {
				return times[n-1].turn
			}
		}
		return 0
	}
	outItems := make([]viewItem, len(items))
	for i, it := range items {
		it.Turn = turnAt(it.Turn, it.Timestamp)
		outItems[i] = it
	}
	outAtts := make([]viewInjectAttachment, len(attachments))
	for i, att := range attachments {
		att.Turn = turnAt(att.Turn, att.Timestamp)
		outAtts[i] = att
	}
	return outItems, outAtts
}
