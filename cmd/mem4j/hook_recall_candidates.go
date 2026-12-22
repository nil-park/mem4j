package main

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/nil-park/mem4j/internal/claudecli"
)

type recallCandidate struct {
	typedKey  string
	score     float64
	scored    bool
	statement *Statement
	event     *Event
}

func (c recallCandidate) toDecisionCandidate() decisionCandidate {
	if c.statement != nil {
		return decisionCandidate{
			TypedKey: c.typedKey,
			Title:    c.statement.Title,
			Entities: c.statement.Entities,
			Body:     c.statement.Body,
		}
	}
	return decisionCandidate{
		TypedKey:   c.typedKey,
		Title:      c.event.Title,
		Entities:   c.event.Entities,
		OccurredAt: c.event.OccurredAt,
		Body:       c.event.Body,
	}
}

func sanitizeQueryResult(raw claudecli.QueryResult, known map[string]struct{}, defaults []string) claudecli.QueryResult {
	defSet := make(map[string]struct{}, len(defaults))
	for _, d := range defaults {
		defSet[d] = struct{}{}
	}
	seenE := make(map[string]struct{})
	var entities []string
	for _, rawName := range raw.Entities {
		name := strings.TrimSpace(normalizeText(rawName))
		if name == "" {
			continue
		}
		if _, ok := known[name]; !ok {
			continue
		}
		if _, isDef := defSet[name]; isDef {
			continue
		}
		if _, dup := seenE[name]; dup {
			continue
		}
		seenE[name] = struct{}{}
		entities = append(entities, name)
		if len(entities) >= claudecli.MaxQueryEntities {
			break
		}
	}

	seenQ := make(map[string]struct{})
	var queries []string
	for _, rawQ := range raw.Queries {
		q := strings.TrimSpace(rawQ)
		if q == "" {
			continue
		}
		if _, dup := seenQ[q]; dup {
			continue
		}
		seenQ[q] = struct{}{}
		queries = append(queries, q)
		if len(queries) >= claudecli.MaxQueryTerms {
			break
		}
	}
	return claudecli.QueryResult{Entities: entities, Queries: queries}
}

func fetchQueryCandidates(ctx context.Context, entities, queries []string, threshold float64, limit int, deps promptRecallDeps) ([]Statement, []Event, [][]float64, []error) {
	if len(entities) == 0 && len(queries) == 0 {
		return nil, nil, nil, nil
	}
	qCtx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()

	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		sOut []Statement
		eOut []Event
		vecs [][]float64
		errs []error
	)
	addS := func(items []Statement, err error) {
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			errs = append(errs, err)
			return
		}
		sOut = append(sOut, items...)
	}
	addE := func(items []Event, err error) {
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			errs = append(errs, err)
			return
		}
		eOut = append(eOut, items...)
	}

	for _, name := range entities {
		wg.Add(2)
		go func(entity string) {
			defer wg.Done()
			items, err := deps.listStatements(qCtx, entity)
			addS(items, err)
		}(name)
		go func(entity string) {
			defer wg.Done()
			items, err := deps.listEvents(qCtx, entity)
			addE(items, err)
		}(name)
	}
	for _, q := range queries {
		wg.Add(1)
		go func(query string) {
			defer wg.Done()
			vec, err := deps.embedFn(qCtx, query)
			if err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
				return
			}
			mu.Lock()
			vecs = append(vecs, vec)
			mu.Unlock()
			var inner sync.WaitGroup
			inner.Add(2)
			go func() {
				defer inner.Done()
				items, err := deps.recallStatements(qCtx, nil, vec, threshold, limit)
				addS(items, err)
			}()
			go func() {
				defer inner.Done()
				items, err := deps.recallEvents(qCtx, nil, vec, threshold, limit)
				addE(items, err)
			}()
			inner.Wait()
		}(q)
	}
	wg.Wait()
	return sOut, eOut, vecs, errs
}

func dedupStatementsByScore(items []Statement) []Statement {
	byKey := make(map[string]Statement, len(items))
	var order []string
	for _, s := range items {
		if prev, ok := byKey[s.Key]; ok {
			if s.Score > prev.Score {
				byKey[s.Key] = s
			}
			continue
		}
		byKey[s.Key] = s
		order = append(order, s.Key)
	}
	out := make([]Statement, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out
}

func dedupEventsByScore(items []Event) []Event {
	byKey := make(map[string]Event, len(items))
	var order []string
	for _, e := range items {
		if prev, ok := byKey[e.Key]; ok {
			if e.Score > prev.Score {
				byKey[e.Key] = e
			}
			continue
		}
		byKey[e.Key] = e
		order = append(order, e.Key)
	}
	out := make([]Event, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out
}

func buildCandidates(injectedKeys []string, statements []Statement, events []Event) ([]recallCandidate, []string) {
	injected := make(map[string]struct{}, len(injectedKeys))
	for _, k := range injectedKeys {
		injected[k] = struct{}{}
	}
	byKey := make(map[string]recallCandidate, len(statements)+len(events))
	var dupDropped []string
	seenDup := make(map[string]struct{})
	addDup := func(tk string) {
		if _, ok := seenDup[tk]; !ok {
			seenDup[tk] = struct{}{}
			dupDropped = append(dupDropped, tk)
		}
	}

	for _, s := range statements {
		tk := "statement:" + s.Key
		if _, skip := injected[tk]; skip {
			addDup(tk)
			continue
		}
		cp := s
		scored := cp.Score > 0
		if prev, ok := byKey[tk]; !ok || (scored && (!prev.scored || cp.Score > prev.score)) {
			byKey[tk] = recallCandidate{typedKey: tk, score: cp.Score, scored: scored, statement: &cp}
		}
	}
	for _, e := range events {
		tk := "event:" + e.Key
		if _, skip := injected[tk]; skip {
			addDup(tk)
			continue
		}
		cp := e
		scored := cp.Score > 0
		if prev, ok := byKey[tk]; !ok || (scored && (!prev.scored || cp.Score > prev.score)) {
			byKey[tk] = recallCandidate{typedKey: tk, score: cp.Score, scored: scored, event: &cp}
		}
	}

	cands := make([]recallCandidate, 0, len(byKey))
	for _, c := range byKey {
		cands = append(cands, c)
	}
	return cands, dupDropped
}

func scoreUnscoredCandidates(ctx context.Context, cands []recallCandidate, queryVecs [][]float64, scoreFn func(context.Context, []string, []string, [][]float64) (map[string]float64, error)) error {
	if scoreFn == nil || len(queryVecs) == 0 {
		return nil
	}
	var stmtKeys, eventKeys []string
	for _, c := range cands {
		if c.scored {
			continue
		}
		if c.statement != nil {
			stmtKeys = append(stmtKeys, c.statement.Key)
		} else if c.event != nil {
			eventKeys = append(eventKeys, c.event.Key)
		}
	}
	if len(stmtKeys) == 0 && len(eventKeys) == 0 {
		return nil
	}
	sCtx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	scores, err := scoreFn(sCtx, stmtKeys, eventKeys, queryVecs)
	if err != nil {
		return err
	}
	for i := range cands {
		if sc, ok := scores[cands[i].typedKey]; ok {
			cands[i].score = sc
			cands[i].scored = true
		}
	}
	return nil
}

func capCandidates(cands []recallCandidate, maxCount int) []recallCandidate {
	slices.SortFunc(cands, compareRecallCandidates)
	if maxCount > 0 && len(cands) > maxCount {
		return cands[:maxCount]
	}
	return cands
}

func compareRecallCandidates(a, b recallCandidate) int {
	if a.scored != b.scored {
		if a.scored {
			return -1
		}
		return 1
	}
	if c := cmp.Compare(b.score, a.score); c != 0 {
		return c
	}
	return cmp.Compare(a.typedKey, b.typedKey)
}

func topRawFallbackItems(statements []Statement, events []Event, limit int) ([]Statement, []Event, []string) {
	cands, _ := buildCandidates(nil, statements, events)
	cands = capCandidates(cands, limit)
	var outS []Statement
	var outE []Event
	keys := make([]string, 0, len(cands))
	for _, c := range cands {
		keys = append(keys, c.typedKey)
		if c.statement != nil {
			outS = append(outS, *c.statement)
		} else if c.event != nil {
			outE = append(outE, *c.event)
		}
	}
	return outS, outE, keys
}

func excludeKeys(all, keep []string) []string {
	keepSet := make(map[string]struct{}, len(keep))
	for _, k := range keep {
		keepSet[k] = struct{}{}
	}
	var out []string
	for _, k := range all {
		if _, ok := keepSet[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

func typedKeysForItems(reminders []Reminder, statements []Statement, events []Event) []string {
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
