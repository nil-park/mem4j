package web

import (
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
	"github.com/nil-park/mem4j/internal/recalllog"
)

func TestUsageSumsEachKindOfWork(t *testing.T) {
	query := func(ms float64) *recallRecord {
		return &recallRecord{Ms: ms, CostUSD: 0.5, Tokens: &recalllog.Tokens{Input: 10, CacheRead: 5, Output: 1}}
	}
	rows := recallUsage([]*recall{
		{Query: query(300), Decision: &recallRecord{Ms: 40, Tokens: &recalllog.Tokens{Input: 7}}},
		{Query: query(100)}, {Query: query(200)},
		{Query: &recallRecord{Failed: true}}, // failed before the call
		{Inject: &recallRecord{}},
	})
	finished := start.Add(90 * time.Second)
	run := newRunView(distill.Run{
		Model: "m", StartedAt: start, FinishedAt: &finished, CostUSD: 2,
		ModelCalls: []distill.ModelCall{
			{Tokens: distill.Tokens{Input: 1, CacheRead: 2, CacheWrite: 3, Output: 4}},
			{Tokens: distill.Tokens{Input: 10, CacheRead: 20, CacheWrite: 30, Output: 40}},
		},
	}, gcs.Object{}, start)
	skipped := runView{StartedAt: start, FinishedAt: &finished} // without a model
	rows = append(rows, distillUsage([]runView{run, skipped}))
	rows = append(rows, totalUsage(rows))

	want := []usageRow{
		{Name: "Query", Tokens: distill.Tokens{Input: 30, CacheRead: 15, Output: 3}, CostUSD: 1.5, LatencyP50Ms: 200, LatencyP90Ms: 300},
		{Name: "Decision", Tokens: distill.Tokens{Input: 7}, LatencyP50Ms: 40, LatencyP90Ms: 40},
		{Name: "Distill", Tokens: distill.Tokens{Input: 11, CacheRead: 22, CacheWrite: 33, Output: 44}, CostUSD: 2, LatencyP50Ms: 90000, LatencyP90Ms: 90000},
		{Name: "Total", Tokens: distill.Tokens{Input: 48, CacheRead: 37, CacheWrite: 33, Output: 47}, CostUSD: 3.5},
	}
	for i, got := range rows {
		got.latencies = nil
		if got.Name != want[i].Name || got.Tokens != want[i].Tokens || got.CostUSD != want[i].CostUSD ||
			got.LatencyP50Ms != want[i].LatencyP50Ms || got.LatencyP90Ms != want[i].LatencyP90Ms {
			t.Errorf("got  %+v\nwant %+v", got, want[i])
		}
	}
}
