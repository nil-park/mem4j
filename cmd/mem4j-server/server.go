package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/recalllog"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

const (
	requestTimeout = 45 * time.Second
	statusCanceled = 499 // The client closed the request.
)

type server struct {
	apiKey string
	// recall holds every dependency except Query, which each request provides.
	recall        recall.Deps
	siwc          *siwc.Client
	conversations *conversationStore
	memory        *memoryTools
	recallCipher  *recalllog.Cipher
	logger        *slog.Logger
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+remote.PromptRecallPath, s.handlePromptRecall)
	mux.HandleFunc("POST "+remote.SessionContextPath, s.handleSessionContext)
	mux.HandleFunc("POST "+remote.SignInCheckPath, s.handleSignInCheck)
	mux.HandleFunc("POST "+remote.SIWCStatusPath, s.handleSIWCStatus)
	mux.HandleFunc("POST "+remote.SIWCPingPath, s.handleSIWCPing)
	mux.HandleFunc("POST "+remote.SIWCLogoutPath, s.handleSIWCLogout)
	mux.HandleFunc("POST "+remote.AccessTokenPath, s.handleAccessToken)
	mux.HandleFunc("POST "+remote.LoginBeginPath, s.handleLoginBegin)
	mux.HandleFunc("POST "+remote.LoginClientPath, s.handleLoginClient)
	mux.HandleFunc("POST "+remote.LoginFinishPath, s.handleLoginFinish)
	mux.HandleFunc("POST "+remote.ConversationPath, s.handleSaveConversation)
	mux.HandleFunc("POST "+remote.InjectionsPath, s.handleSaveInjections)
	mux.Handle("POST "+remote.MCPPath, s.memoryMCPHandler())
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

// writeJSON sends the whole response at once, so the client can use it while
// the handler is still running.
func (s *server) writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		s.logger.Error("encode response failed", "error", err)
		http.Error(w, "encode response failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	if _, err := w.Write(buf.Bytes()); err != nil {
		s.logger.Warn("write response failed", "error", err)
		return
	}
	if err := http.NewResponseController(w).Flush(); err != nil {
		s.logger.Warn("flush response failed", "error", err)
	}
}

func (s *server) writeFailure(w http.ResponseWriter, r *http.Request, operation string, err error) {
	if r.Context().Err() != nil {
		s.logger.Info(operation+" canceled by the client", "error", err)
		w.WriteHeader(statusCanceled)
		return
	}
	s.logger.Warn(operation+" failed", "error", err)
	s.writeJSON(w, http.StatusBadGateway, remote.Failure{Error: err.Error(), SignIn: recall.SignInStateOf(err)})
}

// decodeRequest writes the error response itself when it returns false.
func (s *server) decodeRequest(w http.ResponseWriter, r *http.Request, v any) bool {
	return s.decodeRequestWithin(w, r, remote.MaxRequestBytes, v)
}

func (s *server) decodeRequestWithin(w http.ResponseWriter, r *http.Request, maxBytes int64, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes)).Decode(v)
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		s.writeJSON(w, http.StatusRequestEntityTooLarge, remote.Failure{Error: "request body is too large"})
	} else {
		s.writeJSON(w, http.StatusBadRequest, remote.Failure{Error: "request body is not valid JSON"})
	}
	return false
}

func withTimeout(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), requestTimeout)
}
