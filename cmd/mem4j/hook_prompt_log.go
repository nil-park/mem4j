package main

import (
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/openaiprice"
	"github.com/nil-park/mem4j/internal/recall"
)

func hookTokensFromRecall(u *recall.TokenUsage) *hookTokenUsage {
	if u == nil {
		return nil
	}
	return &hookTokenUsage{Input: u.Input, CacheRead: u.CacheRead, Output: u.Output}
}

func applyPromptRecallLog(entry *hookLogEntry, out recall.Output) {
	recordPromptMatches(entry, out.MatchedReminders, out.MatchedStatements, out.MatchedEvents)
	entry.DroppedKeys = appendUniqueStrings(entry.DroppedKeys, out.DroppedKeys)
	entry.QueryMs = out.QueryMs
	entry.QueryModel = out.QueryModel
	entry.QueryTokens = hookTokensFromRecall(out.QueryTokens)
	if t := out.QueryTokens; t != nil {
		entry.QueryCostUSD = openaiprice.Cost(out.QueryModel, t.Input, t.CacheRead, t.Output)
	}
	entry.QueryEntities = out.QueryEntities
	entry.QueryTerms = out.QueryTerms
	entry.QueryError = out.QueryError
	entry.RecallMs = out.RecallMs
	entry.DecisionMs = out.DecisionMs
	entry.DecisionModel = out.DecisionModel
	entry.DecisionTokens = hookTokensFromRecall(out.DecisionTokens)
	entry.DecisionCostUSD = out.DecisionCostUSD
	entry.DecisionCandidates = out.DecisionCandidates
	entry.DecisionScores = out.DecisionScores
	entry.DecisionKept = out.DecisionKept
	entry.DecisionDropped = out.DecisionDropped
	entry.DecisionFallback = out.DecisionFallback
	entry.DecisionError = out.DecisionError
}

func typedKeysForItems(reminders []graph.Reminder, statements []graph.Statement, events []graph.Event) []string {
	keys := make([]string, 0, len(reminders)+len(statements)+len(events))
	for _, r := range reminders {
		keys = append(keys, "reminder:"+r.Key)
	}
	for _, s := range statements {
		keys = append(keys, "statement:"+s.Key)
	}
	for _, e := range events {
		keys = append(keys, "event:"+e.Key)
	}
	return keys
}
