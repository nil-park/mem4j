package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

const (
	maxRecallTime = 23 * time.Second
	// responseMargin leaves the client time to receive and inject the result.
	responseMargin = 2 * time.Second
	// queryStepTimeout covers token renewal and the ChatGPT call.
	queryStepTimeout = 12 * time.Second
)

func (s *server) handlePromptRecall(w http.ResponseWriter, r *http.Request) {
	var in remote.RecallRequest
	if !s.decodeRequest(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Prompt) == "" || in.Limit < 1 {
		s.writeJSON(w, http.StatusBadRequest, remote.Failure{Error: "prompt and limit are required"})
		return
	}
	timeout := maxRecallTime
	if in.TimeoutMs > 0 {
		timeout = min(timeout, time.Duration(in.TimeoutMs)*time.Millisecond-responseMargin)
	}
	if timeout <= 0 {
		s.writeJSON(w, http.StatusGatewayTimeout, remote.Failure{Error: "not enough time left to recall"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	// Cloud Run gives CPU only while a request is open, so stay until a renewed
	// token is saved even though the response has already been sent.
	var renewal sync.WaitGroup
	defer renewal.Wait()

	deps := s.recall
	deps.Query = func(ctx context.Context, q query.Input) (query.Result, siwc.ResponsesUsage, error) {
		return s.runQuery(ctx, q, &renewal)
	}
	start := time.Now()
	out := recall.Run(ctx, in.Input, deps)
	s.logger.Info("recall finished", "ms", time.Since(start).Milliseconds(),
		"queryMs", out.QueryMs, "recallMs", out.RecallMs, "decisionMs", out.DecisionMs,
		"reminders", len(out.Reminders), "statements", len(out.Statements), "events", len(out.Events))
	if len(out.FailedSteps) > 0 {
		s.logger.Warn("recall finished with errors", "failedSteps", out.FailedSteps)
	}
	s.writeJSON(w, http.StatusOK, out)
	s.logRecall(ctx, in, out)
}

func (s *server) runQuery(ctx context.Context, in query.Input, renewal *sync.WaitGroup) (query.Result, siwc.ResponsesUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, queryStepTimeout)
	defer cancel()

	type tokenOutcome struct {
		token siwc.AccessTokenResult
		err   error
	}
	ready := make(chan tokenOutcome, 1)
	renewal.Go(func() {
		token, err := s.ensureAccessToken(ctx)
		ready <- tokenOutcome{token, err}
	})
	select {
	case <-ctx.Done():
		return query.Result{}, siwc.ResponsesUsage{}, ctx.Err()
	case got := <-ready:
		if got.err != nil {
			return query.Result{}, siwc.ResponsesUsage{}, got.err
		}
		return query.CallSIWC(ctx, s.siwc, got.token.AccessToken, in)
	}
}

func (s *server) ensureAccessToken(ctx context.Context) (siwc.AccessTokenResult, error) {
	token, err := s.siwc.EnsureAccessToken(ctx)
	s.logRenewal(token.Refreshed, token.RefreshDuration)
	return token, err
}

func (s *server) logRenewal(refreshed bool, took time.Duration) {
	if refreshed {
		s.logger.Info("ChatGPT token renewed", "refreshMs", took.Milliseconds())
	}
}
