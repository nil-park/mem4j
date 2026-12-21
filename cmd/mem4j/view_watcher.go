package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

type viewWatcher struct {
	session          resolvedViewSession
	transcriptTailer *lineTailer
	hookLogTailer    *lineTailer

	mu         sync.RWMutex
	builder    *viewStateBuilder
	lastUsed   time.Time
	cachedJSON []byte
	clients    map[chan []byte]struct{}
}

func newViewWatcher(session resolvedViewSession) *viewWatcher {
	s := &viewWatcher{
		session:          session,
		transcriptTailer: newLineTailer(session.TranscriptPath),
		hookLogTailer:    newLineTailer(session.HookLogPath),
		builder:          newViewStateBuilder(),
		clients:          make(map[chan []byte]struct{}),
	}
	s.rebuildLocked()
	return s
}

func (s *viewWatcher) pollOnce() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	trLines, trReset, _ := s.transcriptTailer.readAppendedLines()
	logLines, logReset, _ := s.hookLogTailer.readAppendedLines()
	changed := false
	if trReset || logReset {
		s.builder = newViewStateBuilder()
		s.transcriptTailer = newLineTailer(s.session.TranscriptPath)
		s.hookLogTailer = newLineTailer(s.session.HookLogPath)
		trLines, _, _ = s.transcriptTailer.readAppendedLines()
		logLines, _, _ = s.hookLogTailer.readAppendedLines()
		changed = true
	}
	for _, line := range trLines {
		if s.builder.ingestTranscriptLine(line) {
			changed = true
		}
	}
	for _, line := range logLines {
		if s.builder.ingestHookLogLine(line) {
			changed = true
		}
	}

	if changed {
		s.rebuildLocked()
		for ch := range s.clients {
			select {
			case ch <- s.cachedJSON:
			default:
				select {
				case <-ch:
				default:
				}
				select {
				case ch <- s.cachedJSON:
				default:
				}
			}
		}
	}

	return changed
}

func (s *viewWatcher) rebuildLocked() {
	snap := buildSnapshot(s.builder, s.session.SessionID)
	data, err := json.Marshal(snap)
	if err == nil {
		s.cachedJSON = data
	}
}

func (s *viewWatcher) currentPayload() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cachedJSON
}

func (s *viewWatcher) hasSubscribers() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.clients) > 0
}

func (s *viewWatcher) subscribe() (chan []byte, []byte) {
	ch := make(chan []byte, 1)
	s.mu.Lock()
	s.clients[ch] = struct{}{}
	initial := s.cachedJSON
	s.mu.Unlock()
	return ch, initial
}

func (s *viewWatcher) unsubscribe(ch chan []byte) {
	s.mu.Lock()
	delete(s.clients, ch)
	s.mu.Unlock()
}

func (s *viewWatcher) handleState(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.currentPayload())
}

func (s *viewWatcher) handleInject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/inject/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	body, ok := s.builder.injectBody(id)
	s.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(body))
}

func (s *viewWatcher) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, initial := s.subscribe()
	defer s.unsubscribe(ch)

	if err := writeSSEState(w, initial); err != nil {
		return
	}
	flusher.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case payload := <-ch:
			if err := writeSSEState(w, payload); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeSSEState(w http.ResponseWriter, payload []byte) error {
	if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", payload); err != nil {
		return err
	}
	return nil
}
