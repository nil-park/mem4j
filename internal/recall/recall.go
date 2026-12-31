// Package recall selects the memories that are useful for one prompt.
package recall

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/siwc"
)

const lookupTimeout = 10 * time.Second

type Input struct {
	Prompt          string
	RecentTurns     []query.Turn
	WorkingDir      string
	ActiveScopes    []string
	DefaultEntities []string
	KnownEntities   []string
	InjectedKeys    []string
	Threshold       float64
	Limit           int
}

type Deps struct {
	Query            func(ctx context.Context, in query.Input) (query.Result, siwc.ResponsesUsage, error)
	Embed            func(ctx context.Context, text string) ([]float64, error)
	Decide           func(ctx context.Context, input string, candidates []DecisionCandidate) (DecisionResult, error)
	ListEntities     func(ctx context.Context) ([]graph.Entity, error)
	ListStatements   func(ctx context.Context, entity string) ([]graph.Statement, error)
	ListEvents       func(ctx context.Context, entity string) ([]graph.Event, error)
	RecallReminders  func(ctx context.Context, scopes []string, vec []float64, threshold float64, limit int) ([]graph.Reminder, error)
	RecallStatements func(ctx context.Context, entities []string, vec []float64, threshold float64, limit int) ([]graph.Statement, error)
	RecallEvents     func(ctx context.Context, entities []string, vec []float64, threshold float64, limit int) ([]graph.Event, error)
	ScoreByKeys      func(ctx context.Context, stmtKeys, eventKeys []string, queryVecs [][]float64) (map[string]float64, error)
}

type Output struct {
	Reminders          []graph.Reminder
	Statements         []graph.Statement
	Events             []graph.Event
	KnownEntities      []string
	MissingEntities    []string
	MatchedReminders   []graph.Reminder
	MatchedStatements  []graph.Statement
	MatchedEvents      []graph.Event
	DroppedKeys        []string
	RawSearchFailed    bool
	QueryMs            int64
	QueryModel         string
	QueryTokens        *TokenUsage
	QueryEntities      []string
	QueryTerms         []string
	QueryError         string
	SignIn             SignInState
	RecallMs           int64
	DecisionMs         int64
	DecisionModel      string
	DecisionTokens     *TokenUsage
	DecisionCostUSD    float64
	DecisionCandidates []string
	DecisionScores     map[string]float64
	DecisionKept       []string
	DecisionDropped    []string
	DecisionFallback   bool
	DecisionError      string
	Errors             []string
	// FailedSteps names the steps behind Errors. It holds no text from prompts
	// or memories, so it can be logged.
	FailedSteps []string
}

const (
	stepSearch   = "search"
	stepEntities = "entities"
	stepQuery    = "query"
	stepDecision = "decision"
)

// Run reports partial failures in the output, so callers can still use what was found.
func Run(ctx context.Context, in Input, deps Deps) Output {
	var out Output
	var errMu sync.Mutex
	addErr := func(step string, err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		out.Errors = append(out.Errors, err.Error())
		if !slices.Contains(out.FailedSteps, step) {
			out.FailedSteps = append(out.FailedSteps, step)
		}
		errMu.Unlock()
	}

	var (
		rawR          []graph.Reminder
		rawS          []graph.Statement
		rawE          []graph.Event
		rawVec        []float64
		rawErr        error
		freshNames    []string
		freshDefs     []string
		freshKnown    map[string]struct{}
		entitiesOK    bool
		entitiesErr   error
		rawQuery      query.Result
		queryRan      bool
		rawWG         sync.WaitGroup
		entitiesWG    sync.WaitGroup
		queryWG       sync.WaitGroup
		entitiesReady = make(chan struct{})
	)
	rawWG.Add(1)
	go func() {
		defer rawWG.Done()
		qCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
		defer cancel()
		vec, err := deps.Embed(qCtx, in.Prompt)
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
				rawR, e = deps.RecallReminders(qCtx, in.ActiveScopes, vec, in.Threshold, in.Limit)
				recErr(e)
			}()
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			var e error
			rawS, e = deps.RecallStatements(qCtx, nil, vec, in.Threshold, in.Limit)
			recErr(e)
		}()
		go func() {
			defer wg.Done()
			var e error
			rawE, e = deps.RecallEvents(qCtx, nil, vec, in.Threshold, in.Limit)
			recErr(e)
		}()
		wg.Wait()
		if len(errs) > 0 {
			rawErr = errs[0]
			for _, e := range errs[1:] {
				addErr(stepSearch, e)
			}
		}
	}()

	entitiesWG.Add(1)
	go func() {
		defer entitiesWG.Done()
		defer close(entitiesReady)
		listCtx, listCancel := context.WithTimeout(ctx, lookupTimeout)
		allEntities, err := deps.ListEntities(listCtx)
		listCancel()
		if err != nil {
			entitiesErr = err
			addErr(stepEntities, err)
			return
		}
		entCtx := ResolveEntities(EntityState{Enabled: true, Defaults: in.DefaultEntities}, allEntities)
		freshNames = entCtx.AllNames
		if freshNames == nil {
			freshNames = []string{}
		}
		freshDefs = entCtx.Defaults
		out.KnownEntities = freshNames
		out.MissingEntities = entCtx.Missing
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
			promptEntities = MergeEntityNames(in.KnownEntities, nil)
			known := make(map[string]struct{}, len(promptEntities))
			for _, name := range promptEntities {
				known[name] = struct{}{}
			}
			promptDefs = filterKnownEntities(in.DefaultEntities, known)
		} else {
			<-entitiesReady
			if !entitiesOK {
				out.QueryError = entitiesErr.Error()
				return
			}
			promptEntities = freshNames
			promptDefs = freshDefs
		}

		queryStart := time.Now()
		res, usage, qErr := deps.Query(ctx, query.Input{
			Entities:        promptEntities,
			DefaultEntities: promptDefs,
			ActiveScopes:    in.ActiveScopes,
			WorkingDir:      in.WorkingDir,
			Turns:           in.RecentTurns,
			Prompt:          in.Prompt,
		})
		out.QueryMs = time.Since(queryStart).Milliseconds()
		out.QueryModel = query.SIWCModel
		out.QueryTokens = queryTokenUsage(usage)
		if qErr != nil {
			out.QueryError = qErr.Error()
			out.SignIn = SignInStateOf(qErr)
			addErr(stepQuery, qErr)
			return
		}
		out.SignIn = SignedIn
		rawQuery = res
		queryRan = true
	}()

	rawWG.Wait()
	entitiesWG.Wait()
	queryWG.Wait()
	if rawErr != nil {
		out.RawSearchFailed = true
		addErr(stepSearch, rawErr)
	}

	var (
		queryRes  query.Result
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
			if name := MergeEntityNames([]string{rawName}, nil); len(name) > 0 {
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
		targetEntities = MergeEntityNames(validDefs, queryRes.Entities)
	}

	lookupStart := time.Now()
	extraS, extraE, queryVecs, lookupErrs := fetchQueryCandidates(ctx, targetEntities, queryRes.Queries, in.Threshold, in.Limit, deps)
	out.RecallMs = time.Since(lookupStart).Milliseconds()
	for _, err := range lookupErrs {
		addErr(stepSearch, err)
	}

	var mergedS []graph.Statement
	var mergedE []graph.Event
	if emptyQuery {
		mergedS = extraS
		mergedE = extraE
	} else {
		mergedS = append(append([]graph.Statement(nil), rawS...), extraS...)
		mergedE = append(append([]graph.Event(nil), rawE...), extraE...)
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
		if err := scoreUnscoredCandidates(ctx, candidates, scoreVecs, deps.ScoreByKeys); err != nil {
			addErr(stepSearch, err)
		}
	}
	candidates = capCandidates(candidates, maxDecisionCandidates)
	if len(candidates) == 0 {
		if ctx.Err() != nil && !emptyQuery {
			applyDecisionFallback(&out, newRawS, newRawE, nil, ctx.Err())
		}
		return out
	}

	decCandidates := make([]DecisionCandidate, len(candidates))
	candKeys := make([]string, len(candidates))
	for i, c := range candidates {
		decCandidates[i] = c.toDecisionCandidate()
		candKeys[i] = c.typedKey
	}
	out.DecisionCandidates = candKeys
	out.DecisionModel = DecisionModel

	if err := ctx.Err(); err != nil {
		applyDecisionFallbackOnErr(&out, emptyQuery, newRawS, newRawE, candKeys, err)
		return out
	}

	decInput := buildDecisionInput(in.WorkingDir, in.RecentTurns, in.Prompt)
	decStart := time.Now()
	decRes, decErr := deps.Decide(ctx, decInput, decCandidates)
	out.DecisionMs = time.Since(decStart).Milliseconds()
	if decErr != nil {
		addErr(stepDecision, decErr)
		applyDecisionFallbackOnErr(&out, emptyQuery, newRawS, newRawE, candKeys, decErr)
		return out
	}

	if decRes.InputTokens > 0 || decRes.OutputTokens > 0 {
		out.DecisionTokens = &TokenUsage{Input: decRes.InputTokens, Output: decRes.OutputTokens}
	}
	out.DecisionCostUSD = decRes.CostUSD
	out.DecisionScores = decRes.Scores

	for _, c := range candidates {
		score, ok := decRes.Scores[c.typedKey]
		if ok && score >= DecisionThreshold {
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

func applyDecisionFallbackOnErr(out *Output, emptyQuery bool, newRawS []graph.Statement, newRawE []graph.Event, candKeys []string, err error) {
	if emptyQuery {
		out.DecisionFallback = true
		out.DecisionError = err.Error()
		out.DecisionDropped = candKeys
		return
	}
	applyDecisionFallback(out, newRawS, newRawE, candKeys, err)
}

func applyDecisionFallback(out *Output, newRawS []graph.Statement, newRawE []graph.Event, candKeys []string, err error) {
	out.DecisionFallback = true
	out.DecisionError = err.Error()
	fbS, fbE, fbKeys := topRawFallbackItems(newRawS, newRawE, decisionFallbackLimit)
	out.Statements = fbS
	out.Events = fbE
	out.DecisionKept = fbKeys
	out.DecisionDropped = excludeKeys(candKeys, fbKeys)
}
