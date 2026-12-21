package main

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"maps"
	"net/http"
	"sync"
	"time"
)

//go:embed view_assets/*
var viewAssetsFS embed.FS

const viewWatcherIdleTimeout = 5 * time.Minute

type viewServer struct {
	roots          viewSessionRoots
	resolveHookLog func(string, string) (string, bool, error)
	mu             sync.Mutex
	watchers       map[string]*viewWatcher
}

func newViewServer(roots viewSessionRoots) *viewServer {
	return &viewServer{roots: roots, resolveHookLog: resolveHookLogPath, watchers: make(map[string]*viewWatcher)}
}

func (s *viewServer) runPoller(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.pollWatchers(now)
		}
	}
}

func (s *viewServer) pollWatchers(now time.Time) {
	s.mu.Lock()
	watchers := maps.Clone(s.watchers)
	s.mu.Unlock()
	active := make([]*viewWatcher, 0, len(watchers))
	for id, watcher := range watchers {
		hasSubscribers := watcher.hasSubscribers()
		s.mu.Lock()
		if s.watchers[id] == watcher {
			if hasSubscribers {
				if now.After(watcher.lastUsed) {
					watcher.lastUsed = now
				}
				active = append(active, watcher)
			} else if now.Sub(watcher.lastUsed) >= viewWatcherIdleTimeout {
				delete(s.watchers, id)
			}
		}
		s.mu.Unlock()
	}
	for _, watcher := range active {
		watcher.pollOnce()
	}
}

func (s *viewServer) watcherForRequest(w http.ResponseWriter, r *http.Request) *viewWatcher {
	id := r.URL.Query().Get("session")
	if !validViewSessionID(id) {
		http.Error(w, "missing or invalid session", http.StatusBadRequest)
		return nil
	}
	s.mu.Lock()
	watcher := s.watchers[id]
	if watcher == nil {
		s.mu.Unlock()
		session, err := findClaudeSessionByID(s.roots.ClaudeProjects, id)
		if err != nil {
			http.NotFound(w, r)
			return nil
		}
		session.HookLogPath, _, err = s.resolveHookLog("", id)
		if err != nil {
			http.Error(w, "resolve hook log: "+err.Error(), http.StatusInternalServerError)
			return nil
		}
		candidate := newViewWatcher(session)
		s.mu.Lock()
		watcher = s.watchers[id]
		if watcher == nil {
			watcher = candidate
			s.watchers[id] = watcher
		}
	}
	watcher.lastUsed = time.Now()
	s.mu.Unlock()
	if !watcher.hasSubscribers() {
		watcher.pollOnce()
	}
	return watcher
}

func (s *viewServer) handler() http.Handler {
	mux := http.NewServeMux()
	assets, _ := fs.Sub(viewAssetsFS, "view_assets")
	mux.HandleFunc("GET /api/sessions", s.handleSessions)
	mux.HandleFunc("GET /api/state", s.withWatcher((*viewWatcher).handleState))
	mux.HandleFunc("GET /api/inject/", s.withWatcher((*viewWatcher).handleInject))
	mux.HandleFunc("GET /events", s.withWatcher((*viewWatcher).handleEvents))
	mux.Handle("GET /", http.FileServer(http.FS(assets)))
	return mux
}

func (s *viewServer) withWatcher(handle func(*viewWatcher, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if watcher := s.watcherForRequest(w, r); watcher != nil {
			handle(watcher, w, r)
		}
	}
}

func (s *viewServer) handleSessions(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		Sessions []viewSessionEntry `json:"sessions"`
	}{scanViewSessions(s.roots)})
}
