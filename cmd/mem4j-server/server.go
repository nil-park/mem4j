package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/vertex"
	"golang.org/x/text/unicode/norm"
)

const (
	requestTimeout  = 45 * time.Second
	maxRequestBytes = 1 << 20
	recallThreshold = 0.75
	recallLimit     = 5
)

type graphReader interface {
	RecallReminders(ctx context.Context, scopes []string, queryVec []float64, threshold float64, limit int) ([]graph.Reminder, error)
	RecallStatements(ctx context.Context, entities []string, queryVec []float64, threshold float64, limit int) ([]graph.Statement, error)
	RecallEvents(ctx context.Context, entities []string, queryVec []float64, threshold float64, limit int) ([]graph.Event, error)
}

type server struct {
	apiKey    string
	embed     func(ctx context.Context, text, taskType string) ([]float64, error)
	graph     graphReader
	logger    *slog.Logger
	startedAt time.Time
}

type recallRequest struct {
	Prompt string   `json:"prompt"`
	Scopes []string `json:"scopes"`
}

type recallResponse struct {
	Reminders  []graph.Reminder  `json:"reminders"`
	Statements []graph.Statement `json:"statements"`
	Events     []graph.Event     `json:"events"`
	Timings    recallTimings     `json:"timings"`
}

type recallTimings struct {
	// InstanceAgeMs is small when this request started the instance.
	InstanceAgeMs int64 `json:"instanceAgeMs"`
	EmbedMs       int64 `json:"embedMs"`
	GraphMs       int64 `json:"graphMs"`
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/recall", s.handleRecall)
	return s.requireAPIKey(mux)
}

func (s *server) requireAPIKey(next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(s.apiKey))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		got := sha256.Sum256([]byte(key))
		if s.apiKey == "" || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) handleRecall(w http.ResponseWriter, r *http.Request) {
	instanceAge := time.Since(s.startedAt)
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()

	var in recallRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes)).Decode(&in); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body is too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "request body is not valid JSON", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(in.Prompt) == "" {
		http.Error(w, "prompt is required", http.StatusBadRequest)
		return
	}

	out, err := s.recall(ctx, in)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		s.logger.Warn("recall failed", "error", err)
		http.Error(w, "recall failed", http.StatusBadGateway)
		return
	}
	out.Timings.InstanceAgeMs = instanceAge.Milliseconds()
	s.logger.Info("recall finished", "timings", out.Timings,
		"reminders", len(out.Reminders), "statements", len(out.Statements), "events", len(out.Events))

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		s.logger.Warn("write response failed", "error", err)
	}
}

func (s *server) recall(ctx context.Context, in recallRequest) (recallResponse, error) {
	scopes := make([]string, len(in.Scopes))
	for i, scope := range in.Scopes {
		scopes[i] = norm.NFC.String(scope)
	}

	embedStart := time.Now()
	vec, err := s.embed(ctx, norm.NFC.String(in.Prompt), vertex.TaskTypeQuery)
	if err != nil {
		return recallResponse{}, fmt.Errorf("embed prompt: %w", err)
	}
	graphStart := time.Now()

	var (
		out                                 recallResponse
		wg                                  sync.WaitGroup
		reminderErr, statementErr, eventErr error
	)
	wg.Go(func() {
		out.Reminders, reminderErr = s.graph.RecallReminders(ctx, scopes, vec, recallThreshold, recallLimit)
	})
	wg.Go(func() {
		out.Statements, statementErr = s.graph.RecallStatements(ctx, nil, vec, recallThreshold, recallLimit)
	})
	wg.Go(func() {
		out.Events, eventErr = s.graph.RecallEvents(ctx, nil, vec, recallThreshold, recallLimit)
	})
	wg.Wait()
	if err := errors.Join(reminderErr, statementErr, eventErr); err != nil {
		return recallResponse{}, fmt.Errorf("read graph: %w", err)
	}
	out.Timings.EmbedMs = graphStart.Sub(embedStart).Milliseconds()
	out.Timings.GraphMs = time.Since(graphStart).Milliseconds()
	return out, nil
}
