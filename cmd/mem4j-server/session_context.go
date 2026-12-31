package main

import (
	"context"
	"net/http"
	"time"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/remote"
)

func (s *server) handleSessionContext(w http.ResponseWriter, r *http.Request) {
	var in remote.SessionContextRequest
	if !s.decodeRequest(w, r, &in) {
		return
	}
	if len(in.Scopes) == 0 {
		s.writeJSON(w, http.StatusBadRequest, remote.Failure{Error: "at least one scope is required"})
		return
	}
	ctx, cancel := withTimeout(r)
	defer cancel()
	start := time.Now()
	out, err := loadSessionContext(ctx, s.memory.store, in.Scopes)
	if err != nil {
		s.writeFailure(w, r, "load session context", err)
		return
	}
	s.logger.Info("session context loaded", "ms", time.Since(start).Milliseconds(),
		"instructions", len(out.Instructions), "scopes", len(out.AllScopes), "entities", len(out.Entities))
	s.writeJSON(w, http.StatusOK, out)
}

func loadSessionContext(ctx context.Context, store *graph.Store, scopes []string) (remote.SessionContext, error) {
	candidates, err := store.InstructionCandidates(ctx, scopes)
	if err != nil {
		return remote.SessionContext{}, err
	}
	allScopes, err := store.ListScopes(ctx)
	if err != nil {
		return remote.SessionContext{}, err
	}
	entities, err := store.ListEntities(ctx)
	if err != nil {
		return remote.SessionContext{}, err
	}
	return remote.SessionContext{
		Instructions: graph.Merge(candidates, scopes),
		AllScopes:    allScopes,
		Entities:     entities,
	}, nil
}
