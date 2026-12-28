package main

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/siwc"
	"golang.org/x/text/unicode/norm"
)

const queryTimeout = 10 * time.Second

type siwcQueryRequest struct {
	Prompt   string   `json:"prompt"`
	Entities []string `json:"entities"`
	Scopes   []string `json:"scopes"`
}

type siwcQueryResponse struct {
	Entities []string         `json:"entities"`
	Queries  []string         `json:"queries"`
	Timings  siwcQueryTimings `json:"timings"`
}

type siwcQueryTimings struct {
	Refreshed bool  `json:"refreshed"`
	RefreshMs int64 `json:"refreshMs"`
	// TokenMs also covers reading and saving the sign-in.
	TokenMs int64 `json:"tokenMs"`
	QueryMs int64 `json:"queryMs"`
}

func (s *server) handleSIWCQuery(w http.ResponseWriter, r *http.Request) {
	var in siwcQueryRequest
	if !decodeRequest(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Prompt) == "" {
		http.Error(w, "prompt is required", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()

	tokenStart := time.Now()
	token, err := s.siwc.EnsureAccessToken(ctx)
	if siwc.NeedsSignIn(err) {
		s.logger.Warn("ChatGPT sign-in is required", "error", err)
		http.Error(w, "ChatGPT sign-in is required", http.StatusConflict)
		return
	}
	if err != nil {
		s.writeFailure(w, r, "ChatGPT token renewal", err)
		return
	}
	queryStart := time.Now()
	if token.Refreshed {
		s.logger.Info("ChatGPT token renewed", "refreshMs", token.RefreshDuration.Milliseconds())
	}
	queryCtx, cancelQuery := context.WithTimeout(ctx, queryTimeout)
	defer cancelQuery()
	res, _, err := query.CallSIWC(queryCtx, s.siwc, token.AccessToken, query.Input{
		Prompt:       norm.NFC.String(in.Prompt),
		Entities:     normalizeAll(in.Entities),
		ActiveScopes: normalizeAll(in.Scopes),
	})
	if err != nil {
		s.writeFailure(w, r, "ChatGPT query", err)
		return
	}
	out := siwcQueryResponse{
		Entities: res.Entities,
		Queries:  res.Queries,
		Timings: siwcQueryTimings{
			Refreshed: token.Refreshed,
			RefreshMs: token.RefreshDuration.Milliseconds(),
			TokenMs:   queryStart.Sub(tokenStart).Milliseconds(),
			QueryMs:   time.Since(queryStart).Milliseconds(),
		},
	}
	s.logger.Info("ChatGPT query finished", "timings", out.Timings)
	s.writeJSON(w, out)
}
