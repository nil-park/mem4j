package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

func (b *viewStateBuilder) ingestAgyHookLog(e hookLogEntry) bool {
	name := "SessionStart hook"
	var extras []string
	if e.Event == "agy-pre-invocation" {
		if e.Status == "skipped" && e.Reason == "duplicate_turn" {
			return false
		}
		name = "PreInvocation hook"
		if e.Status == "ok" && len(e.MatchedKeys) == 0 {
			extras = append(extras, "no match")
		}
	} else if len(e.ActiveScopes) > 0 {
		extras = append(extras, fmt.Sprintf("scopes: %d", len(e.ActiveScopes)))
	}
	if e.Error != "" {
		extras = append(extras, e.Error)
	}
	b.addItem(viewItem{
		Turn:       -1,
		Timestamp:  e.Timestamp,
		Badge:      "hook",
		Mode:       "sync",
		Event:      e.Event,
		Message:    formatHookStatusWithExtra(name, e.Status, e.Reason, strings.Join(extras, ", "), e.DurationMs),
		DurationMs: e.DurationMs,
	})
	if e.Event == "agy-pre-invocation" && len(e.MatchedKeys) > 0 {
		b.addItem(viewItem{
			Turn:      -1,
			Timestamp: e.Timestamp,
			Badge:     "inject",
			Mode:      "sync",
			Event:     "inject",
			HookEvent: "PreInvocation",
			Message:   formatAgyRecallMessage(e),
		})
	}
	return true
}

func formatAgyRecallMessage(e hookLogEntry) string {
	var details []string
	if e.TopScore > 0 {
		details = append(details, fmt.Sprintf("top %.3f", e.TopScore))
	}
	var counts []string
	for _, kind := range []struct{ prefix, letter string }{{"reminder:", "R"}, {"statement:", "S"}, {"event:", "E"}} {
		n := 0
		for _, k := range e.MatchedKeys {
			if strings.HasPrefix(k, kind.prefix) {
				n++
			}
		}
		if n > 0 {
			counts = append(counts, fmt.Sprintf("%s%d", kind.letter, n))
		}
	}
	if len(counts) > 0 {
		details = append(details, strings.Join(counts, " "))
	}
	msg := "PreInvocation injected"
	if len(details) > 0 {
		msg += " (" + strings.Join(details, ", ") + ")"
	}
	return msg + " [" + strings.Join(e.MatchedKeys, ", ") + "]"
}

// alignAgyState assigns hook log rows and mem4j attachments (Turn -1) to the
// last prompt created at or before their time. agy hook logs carry no turn
// number, and a prompt queued during a turn is written to the transcript after
// the recall it triggered.
func alignAgyState(prompts []viewPrompt, items []viewItem, attachments []viewInjectAttachment) ([]viewItem, []viewInjectAttachment) {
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
