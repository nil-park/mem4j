package main

import (
	"fmt"
	"strings"
)

// ingestTimeAlignedHookLog records agy and Codex hook rows. Their logs carry no
// turn number, so the rows keep Turn -1 until alignByTimestamp places them.
func (b *viewStateBuilder) ingestTimeAlignedHookLog(e hookLogEntry) bool {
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
		HookStatus: e.Status,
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
