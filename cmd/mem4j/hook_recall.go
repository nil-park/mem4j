package main

import (
	"context"
	"sync"
	"time"

	"github.com/nil-park/mem4j/internal/claudecli"
)

type promptRecallInput struct {
	Prompt          string
	RecentTurns     []claudecli.QueryTurn
	WorkingDir      string
	ActiveScopes    []string
	DefaultEntities []string
	KnownEntities   []string
	InjectedKeys    []string
	QueryBackend    string
	Threshold       float64
	Limit           int
}

type promptRecallDeps struct {
	queryBackend     string
	queryModel       string
	queryFn          func(ctx context.Context, in claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error)
	embedFn          func(ctx context.Context, text string) ([]float64, error)
	decideFn         func(ctx context.Context, input string, candidates []decisionCandidate) (decisionResult, error)
	listEntities     func(ctx context.Context) ([]Entity, error)
	listStatements   func(ctx context.Context, entity string) ([]Statement, error)
	listEvents       func(ctx context.Context, entity string) ([]Event, error)
	recallReminders  func(ctx context.Context, scopes []string, vec []float64, threshold float64, limit int) ([]Reminder, error)
	recallStatements func(ctx context.Context, entities []string, vec []float64, threshold float64, limit int) ([]Statement, error)
	recallEvents     func(ctx context.Context, entities []string, vec []float64, threshold float64, limit int) ([]Event, error)
	scoreByKeys      func(ctx context.Context, stmtKeys, eventKeys []string, queryVecs [][]float64) (map[string]float64, error)
}

type promptRecallOutput struct {
	Reminders          []Reminder
	Statements         []Statement
	Events             []Event
	KnownEntities      []string
	MissingEntities    []string
	MatchedReminders   []Reminder
	MatchedStatements  []Statement
	MatchedEvents      []Event
	DroppedKeys        []string
	RawSearchFailed    bool
	QueryMs            int64
	QueryBackend       string
	QueryModel         string
	QueryTokens        *hookTokenUsage
	QueryCostUSD       float64
	QueryEntities      []string
	QueryTerms         []string
	QueryErr           error
	RecallMs           int64
	DecisionMs         int64
	DecisionModel      string
	DecisionTokens     *hookTokenUsage
	DecisionCostUSD    float64
	DecisionCandidates []string
	DecisionScores     map[string]float64
	DecisionKept       []string
	DecisionDropped    []string
	DecisionFallback   bool
	DecisionError      string
	Errors             []error
}

func defaultPromptRecallDeps(s *store, emb *vertexEmbedder, action, queryBackend string) promptRecallDeps {
	deps := promptRecallDeps{
		queryBackend: queryBackendCLI,
		queryModel:   claudecli.QueryModel,
		queryFn:      claudecli.RunQuery,
		embedFn: func(ctx context.Context, text string) ([]float64, error) {
			return emb.Embed(ctx, text, taskTypeQuery)
		},
		decideFn:         emb.Decide,
		listEntities:     s.listEntities,
		listStatements:   s.listStatements,
		listEvents:       s.listEvents,
		recallReminders:  s.recallReminders,
		recallStatements: s.recallStatements,
		recallEvents:     s.recallEvents,
		scoreByKeys:      s.scoreByKeys,
	}
	if queryBackend == queryBackendSIWC {
		deps.queryBackend = queryBackendSIWC
		deps.queryModel = claudecli.CodexQueryModel
		deps.queryFn = claudecli.RunSIWCQuery
		return deps
	}
	switch action {
	case "codex-user-prompt":
		deps.queryModel = claudecli.CodexQueryModel
		deps.queryFn = claudecli.RunCodexQuery
	case "agy-pre-invocation":
		deps.queryModel = claudecli.AgyQueryModel
		deps.queryFn = claudecli.RunAgyQuery
	}
	return deps
}

func runPromptRecall(ctx context.Context, in promptRecallInput, deps promptRecallDeps) promptRecallOutput {
	var out promptRecallOutput
	var errMu sync.Mutex
	addErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		out.Errors = append(out.Errors, err)
		errMu.Unlock()
	}

	var (
		rawR          []Reminder
		rawS          []Statement
		rawE          []Event
		rawVec        []float64
		rawErr        error
		freshNames    []string
		freshDefs     []string
		freshKnown    map[string]struct{}
		entitiesOK    bool
		entitiesErr   error
		rawQuery      claudecli.QueryResult
		queryRan      bool
		queryCleanup  = func() {}
		rawWG         sync.WaitGroup
		entitiesWG    sync.WaitGroup
		queryWG       sync.WaitGroup
		entitiesReady = make(chan struct{})
	)
	defer func() {
		queryWG.Wait()
		queryCleanup()
	}()

	rawWG.Add(1)
	go func() {
		defer rawWG.Done()
		qCtx, cancel := context.WithTimeout(ctx, hookTimeout)
		defer cancel()
		vec, err := deps.embedFn(qCtx, in.Prompt)
		if err != nil {
			rawErr = err
			return
		}
		rawVec = vec
		var wg sync.WaitGroup
		var errs []error
		var mu sync.Mutex
		recErr := func(e error) {
			if e != nil {
				mu.Lock()
				errs = append(errs, e)
				mu.Unlock()
			}
		}
		if len(in.ActiveScopes) > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var e error
				rawR, e = deps.recallReminders(qCtx, in.ActiveScopes, vec, in.Threshold, in.Limit)
				recErr(e)
			}()
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			var e error
			rawS, e = deps.recallStatements(qCtx, nil, vec, in.Threshold, in.Limit)
			recErr(e)
		}()
		go func() {
			defer wg.Done()
			var e error
			rawE, e = deps.recallEvents(qCtx, nil, vec, in.Threshold, in.Limit)
			recErr(e)
		}()
		wg.Wait()
		if len(errs) > 0 {
			rawErr = errs[0]
			for _, e := range errs[1:] {
				addErr(e)
			}
		}
	}()

	entitiesWG.Add(1)
	go func() {
		defer entitiesWG.Done()
		defer close(entitiesReady)
		listCtx, listCancel := context.WithTimeout(ctx, hookTimeout)
		allEntities, err := deps.listEntities(listCtx)
		listCancel()
		if err != nil {
			entitiesErr = err
			addErr(err)
			return
		}
		entCtx := buildSessionEntityContext(sessionEntityState{enabled: true, defaults: in.DefaultEntities}, allEntities)
		freshNames = entCtx.allNames
		if freshNames == nil {
			freshNames = []string{}
		}
		freshDefs = entCtx.defaults
		out.KnownEntities = freshNames
		out.MissingEntities = entCtx.missing
		freshKnown = make(map[string]struct{}, len(freshNames))
		for _, name := range freshNames {
			freshKnown[name] = struct{}{}
		}
		entitiesOK = true
	}()

	queryWG.Add(1)
	go func() {
		defer queryWG.Done()
		var promptEntities, promptDefs []string
		if len(in.KnownEntities) > 0 {
			promptEntities = mergeEntitySlices(in.KnownEntities, nil)
			known := make(map[string]struct{}, len(promptEntities))
			for _, name := range promptEntities {
				known[name] = struct{}{}
			}
			promptDefs = filterKnownEntities(in.DefaultEntities, known)
		} else {
			<-entitiesReady
			if !entitiesOK {
				out.QueryErr = entitiesErr
				return
			}
			promptEntities = freshNames
			promptDefs = freshDefs
		}

		queryStart := time.Now()
		res, metrics, cleanup, qErr := deps.queryFn(ctx, claudecli.QueryInput{
			Entities:        promptEntities,
			DefaultEntities: promptDefs,
			ActiveScopes:    in.ActiveScopes,
			WorkingDir:      in.WorkingDir,
			Turns:           in.RecentTurns,
			Prompt:          in.Prompt,
		})
		queryCleanup = cleanup
		out.QueryMs = time.Since(queryStart).Milliseconds()
		out.QueryBackend = deps.queryBackend
		out.QueryModel = deps.queryModel
		out.QueryTokens = tokenUsageFromCLI(metrics.Tokens)
		out.QueryCostUSD = metrics.CostUSD
		if out.QueryModel == claudecli.CodexQueryModel || out.QueryModel == claudecli.AgyQueryModel {
			if tokens := hookTokensToView(out.QueryTokens); tokens != nil {
				out.QueryCostUSD, _ = estimateCostUSD(out.QueryModel, *tokens, false)
			}
		}
		if qErr != nil {
			out.QueryErr = qErr
			addErr(qErr)
			return
		}
		rawQuery = res
		queryRan = true
	}()

	rawWG.Wait()
	entitiesWG.Wait()
	queryWG.Wait()
	if rawErr != nil {
		out.RawSearchFailed = true
		addErr(rawErr)
	}

	var (
		queryRes  claudecli.QueryResult
		queryOK   bool
		validDefs []string
		haveDefs  bool
	)
	if entitiesOK {
		validDefs = freshDefs
		haveDefs = true
		if queryRan {
			// Validate model-chosen names against the freshly fetched entity list.
			queryRes = sanitizeQueryResult(rawQuery, freshKnown, freshDefs)
			out.QueryEntities = queryRes.Entities
			out.QueryTerms = queryRes.Queries
			queryOK = true
		}
	} else if len(in.KnownEntities) > 0 {
		// Fall back to the cached entity list when refreshing the list fails.
		cachedKnown := make(map[string]struct{}, len(in.KnownEntities))
		for _, rawName := range in.KnownEntities {
			if name := mergeEntitySlices([]string{rawName}, nil); len(name) > 0 {
				cachedKnown[name[0]] = struct{}{}
			}
		}
		validDefs = filterKnownEntities(in.DefaultEntities, cachedKnown)
		haveDefs = true
		if queryRan {
			queryRes = sanitizeQueryResult(rawQuery, cachedKnown, validDefs)
			out.QueryEntities = queryRes.Entities
			out.QueryTerms = queryRes.Queries
			queryOK = true
		}
	}

	newR, newRawS, newRawE, _, dupR := filterOutInjected(in.InjectedKeys, rawR, rawS, rawE)
	out.Reminders = newR
	out.MatchedReminders = rawR
	out.DroppedKeys = appendUniqueStrings(out.DroppedKeys, dupR)

	emptyQuery := queryOK && len(queryRes.Entities) == 0 && len(queryRes.Queries) == 0
	if emptyQuery && len(validDefs) == 0 {
		return out
	}

	var targetEntities []string
	if haveDefs {
		targetEntities = mergeEntitySlices(validDefs, queryRes.Entities)
	}

	lookupStart := time.Now()
	extraS, extraE, queryVecs, lookupErrs := fetchQueryCandidates(ctx, targetEntities, queryRes.Queries, in.Threshold, in.Limit, deps)
	out.RecallMs = time.Since(lookupStart).Milliseconds()
	for _, err := range lookupErrs {
		addErr(err)
	}

	var mergedS []Statement
	var mergedE []Event
	if emptyQuery {
		mergedS = extraS
		mergedE = extraE
	} else {
		mergedS = append(append([]Statement(nil), rawS...), extraS...)
		mergedE = append(append([]Event(nil), rawE...), extraE...)
	}
	out.MatchedStatements = dedupStatementsByScore(mergedS)
	out.MatchedEvents = dedupEventsByScore(mergedE)

	candidates, dupSE := buildCandidates(in.InjectedKeys, mergedS, mergedE)
	out.DroppedKeys = appendUniqueStrings(out.DroppedKeys, dupSE)
	if len(candidates) > maxDecisionCandidates {
		scoreVecs := queryVecs
		if len(scoreVecs) == 0 && len(rawVec) > 0 {
			scoreVecs = [][]float64{rawVec}
		}
		if err := scoreUnscoredCandidates(ctx, candidates, scoreVecs, deps.scoreByKeys); err != nil {
			addErr(err)
		}
	}
	candidates = capCandidates(candidates, maxDecisionCandidates)
	if len(candidates) == 0 {
		if ctx.Err() != nil && !emptyQuery {
			applyDecisionFallback(&out, newRawS, newRawE, nil, ctx.Err())
		}
		return out
	}

	decCandidates := make([]decisionCandidate, len(candidates))
	candKeys := make([]string, len(candidates))
	for i, c := range candidates {
		decCandidates[i] = c.toDecisionCandidate()
		candKeys[i] = c.typedKey
	}
	out.DecisionCandidates = candKeys
	out.DecisionModel = decisionModel

	if err := ctx.Err(); err != nil {
		applyDecisionFallbackOnErr(&out, emptyQuery, newRawS, newRawE, candKeys, err)
		return out
	}

	decInput := buildDecisionInput(in.WorkingDir, in.RecentTurns, in.Prompt)
	decStart := time.Now()
	decRes, decErr := deps.decideFn(ctx, decInput, decCandidates)
	out.DecisionMs = time.Since(decStart).Milliseconds()
	if decErr != nil {
		addErr(decErr)
		applyDecisionFallbackOnErr(&out, emptyQuery, newRawS, newRawE, candKeys, decErr)
		return out
	}

	if decRes.InputTokens > 0 || decRes.OutputTokens > 0 {
		out.DecisionTokens = &hookTokenUsage{Input: decRes.InputTokens, Output: decRes.OutputTokens}
	}
	out.DecisionCostUSD = decRes.CostUSD
	out.DecisionScores = decRes.Scores

	for _, c := range candidates {
		score, ok := decRes.Scores[c.typedKey]
		if ok && score >= decisionNoulThreshold {
			out.DecisionKept = append(out.DecisionKept, c.typedKey)
			if c.statement != nil {
				out.Statements = append(out.Statements, *c.statement)
			} else if c.event != nil {
				out.Events = append(out.Events, *c.event)
			}
		} else {
			out.DecisionDropped = append(out.DecisionDropped, c.typedKey)
		}
	}
	return out
}

func applyDecisionFallbackOnErr(out *promptRecallOutput, emptyQuery bool, newRawS []Statement, newRawE []Event, candKeys []string, err error) {
	if emptyQuery {
		out.DecisionFallback = true
		out.DecisionError = err.Error()
		out.DecisionDropped = candKeys
		return
	}
	applyDecisionFallback(out, newRawS, newRawE, candKeys, err)
}

func applyDecisionFallback(out *promptRecallOutput, newRawS []Statement, newRawE []Event, candKeys []string, err error) {
	out.DecisionFallback = true
	out.DecisionError = err.Error()
	fbS, fbE, fbKeys := topRawFallbackItems(newRawS, newRawE, decisionFallbackLimit)
	out.Statements = fbS
	out.Events = fbE
	out.DecisionKept = fbKeys
	out.DecisionDropped = excludeKeys(candKeys, fbKeys)
}

func applyPromptRecallLog(entry *hookLogEntry, out promptRecallOutput) {
	recordPromptMatches(entry, out.MatchedReminders, out.MatchedStatements, out.MatchedEvents)
	entry.DroppedKeys = appendUniqueStrings(entry.DroppedKeys, out.DroppedKeys)
	entry.QueryMs = out.QueryMs
	entry.QueryBackend = out.QueryBackend
	entry.QueryModel = out.QueryModel
	entry.QueryTokens = out.QueryTokens
	entry.QueryCostUSD = out.QueryCostUSD
	entry.QueryEntities = out.QueryEntities
	entry.QueryTerms = out.QueryTerms
	if out.QueryErr != nil {
		entry.QueryError = out.QueryErr.Error()
	} else {
		entry.QueryError = ""
	}
	entry.RecallMs = out.RecallMs
	entry.DecisionMs = out.DecisionMs
	entry.DecisionModel = out.DecisionModel
	entry.DecisionTokens = out.DecisionTokens
	entry.DecisionCostUSD = out.DecisionCostUSD
	entry.DecisionCandidates = out.DecisionCandidates
	entry.DecisionScores = out.DecisionScores
	entry.DecisionKept = out.DecisionKept
	entry.DecisionDropped = out.DecisionDropped
	entry.DecisionFallback = out.DecisionFallback
	entry.DecisionError = out.DecisionError
}
