package recall

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/siwc"
)

func TestSanitizeQueryResultAndCapCandidates(t *testing.T) {
	known := map[string]struct{}{
		"e1": {}, "e2": {}, "e3": {}, "e4": {}, "e5": {}, "def": {},
	}
	res := sanitizeQueryResult(query.Result{
		Entities: []string{"unknown", "def", "e1", "e1", "e2", "e3", "e4"},
		Queries:  []string{"", "  q1  ", "q1", "q2", "q3", "q4", "q5"},
	}, known, []string{"def"})
	if !slices.Equal(res.Entities, []string{"e1", "e2", "e3"}) {
		t.Fatalf("entities = %v, want [e1 e2 e3]", res.Entities)
	}
	if !slices.Equal(res.Queries, []string{"q1", "q2", "q3", "q4"}) {
		t.Fatalf("queries = %v, want [q1 q2 q3 q4]", res.Queries)
	}

	var stmts []graph.Statement
	for i := range 105 {
		stmts = append(stmts, graph.Statement{Key: fmt.Sprintf("s%03d", i), Score: float64(i) / 1000.0})
	}
	stmts = append(stmts, graph.Statement{Key: "s000", Score: 0.99})
	stmts = append(stmts, graph.Statement{Key: "dup", Score: 0.95})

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
	var stmts []graph.Statement
	for i := range 70 {
		stmts = append(stmts, graph.Statement{Key: fmt.Sprintf("s%02d", i)})
	}
	var events []graph.Event
	for i := range 100 {
		events = append(events, graph.Event{Key: fmt.Sprintf("e%02d", i), OccurredAt: fmt.Sprintf("2026-12-%02d", (i%28)+1)})
	}
	var gotVecs [][]float64
	deps := Deps{
		ListEntities: func(context.Context) ([]graph.Entity, error) { return []graph.Entity{{Name: "repo-a"}}, nil },
		Query: func(context.Context, query.Input) (query.Result, siwc.ResponsesUsage, error) {
			return query.Result{Entities: []string{"repo-a"}, Queries: []string{"q1"}}, siwc.ResponsesUsage{}, nil
		},
		Embed: func(_ context.Context, text string) ([]float64, error) {
			if text == "q1" {
				return []float64{2}, nil
			}
			return []float64{1}, nil
		},
		RecallReminders:  func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) { return nil, nil },
		RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) { return nil, nil },
		RecallEvents:     func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
		ListStatements:   func(context.Context, string) ([]graph.Statement, error) { return stmts, nil },
		ListEvents:       func(context.Context, string) ([]graph.Event, error) { return events, nil },
		ScoreByKeys: func(_ context.Context, stmtKeys, eventKeys []string, queryVecs [][]float64) (map[string]float64, error) {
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
		Decide: func(_ context.Context, _ string, cands []DecisionCandidate) (DecisionResult, error) {
			sc := make(map[string]float64, len(cands))
			for _, c := range cands {
				sc[c.TypedKey] = 0.1
			}
			return DecisionResult{Scores: sc}, nil
		},
	}

	out := Run(context.Background(), Input{Prompt: "raw", Threshold: 0.75, Limit: 5}, deps)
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
	var seenInput query.Input

	deps := Deps{
		ListEntities: func(context.Context) ([]graph.Entity, error) {
			<-listRelease
			return []graph.Entity{{Name: "kept-fresh"}, {Name: "new-fresh"}}, nil
		},
		Query: func(_ context.Context, in query.Input) (query.Result, siwc.ResponsesUsage, error) {
			seenInput = in
			close(queryStarted)
			return query.Result{
				Entities: []string{"removed-stale", "kept-fresh"},
				Queries:  []string{"hook timeout"},
			}, siwc.ResponsesUsage{}, nil
		},
		Embed:            func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
		RecallReminders:  func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) { return nil, nil },
		RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) { return nil, nil },
		RecallEvents:     func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
		ListStatements:   func(context.Context, string) ([]graph.Statement, error) { return nil, nil },
		ListEvents:       func(context.Context, string) ([]graph.Event, error) { return nil, nil },
		Decide: func(context.Context, string, []DecisionCandidate) (DecisionResult, error) {
			return DecisionResult{}, nil
		},
	}

	done := make(chan Output, 1)
	go func() {
		done <- Run(context.Background(), Input{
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
	deps := Deps{
		ListEntities: func(context.Context) ([]graph.Entity, error) {
			return nil, errors.New("listEntities failed")
		},
		Query: func(context.Context, query.Input) (query.Result, siwc.ResponsesUsage, error) {
			return query.Result{
				Entities: []string{"a", "ghost"},
				Queries:  []string{"q1"},
			}, siwc.ResponsesUsage{}, nil
		},
		Embed:            func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
		RecallReminders:  func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) { return nil, nil },
		RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) { return nil, nil },
		RecallEvents:     func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
		ListStatements: func(_ context.Context, entity string) ([]graph.Statement, error) {
			listedMu.Lock()
			listed = append(listed, entity)
			listedMu.Unlock()
			return []graph.Statement{{Key: "s-" + entity}}, nil
		},
		ListEvents: func(context.Context, string) ([]graph.Event, error) { return nil, nil },
		Decide: func(_ context.Context, _ string, cands []DecisionCandidate) (DecisionResult, error) {
			sc := make(map[string]float64, len(cands))
			for _, c := range cands {
				sc[c.TypedKey] = 0.8
			}
			return DecisionResult{Scores: sc}, nil
		},
	}

	out := Run(context.Background(), Input{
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
	if len(out.Errors) == 0 || !strings.Contains(out.Errors[0], "listEntities failed") {
		t.Fatalf("expected listEntities error preserved in Errors, got %v", out.Errors)
	}
}

func TestRunPromptRecallFullFlowAndThreshold(t *testing.T) {
	var seenQueryInput query.Input
	var seenDecisionCandidates []string

	deps := Deps{
		ListEntities: func(context.Context) ([]graph.Entity, error) {
			return []graph.Entity{{Name: "mem4j"}, {Name: "mem4j 리포지토리"}, {Name: "other"}}, nil
		},
		Query: func(_ context.Context, in query.Input) (query.Result, siwc.ResponsesUsage, error) {
			seenQueryInput = in
			return query.Result{
				Entities: []string{"mem4j 리포지토리", "ghost"},
				Queries:  []string{"hook timeout"},
			}, siwc.ResponsesUsage{InputTokens: 100, CachedTokens: 40, OutputTokens: 20}, nil
		},
		Embed: func(_ context.Context, text string) ([]float64, error) {
			if text == "hook timeout" {
				return []float64{2}, nil
			}
			return []float64{1}, nil
		},
		RecallReminders: func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) {
			return []graph.Reminder{{Key: "r1", Title: "rem", Score: 0.9}}, nil
		},
		RecallStatements: func(_ context.Context, entities []string, vec []float64, _ float64, _ int) ([]graph.Statement, error) {
			if len(entities) != 0 {
				t.Fatalf("expected global semantic search, got entities=%v", entities)
			}
			if vec[0] == 2 {
				return []graph.Statement{{Key: "s-query", Title: "q match", Score: 0.85}}, nil
			}
			return []graph.Statement{
				{Key: "s-raw", Title: "raw match", Score: 0.80},
				{Key: "s-injected", Title: "already injected", Score: 0.95},
			}, nil
		},
		RecallEvents: func(_ context.Context, entities []string, _ []float64, _ float64, _ int) ([]graph.Event, error) {
			if len(entities) != 0 {
				t.Fatalf("expected global event search, got entities=%v", entities)
			}
			return nil, nil
		},
		ListStatements: func(_ context.Context, entity string) ([]graph.Statement, error) {
			if entity == "mem4j" {
				return []graph.Statement{{Key: "s-def", Title: "default item"}}, nil
			}
			return nil, nil
		},
		ListEvents: func(_ context.Context, entity string) ([]graph.Event, error) {
			if entity == "mem4j 리포지토리" {
				return []graph.Event{{Key: "e-sel", Title: "selected event", OccurredAt: "2026-12-20"}}, nil
			}
			return nil, nil
		},
		Decide: func(_ context.Context, _ string, cands []DecisionCandidate) (DecisionResult, error) {
			for _, c := range cands {
				seenDecisionCandidates = append(seenDecisionCandidates, c.TypedKey)
			}
			return DecisionResult{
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

	out := Run(context.Background(), Input{
		Prompt:          "check timeout",
		RecentTurns:     []query.Turn{{User: "u1", Assistant: "a1"}},
		WorkingDir:      "C:/Git/mem4j",
		ActiveScopes:    []string{"repo-a"},
		DefaultEntities: []string{"mem4j", "missing-def"},
		InjectedKeys:    []string{"statement:s-injected"},
		Threshold:       0.75,
		Limit:           5,
	}, deps)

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
	if out.QueryTokens == nil || *out.QueryTokens != (TokenUsage{Input: 60, CacheRead: 40, Output: 20}) || out.DecisionTokens == nil || out.DecisionTokens.Input != 500 || out.DecisionScores["statement:s-raw"] != 0.3999 {
		t.Fatalf("unexpected log metrics: %+v", out)
	}
}

func TestRunPromptRecallEmptyQueryBehavior(t *testing.T) {
	t.Run("no defaults skips lookup and decision", func(t *testing.T) {
		decideCalled := false
		var listCalled atomic.Bool
		deps := Deps{
			ListEntities: func(context.Context) ([]graph.Entity, error) { return []graph.Entity{{Name: "mem4j"}}, nil },
			Query: func(context.Context, query.Input) (query.Result, siwc.ResponsesUsage, error) {
				return query.Result{}, siwc.ResponsesUsage{}, nil
			},
			Embed: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			RecallReminders: func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) {
				return []graph.Reminder{{Key: "r1"}}, nil
			},
			RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) {
				return []graph.Statement{{Key: "s-raw", Score: 0.9}}, nil
			},
			RecallEvents:   func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
			ListStatements: func(context.Context, string) ([]graph.Statement, error) { listCalled.Store(true); return nil, nil },
			ListEvents:     func(context.Context, string) ([]graph.Event, error) { listCalled.Store(true); return nil, nil },
			Decide: func(context.Context, string, []DecisionCandidate) (DecisionResult, error) {
				decideCalled = true
				return DecisionResult{}, nil
			},
		}
		out := Run(context.Background(), Input{Prompt: "thanks", ActiveScopes: []string{"user-a"}, Threshold: 0.75, Limit: 5}, deps)
		if decideCalled || listCalled.Load() || len(out.Statements) != 0 || len(out.Events) != 0 || len(out.Reminders) != 1 {
			t.Fatalf("unexpected empty-query result: decide=%v list=%v out=%+v", decideCalled, listCalled.Load(), out)
		}
	})

	t.Run("with defaults evaluates defaults only and skips raw statements", func(t *testing.T) {
		var decKeys []string
		deps := Deps{
			ListEntities: func(context.Context) ([]graph.Entity, error) { return []graph.Entity{{Name: "repo-a"}}, nil },
			Query: func(context.Context, query.Input) (query.Result, siwc.ResponsesUsage, error) {
				return query.Result{}, siwc.ResponsesUsage{}, nil
			},
			Embed:           func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			RecallReminders: func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) { return nil, nil },
			RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) {
				return []graph.Statement{{Key: "s-raw", Score: 0.95}}, nil
			},
			RecallEvents: func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
			ListStatements: func(context.Context, string) ([]graph.Statement, error) {
				return []graph.Statement{{Key: "s-def"}}, nil
			},
			ListEvents: func(context.Context, string) ([]graph.Event, error) { return nil, nil },
			Decide: func(_ context.Context, _ string, cands []DecisionCandidate) (DecisionResult, error) {
				for _, c := range cands {
					decKeys = append(decKeys, c.TypedKey)
				}
				return DecisionResult{Scores: map[string]float64{"statement:s-def": 0.6}}, nil
			},
		}
		out := Run(context.Background(), Input{Prompt: "next step", DefaultEntities: []string{"repo-a"}, Threshold: 0.75, Limit: 5}, deps)
		if !slices.Equal(decKeys, []string{"statement:s-def"}) || !slices.Equal(out.DecisionKept, []string{"statement:s-def"}) {
			t.Fatalf("expected only default candidates, decKeys=%v kept=%v", decKeys, out.DecisionKept)
		}
	})

	t.Run("empty query with defaults injects nothing when decision fails", func(t *testing.T) {
		deps := Deps{
			ListEntities: func(context.Context) ([]graph.Entity, error) { return []graph.Entity{{Name: "repo-a"}}, nil },
			Query: func(context.Context, query.Input) (query.Result, siwc.ResponsesUsage, error) {
				return query.Result{}, siwc.ResponsesUsage{}, nil
			},
			Embed: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			RecallReminders: func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) {
				return []graph.Reminder{{Key: "r1"}}, nil
			},
			RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) {
				return []graph.Statement{{Key: "s-raw", Score: 0.99}}, nil
			},
			RecallEvents: func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
			ListStatements: func(context.Context, string) ([]graph.Statement, error) {
				return []graph.Statement{{Key: "s-def"}}, nil
			},
			ListEvents: func(context.Context, string) ([]graph.Event, error) { return nil, nil },
			Decide: func(context.Context, string, []DecisionCandidate) (DecisionResult, error) {
				return DecisionResult{}, errors.New("HTTP 503")
			},
		}
		out := Run(context.Background(), Input{Prompt: "next step", ActiveScopes: []string{"user-a"}, DefaultEntities: []string{"repo-a"}, Threshold: 0.75, Limit: 5}, deps)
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
		deps := Deps{
			ListEntities: func(context.Context) ([]graph.Entity, error) { return []graph.Entity{{Name: "repo-a"}}, nil },
			Query: func(context.Context, query.Input) (query.Result, siwc.ResponsesUsage, error) {
				return query.Result{}, siwc.ResponsesUsage{}, errors.New("claude query timed out after 10s")
			},
			Embed:           func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			RecallReminders: func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) { return nil, nil },
			RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) {
				return []graph.Statement{{Key: "s-raw", Score: 0.8}}, nil
			},
			RecallEvents: func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
			ListStatements: func(context.Context, string) ([]graph.Statement, error) {
				return []graph.Statement{{Key: "s-def"}}, nil
			},
			ListEvents: func(context.Context, string) ([]graph.Event, error) { return nil, nil },
			Decide: func(_ context.Context, _ string, cands []DecisionCandidate) (DecisionResult, error) {
				for _, c := range cands {
					decKeys = append(decKeys, c.TypedKey)
				}
				return DecisionResult{Scores: map[string]float64{"statement:s-raw": 0.9, "statement:s-def": 0.1}}, nil
			},
		}
		out := Run(context.Background(), Input{Prompt: "help me debug", DefaultEntities: []string{"repo-a"}, Threshold: 0.75, Limit: 5}, deps)
		if out.RawSearchFailed || out.QueryError == "" || !strings.Contains(out.QueryError, "timed out") || !slices.Equal(decKeys, []string{"statement:s-raw", "statement:s-def"}) || !slices.Equal(out.DecisionKept, []string{"statement:s-raw"}) {
			t.Fatalf("query failure fallback unexpected: rawFail=%v err=%v decKeys=%v kept=%v", out.RawSearchFailed, out.QueryError, decKeys, out.DecisionKept)
		}
	})

	t.Run("entity list failure without cache populates QueryError", func(t *testing.T) {
		deps := Deps{
			ListEntities: func(context.Context) ([]graph.Entity, error) {
				return nil, errors.New("entity store down")
			},
			Query: func(context.Context, query.Input) (query.Result, siwc.ResponsesUsage, error) {
				t.Fatal("queryFn must not run when entity list fails without cache")
				return query.Result{}, siwc.ResponsesUsage{}, nil
			},
			Embed:            func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			RecallReminders:  func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) { return nil, nil },
			RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) { return nil, nil },
			RecallEvents:     func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
		}
		out := Run(context.Background(), Input{Prompt: "hello world", Threshold: 0.75, Limit: 5}, deps)
		if out.QueryError == "" || !strings.Contains(out.QueryError, "entity store down") {
			t.Fatalf("expected entity list error in QueryError, got %q", out.QueryError)
		}
	})

	t.Run("decision failure falls back to top 3 raw items only", func(t *testing.T) {
		deps := Deps{
			ListEntities: func(context.Context) ([]graph.Entity, error) { return []graph.Entity{{Name: "repo-a"}}, nil },
			Query: func(context.Context, query.Input) (query.Result, siwc.ResponsesUsage, error) {
				return query.Result{Entities: []string{"repo-a"}}, siwc.ResponsesUsage{}, nil
			},
			Embed: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			RecallReminders: func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) {
				return []graph.Reminder{{Key: "r1"}}, nil
			},
			RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) {
				return []graph.Statement{
					{Key: "s1", Score: 0.95},
					{Key: "s2", Score: 0.85},
					{Key: "s3", Score: 0.76},
					{Key: "s4", Score: 0.75},
				}, nil
			},
			RecallEvents: func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) {
				return []graph.Event{{Key: "e1", Score: 0.90}}, nil
			},
			ListStatements: func(context.Context, string) ([]graph.Statement, error) {
				return []graph.Statement{{Key: "s-list1"}, {Key: "s-list2"}}, nil
			},
			ListEvents: func(context.Context, string) ([]graph.Event, error) { return nil, nil },
			Decide: func(context.Context, string, []DecisionCandidate) (DecisionResult, error) {
				return DecisionResult{}, errors.New("HTTP 503")
			},
		}
		out := Run(context.Background(), Input{Prompt: "debug", ActiveScopes: []string{"user-a"}, Threshold: 0.75, Limit: 5}, deps)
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
		deps := Deps{
			ListEntities: func(context.Context) ([]graph.Entity, error) { return nil, errors.New("neo4j unreachable") },
			Query: func(context.Context, query.Input) (query.Result, siwc.ResponsesUsage, error) {
				return query.Result{}, siwc.ResponsesUsage{}, nil
			},
			Embed: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			RecallReminders: func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) {
				return nil, errors.New("neo4j unreachable")
			},
			RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) {
				return nil, errors.New("neo4j unreachable")
			},
			RecallEvents: func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) {
				return nil, errors.New("neo4j unreachable")
			},
			ListStatements: func(context.Context, string) ([]graph.Statement, error) { return nil, nil },
			ListEvents:     func(context.Context, string) ([]graph.Event, error) { return nil, nil },
			Decide: func(context.Context, string, []DecisionCandidate) (DecisionResult, error) {
				return DecisionResult{}, nil
			},
		}
		out := Run(context.Background(), Input{Prompt: "hello world", ActiveScopes: []string{"user-a"}, Threshold: 0.75, Limit: 5}, deps)
		if !out.RawSearchFailed || len(out.Errors) == 0 {
			t.Fatalf("expected RawSearchFailed on graph failure, got %+v", out)
		}
	})

	t.Run("context deadline returns reminders and top 3 raw items", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		deps := Deps{
			ListEntities: func(context.Context) ([]graph.Entity, error) { return []graph.Entity{{Name: "repo-a"}}, nil },
			Query: func(qCtx context.Context, _ query.Input) (query.Result, siwc.ResponsesUsage, error) {
				<-qCtx.Done()
				return query.Result{}, siwc.ResponsesUsage{}, qCtx.Err()
			},
			Embed: func(context.Context, string) ([]float64, error) { return []float64{1}, nil },
			RecallReminders: func(context.Context, []string, []float64, float64, int) ([]graph.Reminder, error) {
				return []graph.Reminder{{Key: "r1"}}, nil
			},
			RecallStatements: func(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) {
				return []graph.Statement{{Key: "s1", Score: 0.9}, {Key: "s2", Score: 0.85}, {Key: "s3", Score: 0.8}, {Key: "s4", Score: 0.76}}, nil
			},
			RecallEvents:   func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) { return nil, nil },
			ListStatements: func(context.Context, string) ([]graph.Statement, error) { return nil, nil },
			ListEvents:     func(context.Context, string) ([]graph.Event, error) { return nil, nil },
			Decide: func(context.Context, string, []DecisionCandidate) (DecisionResult, error) {
				t.Fatal("decideFn must not run after deadline")
				return DecisionResult{}, nil
			},
		}
		out := Run(ctx, Input{Prompt: "debug", ActiveScopes: []string{"user-a"}, Threshold: 0.75, Limit: 5}, deps)
		if !out.DecisionFallback || !strings.Contains(out.DecisionError, "deadline") {
			t.Fatalf("expected deadline fallback, got %+v", out)
		}
		if len(out.Reminders) != 1 || !slices.Equal(out.DecisionKept, []string{"statement:s1", "statement:s2", "statement:s3"}) {
			t.Fatalf("unexpected deadline output: r=%d kept=%v", len(out.Reminders), out.DecisionKept)
		}
	})
}

func TestFilterOutInjected(t *testing.T) {
	r, s, e, added, dropped := filterOutInjected(
		[]string{"reminder:r1", "statement:s1"},
		[]graph.Reminder{{Key: "r1"}, {Key: "r2"}},
		[]graph.Statement{{Key: "s1"}, {Key: "s2"}},
		[]graph.Event{{Key: "e1"}},
	)
	if len(r) != 1 || r[0].Key != "r2" || len(s) != 1 || s[0].Key != "s2" || len(e) != 1 || e[0].Key != "e1" {
		t.Fatalf("unexpected filtered items: r=%v s=%v e=%v", r, s, e)
	}
	if !slices.Equal(added, []string{"reminder:r2", "statement:s2", "event:e1"}) {
		t.Fatalf("added = %v", added)
	}
	if !slices.Equal(dropped, []string{"reminder:r1", "statement:s1"}) {
		t.Fatalf("dropped = %v", dropped)
	}
}
