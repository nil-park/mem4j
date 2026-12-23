package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/claudecli"
)

func TestPromptRecallQueryModelAndCost(t *testing.T) {
	for _, tc := range []struct {
		action, model string
		queryFn       func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error)
		reportedCost  float64
		wantCost      float64
	}{
		{"claude-user-prompt", "sonnet", claudecli.RunQuery, 0.003, 0.003},
		{"codex-user-prompt", "gpt-6.2-sol", claudecli.RunCodexQuery, 0, 0.006822},
		{"agy-pre-invocation", "gemini-helium-low", claudecli.RunAgyQuery, 0, 0.0051165},
	} {
		t.Run(tc.action, func(t *testing.T) {
			deps := defaultPromptRecallDeps(&store{}, &vertexEmbedder{}, tc.action, queryBackendCLI)
			if reflect.ValueOf(deps.queryFn).Pointer() != reflect.ValueOf(tc.queryFn).Pointer() {
				t.Fatal("incorrect query function selected")
			}
			deps.listEntities = func(context.Context) ([]Entity, error) { return nil, nil }
			deps.embedFn = func(context.Context, string) ([]float64, error) { return []float64{1}, nil }
			deps.recallStatements = func(context.Context, []string, []float64, float64, int) ([]Statement, error) {
				return nil, nil
			}
			deps.recallEvents = func(context.Context, []string, []float64, float64, int) ([]Event, error) {
				return nil, nil
			}
			for _, fail := range []bool{false, true} {
				deps.queryFn = func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
					if fail {
						return claudecli.QueryResult{}, claudecli.CallMetrics{}, func() {}, errors.New("query failed")
					}
					return claudecli.QueryResult{}, claudecli.CallMetrics{
						Tokens:  claudecli.TokenUsage{InputTokens: 2990, CacheReadInputTokens: 5120, OutputTokens: 33},
						CostUSD: tc.reportedCost,
					}, func() {}, nil
				}
				out := runPromptRecall(t.Context(), promptRecallInput{Prompt: "check"}, deps)
				entry := hookLogEntry{}
				applyPromptRecallLog(&entry, out)
				if entry.QueryModel != tc.model {
					t.Fatalf("fail=%v model=%q, want %q", fail, entry.QueryModel, tc.model)
				}
				if fail {
					if entry.QueryError == "" || entry.QueryCostUSD != 0 || entry.QueryTokens != nil {
						t.Fatalf("failed query log = %+v", entry)
					}
				} else if entry.QueryError != "" || math.Abs(entry.QueryCostUSD-tc.wantCost) > 1e-9 ||
					entry.QueryTokens == nil || entry.QueryTokens.Input != 2990 || entry.QueryTokens.CacheRead != 5120 || entry.QueryTokens.Output != 33 {
					t.Fatalf("query log = %+v, want cost %f", entry, tc.wantCost)
				}
			}
		})
	}
}

func TestSanitizeQueryResultAndCapCandidates(t *testing.T) {
	known := map[string]struct{}{
		"e1": {}, "e2": {}, "e3": {}, "e4": {}, "e5": {}, "def": {},
	}
	res := sanitizeQueryResult(claudecli.QueryResult{
		Entities: []string{"unknown", "def", "e1", "e1", "e2", "e3", "e4"},
		Queries:  []string{"", "  q1  ", "q1", "q2", "q3", "q4", "q5"},
	}, known, []string{"def"})
	if !slices.Equal(res.Entities, []string{"e1", "e2", "e3"}) {
		t.Fatalf("entities = %v, want [e1 e2 e3]", res.Entities)
	}
	if !slices.Equal(res.Queries, []string{"q1", "q2", "q3", "q4"}) {
		t.Fatalf("queries = %v, want [q1 q2 q3 q4]", res.Queries)
	}

	var stmts []Statement
	for i := range 105 {
		stmts = append(stmts, Statement{Key: fmt.Sprintf("s%03d", i), Score: float64(i) / 1000.0})
	}
	stmts = append(stmts, Statement{Key: "s000", Score: 0.99})
	stmts = append(stmts, Statement{Key: "dup", Score: 0.95})

	cands, dupDropped := buildCandidates([]string{"statement:dup"}, stmts, nil)
	cands = capCandidates(cands, maxDecisionCandidates)
	if len(cands) != 100 {
		t.Fatalf("len(cands) = %d, want 100", len(cands))
	}
	if cands[0].typedKey != "statement:s000" || cands[0].score != 0.99 {
		t.Fatalf("top candidate = %+v, want s000 score 0.99", cands[0])
	}
	if !slices.Equal(dupDropped, []string{"statement:dup"}) {
		t.Fatalf("dupDropped = %v, want [statement:dup]", dupDropped)
	}
}

func TestCandidateCapRanksStatementsAndEventsBySimilarity(t *testing.T) {
	var stmts []Statement
	for i := range 70 {
		stmts = append(stmts, Statement{Key: fmt.Sprintf("s%02d", i)})
	}
	var events []Event
	for i := range 100 {
		events = append(events, Event{Key: fmt.Sprintf("e%02d", i), OccurredAt: fmt.Sprintf("2026-12-%02d", (i%28)+1)})
	}
	var gotVecs [][]float64
	deps := promptRecallDeps{
		listEntities: func(context.Context) ([]Entity, error) { return []Entity{{Name: "repo-a"}}, nil },
		queryFn: func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
			return claudecli.QueryResult{Entities: []string{"repo-a"}, Queries: []string{"q1"}}, claudecli.CallMetrics{}, func() {}, nil
		},
		embedFn: func(_ context.Context, text string) ([]float64, error) {
			if text == "q1" {
				return []float64{2}, nil
			}
			return []float64{1}, nil
		},
		recallReminders:  func(context.Context, []string, []float64, float64, int) ([]Reminder, error) { return nil, nil },
		recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) { return nil, nil },
		recallEvents:     func(context.Context, []string, []float64, float64, int) ([]Event, error) { return nil, nil },
		listStatements:   func(context.Context, string) ([]Statement, error) { return stmts, nil },
		listEvents:       func(context.Context, string) ([]Event, error) { return events, nil },
		scoreByKeys: func(_ context.Context, stmtKeys, eventKeys []string, queryVecs [][]float64) (map[string]float64, error) {
			gotVecs = queryVecs
			scores := make(map[string]float64, len(stmtKeys)+len(eventKeys))
			for i, k := range stmtKeys {
				scores["statement:"+k] = 0.9 - float64(i)*0.005
			}
			for i, k := range eventKeys {
				scores["event:"+k] = 0.85 - float64(i)*0.005
			}
			return scores, nil
		},
		decideFn: func(_ context.Context, _ string, cands []decisionCandidate) (decisionResult, error) {
			sc := make(map[string]float64, len(cands))
			for _, c := range cands {
				sc[c.TypedKey] = 0.1
			}
			return decisionResult{Scores: sc}, nil
		},
	}

	out := runPromptRecall(context.Background(), promptRecallInput{Prompt: "raw", Threshold: 0.75, Limit: 5}, deps)
	if len(out.DecisionCandidates) != 100 {
		t.Fatalf("len(DecisionCandidates) = %d, want 100", len(out.DecisionCandidates))
	}
	if len(gotVecs) != 1 || gotVecs[0][0] != 2 {
		t.Fatalf("expected query term vector [2] used for scoring, got %v", gotVecs)
	}
	stmtCount, eventCount := 0, 0
	for _, k := range out.DecisionCandidates {
		if strings.HasPrefix(k, "statement:") {
			stmtCount++
		} else if strings.HasPrefix(k, "event:") {
			eventCount++
		}
	}
	if stmtCount == 0 || eventCount == 0 {
		t.Fatalf("expected mixed statements and events in top 100, got statements=%d events=%d", stmtCount, eventCount)
	}
}

func TestRunPromptRecallUsesCachedEntitiesImmediatelyAndValidatesFresh(t *testing.T) {
	listRelease := make(chan struct{})
	queryStarted := make(chan struct{})
	var seenInput claudecli.QueryInput

	deps := promptRecallDeps{
		listEntities: func(context.Context) ([]Entity, error) {
			<-listRelease
			return []Entity{{Name: "kept-fresh"}, {Name: "new-fresh"}}, nil
		},
		queryFn: func(_ context.Context, in claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
			seenInput = in
			close(queryStarted)
			return claudecli.QueryResult{
				Entities: []string{"removed-stale", "kept-fresh"},
				Queries:  []string{"hook timeout"},
			}, claudecli.CallMetrics{}, func() {}, nil
		},
		embedFn:          func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
		recallReminders:  func(context.Context, []string, []float64, float64, int) ([]Reminder, error) { return nil, nil },
		recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) { return nil, nil },
		recallEvents:     func(context.Context, []string, []float64, float64, int) ([]Event, error) { return nil, nil },
		listStatements:   func(context.Context, string) ([]Statement, error) { return nil, nil },
		listEvents:       func(context.Context, string) ([]Event, error) { return nil, nil },
		decideFn: func(context.Context, string, []decisionCandidate) (decisionResult, error) {
			return decisionResult{}, nil
		},
	}

	done := make(chan promptRecallOutput, 1)
	go func() {
		done <- runPromptRecall(context.Background(), promptRecallInput{
			Prompt:        "check",
			KnownEntities: []string{"removed-stale", "kept-fresh"},
			Threshold:     0.75,
			Limit:         5,
		}, deps)
	}()

	select {
	case <-queryStarted:
	case <-time.After(time.Second):
		t.Fatal("queryFn did not start immediately when KnownEntities cache was provided")
	}
	close(listRelease)

	out := <-done
	if !slices.Equal(seenInput.Entities, []string{"kept-fresh", "removed-stale"}) {
		t.Fatalf("queryFn input entities = %v", seenInput.Entities)
	}
	if !slices.Equal(out.QueryEntities, []string{"kept-fresh"}) {
		t.Fatalf("expected removed-stale dropped after fresh validation, got %v", out.QueryEntities)
	}
	if !slices.Equal(out.KnownEntities, []string{"kept-fresh", "new-fresh"}) {
		t.Fatalf("expected fresh KnownEntities returned, got %v", out.KnownEntities)
	}
}

func TestRunPromptRecallFallsBackToCachedEntitiesWhenRefreshFails(t *testing.T) {
	var listedMu sync.Mutex
	var listed []string
	deps := promptRecallDeps{
		listEntities: func(context.Context) ([]Entity, error) {
			return nil, errors.New("listEntities failed")
		},
		queryFn: func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
			return claudecli.QueryResult{
				Entities: []string{"a", "ghost"},
				Queries:  []string{"q1"},
			}, claudecli.CallMetrics{}, func() {}, nil
		},
		embedFn:          func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
		recallReminders:  func(context.Context, []string, []float64, float64, int) ([]Reminder, error) { return nil, nil },
		recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) { return nil, nil },
		recallEvents:     func(context.Context, []string, []float64, float64, int) ([]Event, error) { return nil, nil },
		listStatements: func(_ context.Context, entity string) ([]Statement, error) {
			listedMu.Lock()
			listed = append(listed, entity)
			listedMu.Unlock()
			return []Statement{{Key: "s-" + entity}}, nil
		},
		listEvents: func(context.Context, string) ([]Event, error) { return nil, nil },
		decideFn: func(_ context.Context, _ string, cands []decisionCandidate) (decisionResult, error) {
			sc := make(map[string]float64, len(cands))
			for _, c := range cands {
				sc[c.TypedKey] = 0.8
			}
			return decisionResult{Scores: sc}, nil
		},
	}

	out := runPromptRecall(context.Background(), promptRecallInput{
		Prompt:          "check",
		KnownEntities:   []string{"a", "def"},
		DefaultEntities: []string{"def", "missing"},
		Threshold:       0.75,
		Limit:           5,
	}, deps)
	if out.KnownEntities != nil {
		t.Fatalf("failed refresh must not overwrite KnownEntities, got %v", out.KnownEntities)
	}
	if !slices.Equal(out.QueryEntities, []string{"a"}) || !slices.Equal(out.QueryTerms, []string{"q1"}) {
		t.Fatalf("cached validation failed: entities=%v terms=%v", out.QueryEntities, out.QueryTerms)
	}
	slices.Sort(listed)
	if !slices.Equal(listed, []string{"a", "def"}) {
		t.Fatalf("expected listStatements for [a def], got %v", listed)
	}
	if len(out.Errors) == 0 || !strings.Contains(out.Errors[0].Error(), "listEntities failed") {
		t.Fatalf("expected listEntities error preserved in Errors, got %v", out.Errors)
	}
}

func TestRunPromptRecallFullFlowAndThreshold(t *testing.T) {
	var seenQueryInput claudecli.QueryInput
	var seenDecisionCandidates []string
	cleanedUp := false

	deps := promptRecallDeps{
		listEntities: func(context.Context) ([]Entity, error) {
			return []Entity{{Name: "mem4j"}, {Name: "mem4j 리포지토리"}, {Name: "other"}}, nil
		},
		queryFn: func(_ context.Context, in claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
			seenQueryInput = in
			return claudecli.QueryResult{
				Entities: []string{"mem4j 리포지토리", "ghost"},
				Queries:  []string{"hook timeout"},
			}, claudecli.CallMetrics{Tokens: claudecli.TokenUsage{InputTokens: 100, OutputTokens: 20}, CostUSD: 0.003}, func() { cleanedUp = true }, nil
		},
		embedFn: func(_ context.Context, text string) ([]float64, error) {
			if text == "hook timeout" {
				return []float64{2}, nil
			}
			return []float64{1}, nil
		},
		recallReminders: func(context.Context, []string, []float64, float64, int) ([]Reminder, error) {
			return []Reminder{{Key: "r1", Title: "rem", Score: 0.9}}, nil
		},
		recallStatements: func(_ context.Context, entities []string, vec []float64, _ float64, _ int) ([]Statement, error) {
			if len(entities) != 0 {
				t.Fatalf("expected global semantic search, got entities=%v", entities)
			}
			if vec[0] == 2 {
				return []Statement{{Key: "s-query", Title: "q match", Score: 0.85}}, nil
			}
			return []Statement{
				{Key: "s-raw", Title: "raw match", Score: 0.80},
				{Key: "s-injected", Title: "already injected", Score: 0.95},
			}, nil
		},
		recallEvents: func(_ context.Context, entities []string, _ []float64, _ float64, _ int) ([]Event, error) {
			if len(entities) != 0 {
				t.Fatalf("expected global event search, got entities=%v", entities)
			}
			return nil, nil
		},
		listStatements: func(_ context.Context, entity string) ([]Statement, error) {
			if entity == "mem4j" {
				return []Statement{{Key: "s-def", Title: "default item"}}, nil
			}
			return nil, nil
		},
		listEvents: func(_ context.Context, entity string) ([]Event, error) {
			if entity == "mem4j 리포지토리" {
				return []Event{{Key: "e-sel", Title: "selected event", OccurredAt: "2026-12-20"}}, nil
			}
			return nil, nil
		},
		decideFn: func(_ context.Context, _ string, cands []decisionCandidate) (decisionResult, error) {
			for _, c := range cands {
				seenDecisionCandidates = append(seenDecisionCandidates, c.TypedKey)
			}
			return decisionResult{
				Scores: map[string]float64{
					"statement:s-query": 0.4,
					"statement:s-raw":   0.3999,
					"statement:s-def":   0.8,
					"event:e-sel":       0.5,
				},
				InputTokens: 500,
				CostUSD:     decisionCostUSD(500),
			}, nil
		},
	}

	out := runPromptRecall(context.Background(), promptRecallInput{
		Prompt:          "check timeout",
		RecentTurns:     []claudecli.QueryTurn{{User: "u1", Assistant: "a1"}},
		WorkingDir:      "C:/Git/mem4j",
		ActiveScopes:    []string{"repo-a"},
		DefaultEntities: []string{"mem4j", "missing-def"},
		InjectedKeys:    []string{"statement:s-injected"},
		Threshold:       0.75,
		Limit:           5,
	}, deps)

	if !cleanedUp {
		t.Fatal("expected query cleanup to be called")
	}
	if out.RawSearchFailed {
		t.Fatal("unexpected RawSearchFailed on success")
	}
	if !slices.Equal(seenQueryInput.DefaultEntities, []string{"mem4j"}) || !slices.Equal(out.MissingEntities, []string{"missing-def"}) {
		t.Fatalf("default/missing mismatch: input=%v missing=%v", seenQueryInput.DefaultEntities, out.MissingEntities)
	}
	if !slices.Equal(out.QueryEntities, []string{"mem4j 리포지토리"}) || !slices.Equal(out.QueryTerms, []string{"hook timeout"}) {
		t.Fatalf("query log fields mismatch: entities=%v terms=%v", out.QueryEntities, out.QueryTerms)
	}
	if len(out.Reminders) != 1 || out.Reminders[0].Key != "r1" {
		t.Fatalf("reminders must bypass decision filter: %+v", out.Reminders)
	}
	if slices.Contains(seenDecisionCandidates, "statement:s-injected") {
		t.Fatalf("injected key leaked into decision candidates: %v", seenDecisionCandidates)
	}
	if !slices.Equal(out.DecisionKept, []string{"statement:s-query", "event:e-sel", "statement:s-def"}) {
		t.Fatalf("decisionKept = %v", out.DecisionKept)
	}
	if !slices.Equal(out.DecisionDropped, []string{"statement:s-raw"}) {
		t.Fatalf("decisionDropped = %v", out.DecisionDropped)
	}
	if out.QueryCostUSD != 0.003 || out.DecisionTokens == nil || out.DecisionTokens.Input != 500 || out.DecisionScores["statement:s-raw"] != 0.3999 {
		t.Fatalf("unexpected log metrics: %+v", out)
	}
}

func TestRunPromptRecallEmptyQueryBehavior(t *testing.T) {
	t.Run("no defaults skips lookup and decision", func(t *testing.T) {
		decideCalled := false
		var listCalled atomic.Bool
		deps := promptRecallDeps{
			listEntities: func(context.Context) ([]Entity, error) { return []Entity{{Name: "mem4j"}}, nil },
			queryFn: func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				return claudecli.QueryResult{}, claudecli.CallMetrics{}, func() {}, nil
			},
			embedFn: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			recallReminders: func(context.Context, []string, []float64, float64, int) ([]Reminder, error) {
				return []Reminder{{Key: "r1"}}, nil
			},
			recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) {
				return []Statement{{Key: "s-raw", Score: 0.9}}, nil
			},
			recallEvents:   func(context.Context, []string, []float64, float64, int) ([]Event, error) { return nil, nil },
			listStatements: func(context.Context, string) ([]Statement, error) { listCalled.Store(true); return nil, nil },
			listEvents:     func(context.Context, string) ([]Event, error) { listCalled.Store(true); return nil, nil },
			decideFn: func(context.Context, string, []decisionCandidate) (decisionResult, error) {
				decideCalled = true
				return decisionResult{}, nil
			},
		}
		out := runPromptRecall(context.Background(), promptRecallInput{Prompt: "thanks", ActiveScopes: []string{"user-a"}, Threshold: 0.75, Limit: 5}, deps)
		if decideCalled || listCalled.Load() || len(out.Statements) != 0 || len(out.Events) != 0 || len(out.Reminders) != 1 {
			t.Fatalf("unexpected empty-query result: decide=%v list=%v out=%+v", decideCalled, listCalled.Load(), out)
		}
	})

	t.Run("with defaults evaluates defaults only and skips raw statements", func(t *testing.T) {
		var decKeys []string
		deps := promptRecallDeps{
			listEntities: func(context.Context) ([]Entity, error) { return []Entity{{Name: "repo-a"}}, nil },
			queryFn: func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				return claudecli.QueryResult{}, claudecli.CallMetrics{}, func() {}, nil
			},
			embedFn:         func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			recallReminders: func(context.Context, []string, []float64, float64, int) ([]Reminder, error) { return nil, nil },
			recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) {
				return []Statement{{Key: "s-raw", Score: 0.95}}, nil
			},
			recallEvents:   func(context.Context, []string, []float64, float64, int) ([]Event, error) { return nil, nil },
			listStatements: func(context.Context, string) ([]Statement, error) { return []Statement{{Key: "s-def"}}, nil },
			listEvents:     func(context.Context, string) ([]Event, error) { return nil, nil },
			decideFn: func(_ context.Context, _ string, cands []decisionCandidate) (decisionResult, error) {
				for _, c := range cands {
					decKeys = append(decKeys, c.TypedKey)
				}
				return decisionResult{Scores: map[string]float64{"statement:s-def": 0.6}}, nil
			},
		}
		out := runPromptRecall(context.Background(), promptRecallInput{Prompt: "next step", DefaultEntities: []string{"repo-a"}, Threshold: 0.75, Limit: 5}, deps)
		if !slices.Equal(decKeys, []string{"statement:s-def"}) || !slices.Equal(out.DecisionKept, []string{"statement:s-def"}) {
			t.Fatalf("expected only default candidates, decKeys=%v kept=%v", decKeys, out.DecisionKept)
		}
	})

	t.Run("empty query with defaults injects nothing when decision fails", func(t *testing.T) {
		deps := promptRecallDeps{
			listEntities: func(context.Context) ([]Entity, error) { return []Entity{{Name: "repo-a"}}, nil },
			queryFn: func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				return claudecli.QueryResult{}, claudecli.CallMetrics{}, func() {}, nil
			},
			embedFn: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			recallReminders: func(context.Context, []string, []float64, float64, int) ([]Reminder, error) {
				return []Reminder{{Key: "r1"}}, nil
			},
			recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) {
				return []Statement{{Key: "s-raw", Score: 0.99}}, nil
			},
			recallEvents:   func(context.Context, []string, []float64, float64, int) ([]Event, error) { return nil, nil },
			listStatements: func(context.Context, string) ([]Statement, error) { return []Statement{{Key: "s-def"}}, nil },
			listEvents:     func(context.Context, string) ([]Event, error) { return nil, nil },
			decideFn: func(context.Context, string, []decisionCandidate) (decisionResult, error) {
				return decisionResult{}, errors.New("HTTP 503")
			},
		}
		out := runPromptRecall(context.Background(), promptRecallInput{Prompt: "next step", ActiveScopes: []string{"user-a"}, DefaultEntities: []string{"repo-a"}, Threshold: 0.75, Limit: 5}, deps)
		if !out.DecisionFallback || len(out.Statements) != 0 || len(out.Events) != 0 || len(out.DecisionKept) != 0 || !slices.Equal(out.DecisionDropped, []string{"statement:s-def"}) {
			t.Fatalf("empty query decision failure leaked items: %+v", out)
		}
		if len(out.Reminders) != 1 {
			t.Fatalf("expected raw reminder preserved, got %+v", out.Reminders)
		}
	})
}

func TestRunPromptRecallFallbacksAndDeadline(t *testing.T) {
	t.Run("query failure still decides default entities and raw search", func(t *testing.T) {
		var decKeys []string
		deps := promptRecallDeps{
			listEntities: func(context.Context) ([]Entity, error) { return []Entity{{Name: "repo-a"}}, nil },
			queryFn: func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				return claudecli.QueryResult{}, claudecli.CallMetrics{}, func() {}, errors.New("claude query timed out after 10s")
			},
			embedFn:         func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			recallReminders: func(context.Context, []string, []float64, float64, int) ([]Reminder, error) { return nil, nil },
			recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) {
				return []Statement{{Key: "s-raw", Score: 0.8}}, nil
			},
			recallEvents:   func(context.Context, []string, []float64, float64, int) ([]Event, error) { return nil, nil },
			listStatements: func(context.Context, string) ([]Statement, error) { return []Statement{{Key: "s-def"}}, nil },
			listEvents:     func(context.Context, string) ([]Event, error) { return nil, nil },
			decideFn: func(_ context.Context, _ string, cands []decisionCandidate) (decisionResult, error) {
				for _, c := range cands {
					decKeys = append(decKeys, c.TypedKey)
				}
				return decisionResult{Scores: map[string]float64{"statement:s-raw": 0.9, "statement:s-def": 0.1}}, nil
			},
		}
		out := runPromptRecall(context.Background(), promptRecallInput{Prompt: "help me debug", DefaultEntities: []string{"repo-a"}, Threshold: 0.75, Limit: 5}, deps)
		if out.RawSearchFailed || out.QueryErr == nil || !strings.Contains(out.QueryErr.Error(), "timed out") || !slices.Equal(decKeys, []string{"statement:s-raw", "statement:s-def"}) || !slices.Equal(out.DecisionKept, []string{"statement:s-raw"}) {
			t.Fatalf("query failure fallback unexpected: rawFail=%v err=%v decKeys=%v kept=%v", out.RawSearchFailed, out.QueryErr, decKeys, out.DecisionKept)
		}
	})

	t.Run("entity list failure without cache populates QueryErr and log QueryError", func(t *testing.T) {
		deps := promptRecallDeps{
			listEntities: func(context.Context) ([]Entity, error) {
				return nil, errors.New("entity store down")
			},
			queryFn: func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				t.Fatal("queryFn must not run when entity list fails without cache")
				return claudecli.QueryResult{}, claudecli.CallMetrics{}, func() {}, nil
			},
			embedFn:          func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			recallReminders:  func(context.Context, []string, []float64, float64, int) ([]Reminder, error) { return nil, nil },
			recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) { return nil, nil },
			recallEvents:     func(context.Context, []string, []float64, float64, int) ([]Event, error) { return nil, nil },
		}
		out := runPromptRecall(context.Background(), promptRecallInput{Prompt: "hello world", Threshold: 0.75, Limit: 5}, deps)
		entry := hookLogEntry{}
		applyPromptRecallLog(&entry, out)
		if out.QueryErr == nil || !strings.Contains(out.QueryErr.Error(), "entity store down") || entry.QueryError != out.QueryErr.Error() {
			t.Fatalf("expected entity list error in QueryErr and log: out.QueryErr=%v entry.QueryError=%q", out.QueryErr, entry.QueryError)
		}
	})

	t.Run("decision failure falls back to top 3 raw items only", func(t *testing.T) {
		deps := promptRecallDeps{
			listEntities: func(context.Context) ([]Entity, error) { return []Entity{{Name: "repo-a"}}, nil },
			queryFn: func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				return claudecli.QueryResult{Entities: []string{"repo-a"}}, claudecli.CallMetrics{}, func() {}, nil
			},
			embedFn: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			recallReminders: func(context.Context, []string, []float64, float64, int) ([]Reminder, error) {
				return []Reminder{{Key: "r1"}}, nil
			},
			recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) {
				return []Statement{
					{Key: "s1", Score: 0.95},
					{Key: "s2", Score: 0.85},
					{Key: "s3", Score: 0.76},
					{Key: "s4", Score: 0.75},
				}, nil
			},
			recallEvents: func(context.Context, []string, []float64, float64, int) ([]Event, error) {
				return []Event{{Key: "e1", Score: 0.90}}, nil
			},
			listStatements: func(context.Context, string) ([]Statement, error) {
				return []Statement{{Key: "s-list1"}, {Key: "s-list2"}}, nil
			},
			listEvents: func(context.Context, string) ([]Event, error) { return nil, nil },
			decideFn: func(context.Context, string, []decisionCandidate) (decisionResult, error) {
				return decisionResult{}, errors.New("HTTP 503")
			},
		}
		out := runPromptRecall(context.Background(), promptRecallInput{Prompt: "debug", ActiveScopes: []string{"user-a"}, Threshold: 0.75, Limit: 5}, deps)
		if out.RawSearchFailed || !out.DecisionFallback || !strings.Contains(out.DecisionError, "503") {
			t.Fatalf("expected decision fallback flag and error: %+v", out)
		}
		wantKept := []string{"statement:s1", "event:e1", "statement:s2"}
		if !slices.Equal(out.DecisionKept, wantKept) {
			t.Fatalf("fallback kept = %v, want %v", out.DecisionKept, wantKept)
		}
		if len(out.Statements)+len(out.Events) != 3 || len(out.Reminders) != 1 {
			t.Fatalf("expected 3 fallback items and 1 reminder, got s=%d e=%d r=%d", len(out.Statements), len(out.Events), len(out.Reminders))
		}
	})

	t.Run("raw search error sets RawSearchFailed", func(t *testing.T) {
		deps := promptRecallDeps{
			listEntities: func(context.Context) ([]Entity, error) { return nil, errors.New("neo4j unreachable") },
			queryFn: func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				return claudecli.QueryResult{}, claudecli.CallMetrics{}, func() {}, nil
			},
			embedFn: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			recallReminders: func(context.Context, []string, []float64, float64, int) ([]Reminder, error) {
				return nil, errors.New("neo4j unreachable")
			},
			recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) {
				return nil, errors.New("neo4j unreachable")
			},
			recallEvents: func(context.Context, []string, []float64, float64, int) ([]Event, error) {
				return nil, errors.New("neo4j unreachable")
			},
			listStatements: func(context.Context, string) ([]Statement, error) { return nil, nil },
			listEvents:     func(context.Context, string) ([]Event, error) { return nil, nil },
			decideFn: func(context.Context, string, []decisionCandidate) (decisionResult, error) {
				return decisionResult{}, nil
			},
		}
		out := runPromptRecall(context.Background(), promptRecallInput{Prompt: "hello world", ActiveScopes: []string{"user-a"}, Threshold: 0.75, Limit: 5}, deps)
		if !out.RawSearchFailed || len(out.Errors) == 0 {
			t.Fatalf("expected RawSearchFailed on graph failure, got %+v", out)
		}
	})

	t.Run("context deadline returns reminders and top 3 raw items", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		deps := promptRecallDeps{
			listEntities: func(context.Context) ([]Entity, error) { return []Entity{{Name: "repo-a"}}, nil },
			queryFn: func(qCtx context.Context, _ claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				<-qCtx.Done()
				return claudecli.QueryResult{}, claudecli.CallMetrics{}, func() {}, qCtx.Err()
			},
			embedFn: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			recallReminders: func(context.Context, []string, []float64, float64, int) ([]Reminder, error) {
				return []Reminder{{Key: "r1"}}, nil
			},
			recallStatements: func(context.Context, []string, []float64, float64, int) ([]Statement, error) {
				return []Statement{{Key: "s1", Score: 0.9}, {Key: "s2", Score: 0.85}, {Key: "s3", Score: 0.8}, {Key: "s4", Score: 0.76}}, nil
			},
			recallEvents:   func(context.Context, []string, []float64, float64, int) ([]Event, error) { return nil, nil },
			listStatements: func(context.Context, string) ([]Statement, error) { return nil, nil },
			listEvents:     func(context.Context, string) ([]Event, error) { return nil, nil },
			decideFn: func(context.Context, string, []decisionCandidate) (decisionResult, error) {
				t.Fatal("decideFn must not run after deadline")
				return decisionResult{}, nil
			},
		}
		out := runPromptRecall(ctx, promptRecallInput{Prompt: "debug", ActiveScopes: []string{"user-a"}, Threshold: 0.75, Limit: 5}, deps)
		if !out.DecisionFallback || !strings.Contains(out.DecisionError, "deadline") {
			t.Fatalf("expected deadline fallback, got %+v", out)
		}
		if len(out.Reminders) != 1 || !slices.Equal(out.DecisionKept, []string{"statement:s1", "statement:s2", "statement:s3"}) {
			t.Fatalf("unexpected deadline output: r=%d kept=%v", len(out.Reminders), out.DecisionKept)
		}
	})
}
