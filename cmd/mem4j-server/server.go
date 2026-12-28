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
	"github.com/nil-park/mem4j/internal/siwc"
	"github.com/nil-park/mem4j/internal/vertex"
	"golang.org/x/text/unicode/norm"
)

const (
	requestTimeout  = 45 * time.Second
	statusCanceled  = 499 // The client closed the request.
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
	siwc      *siwc.Client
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
	mux.HandleFunc("POST /v1/siwc-query", s.handleSIWCQuery)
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
	if !decodeRequest(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Prompt) == "" {
		http.Error(w, "prompt is required", http.StatusBadRequest)
		return
	}

	out, err := s.recall(ctx, in)
	if err != nil {
		s.writeFailure(w, r, "recall", err)
		return
	}
	out.Timings.InstanceAgeMs = instanceAge.Milliseconds()
	s.logger.Info("recall finished", "timings", out.Timings,
		"reminders", len(out.Reminders), "statements", len(out.Statements), "events", len(out.Events))

	s.writeJSON(w, out)
}

func normalizeAll(items []string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = norm.NFC.String(item)
	}
	return out
}

func (s *server) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		s.logger.Warn("write response failed", "error", err)
	}
}

func (s *server) writeFailure(w http.ResponseWriter, r *http.Request, operation string, err error) {
	if r.Context().Err() != nil {
		s.logger.Info(operation+" canceled by the client", "error", err)
		w.WriteHeader(statusCanceled)
		return
	}
	s.logger.Warn(operation+" failed", "error", err)
	http.Error(w, operation+" failed", http.StatusBadGateway)
}

// decodeRequest writes the error response itself when it returns false.
func decodeRequest(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes)).Decode(v)
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "request body is too large", http.StatusRequestEntityTooLarge)
	} else {
		http.Error(w, "request body is not valid JSON", http.StatusBadRequest)
	}
	return false
}

func (s *server) recall(ctx context.Context, in recallRequest) (recallResponse, error) {
	scopes := normalizeAll(in.Scopes)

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
	if len(scopes) == 0 {
		out.Reminders = []graph.Reminder{}
	} else {
		wg.Go(func() {
			out.Reminders, reminderErr = s.graph.RecallReminders(ctx, scopes, vec, recallThreshold, recallLimit)
		})
	}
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
