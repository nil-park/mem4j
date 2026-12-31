package web

import (
	"math"
	"slices"

	"github.com/nil-park/mem4j/internal/distill"
)

// usageRow sums up what one kind of background work used in a session.
type usageRow struct {
	Name         string         `json:"name"`
	Tokens       distill.Tokens `json:"tokens"`
	CostUSD      float64        `json:"costUsd"`
	LatencyP50Ms float64        `json:"latencyP50Ms,omitempty"`
	LatencyP90Ms float64        `json:"latencyP90Ms,omitempty"`

	latencies []float64
}

func (u *usageRow) add(tokens distill.Tokens, costUSD, ms float64) {
	u.Tokens.Input += tokens.Input
	u.Tokens.CacheRead += tokens.CacheRead
	u.Tokens.CacheWrite += tokens.CacheWrite
	u.Tokens.Output += tokens.Output
	u.CostUSD += costUSD
	if ms > 0 {
		u.latencies = append(u.latencies, ms)
	}
}

func (u *usageRow) addRecall(record *recallRecord) {
	if record == nil {
		return
	}
	var tokens distill.Tokens
	if t := record.Tokens; t != nil {
		tokens = distill.Tokens{Input: t.Input, CacheRead: t.CacheRead, Output: t.Output}
	}
	u.add(tokens, record.CostUSD, record.Ms)
}

func recallUsage(recalls []*recall) []usageRow {
	query, decision := usageRow{Name: "Query"}, usageRow{Name: "Decision"}
	for _, r := range recalls {
		query.addRecall(r.Query)
		decision.addRecall(r.Decision)
	}
	return []usageRow{query.withLatency(), decision.withLatency()}
}

func distillUsage(runs []runView) usageRow {
	usage := usageRow{Name: "Distill"}
	for _, run := range runs {
		var ms float64
		if run.Model != "" && run.FinishedAt != nil {
			ms = float64(run.FinishedAt.Sub(run.StartedAt).Milliseconds())
		}
		usage.add(run.tokens, run.CostUSD, ms)
	}
	return usage.withLatency()
}

func totalUsage(rows []usageRow) usageRow {
	total := usageRow{Name: "Total"}
	for _, row := range rows {
		total.add(row.Tokens, row.CostUSD, 0)
	}
	return total
}

func (u usageRow) withLatency() usageRow {
	slices.Sort(u.latencies)
	u.LatencyP50Ms, u.LatencyP90Ms = percentile(u.latencies, 0.5), percentile(u.latencies, 0.9)
	return u
}

// percentile uses the nearest rank. It returns 0 without values.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[int(math.Ceil(p*float64(len(sorted))))-1]
}
