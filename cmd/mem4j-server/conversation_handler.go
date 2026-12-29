package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/nil-park/mem4j/internal/remote"
)

// A large conversation can arrive over a slow connection, so this handler gives
// receiving and saving a time limit each instead of the server's shorter ones.
const (
	conversationReadTimeout = 40 * time.Second
	conversationSaveTimeout = 45 * time.Second
)

var (
	sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
	gzipMagic        = []byte{0x1f, 0x8b}
)

func (s *server) handleSaveConversation(w http.ResponseWriter, r *http.Request) {
	control := http.NewResponseController(w)
	readDeadline := time.Now().Add(conversationReadTimeout)
	writeDeadline := readDeadline.Add(conversationSaveTimeout + 5*time.Second)
	if err := errors.Join(control.SetReadDeadline(readDeadline), control.SetWriteDeadline(writeDeadline)); err != nil {
		s.logger.Warn("extend request deadlines failed", "error", err)
	}
	var in remote.SaveConversationRequest
	if !s.decodeRequestWithin(w, r, remote.MaxConversationBytes, &in) {
		return
	}
	if !in.Harness.Valid() || !sessionIDPattern.MatchString(in.SessionID) || in.ReadAt.IsZero() ||
		in.Prompts < 1 || in.RulesVersion < 1 || !bytes.HasPrefix(in.Data, gzipMagic) {
		s.writeJSON(w, http.StatusBadRequest, remote.Failure{Error: "conversation request is incomplete"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), conversationSaveTimeout)
	defer cancel()
	outdated, err := s.conversations.Save(ctx, in)
	if errors.Is(err, errFewerPrompts) {
		s.logger.Error("conversation refused", "harness", in.Harness, "session", in.SessionID, "error", err)
		s.writeJSON(w, http.StatusConflict, remote.Failure{Error: err.Error()})
		return
	}
	if err != nil {
		s.writeFailure(w, r, "save conversation", err)
		return
	}
	s.writeJSON(w, http.StatusOK, remote.SaveConversationResponse{Outdated: outdated})
}
