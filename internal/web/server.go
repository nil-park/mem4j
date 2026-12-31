// Package web serves the read-only viewer of saved sessions. It has no login of
// its own, so it must run behind one.
package web

import (
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/gcs"
	"github.com/nil-park/mem4j/internal/recalllog"
)

// RequestTimeout covers a session with many pages of log entries.
const RequestTimeout = 55 * time.Second

//go:embed assets
var assets embed.FS

var indexPage = template.Must(template.ParseFS(assets, "assets/index.html"))

type Server struct {
	Bucket *gcs.Bucket
	Logs   *Logs
	Cipher *recalllog.Cipher
	Commit string // that the binary was built from
	Logger *slog.Logger
}

func (s *Server) Handler() (http.Handler, error) {
	files, err := fs.Sub(assets, "assets")
	if err != nil {
		return nil, fmt.Errorf("open web assets: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /sessions/{harness}/{session}", s.handleIndex)
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServerFS(files)))
	mux.HandleFunc("GET /api/cycle", s.serveJSON(s.loadLastCycle))
	mux.HandleFunc("GET /api/sessions", s.serveJSON(s.listSessions))
	mux.HandleFunc("GET /api/sessions/{harness}/{session}", s.serveJSON(s.loadSession))
	mux.HandleFunc("GET /api/sessions/{harness}/{session}/items/{item}", s.serveJSON(s.loadItem))
	mux.HandleFunc("GET /api/sessions/{harness}/{session}/runs/{run}/tools", s.serveJSON(s.loadRunTools))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	}), nil
}

func (s *Server) handleIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := indexPage.Execute(w, s); err != nil {
		s.Logger.Warn("write page failed", "error", err)
	}
}

// requestError is an error that the user can act on.
type requestError struct {
	status  int
	message string
}

func (e *requestError) Error() string { return e.message }

func (s *Server) serveJSON(load func(ctx context.Context, r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
		defer cancel()
		out, err := load(ctx, r)
		status := http.StatusOK
		if err != nil {
			status = http.StatusBadGateway // Only Google Cloud calls can fail otherwise.
			var known *requestError
			if errors.As(err, &known) {
				status = known.status
			} else if r.Context().Err() == nil {
				s.Logger.Warn("request failed", "path", r.URL.Path, "error", err)
			}
			out = map[string]string{"error": err.Error()}
		}
		s.writeJSON(w, r, status, out)
	}
}

// writeJSON compresses the answer, because Cloud Run does not and limits its
// size.
func (s *Server) writeJSON(w http.ResponseWriter, r *http.Request, status int, out any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Vary", "Accept-Encoding")
	var body io.Writer = w
	closeBody := func() error { return nil }
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		body, closeBody = zw, zw.Close
	}
	w.WriteHeader(status)
	enc := json.NewEncoder(body)
	enc.SetEscapeHTML(false)
	if err := errors.Join(enc.Encode(out), closeBody()); err != nil && r.Context().Err() == nil {
		s.Logger.Warn("write response failed", "error", err)
	}
}

func (s *Server) loadLastCycle(ctx context.Context, _ *http.Request) (any, error) {
	last, err := s.Logs.lastCycle(ctx, time.Now())
	return map[string]*cycle{"last": last}, err
}
