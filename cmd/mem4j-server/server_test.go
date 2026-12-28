package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/graph"
)

type fakeGraph struct {
	scopes   []string
	eventErr error
}

func (f *fakeGraph) RecallReminders(_ context.Context, scopes []string, _ []float64, _ float64, _ int) ([]graph.Reminder, error) {
	f.scopes = scopes
	return []graph.Reminder{{Key: "r1", Title: "커밋 <규칙>"}}, nil
}

func (f *fakeGraph) RecallStatements(context.Context, []string, []float64, float64, int) ([]graph.Statement, error) {
	return []graph.Statement{{Key: "s1"}}, nil
}

func (f *fakeGraph) RecallEvents(context.Context, []string, []float64, float64, int) ([]graph.Event, error) {
	return []graph.Event{{Key: "e1"}}, f.eventErr
}

func newTestServer(g *fakeGraph, embedded *[]string) *server {
	return &server{
		apiKey: "test-key",
		embed: func(_ context.Context, text, _ string) ([]float64, error) {
			*embedded = append(*embedded, text)
			return []float64{1}, nil
		},
		graph:     g,
		logger:    newLogger(io.Discard),
		startedAt: time.Now(),
	}
}

func post(s *server, path, authorization, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	s.handler().ServeHTTP(rec, req)
	return rec
}

func TestRejectsRequestsWithoutTheAPIKey(t *testing.T) {
	for name, authorization := range map[string]string{
		"missing":      "",
		"empty bearer": "Bearer ",
		"wrong key":    "Bearer wrong",
		"key prefix":   "Bearer test",
		"other scheme": "Basic test-key",
		"key only":     "test-key",
	} {
		for _, path := range []string{"/v1/recall", "/unknown"} {
			var embedded []string
			rec := post(newTestServer(&fakeGraph{}, &embedded), path, authorization, `{"prompt":"p"}`)
			if rec.Code != http.StatusUnauthorized || len(embedded) != 0 {
				t.Errorf("%s %s: status = %d, embedded = %v; want 401 before any work", name, path, rec.Code, embedded)
			}
		}
	}
}

func TestServerWithoutAPIKeyRejectsEveryRequest(t *testing.T) {
	var embedded []string
	s := newTestServer(&fakeGraph{}, &embedded)
	s.apiKey = ""
	for _, authorization := range []string{"", "Bearer ", "Bearer"} {
		if rec := post(s, "/v1/recall", authorization, `{"prompt":"p"}`); rec.Code != http.StatusUnauthorized {
			t.Errorf("authorization %q: status = %d, want 401", authorization, rec.Code)
		}
	}
}

func TestRecallReturnsMemoriesForNormalizedInput(t *testing.T) {
	var embedded []string
	g := &fakeGraph{}
	rec := post(newTestServer(g, &embedded), "/v1/recall", "Bearer test-key",
		"{\"prompt\":\"\u1100\u1161\",\"scopes\":[\"\u1102\u1161\"]}")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if !slices.Equal(embedded, []string{"\uac00"}) || !slices.Equal(g.scopes, []string{"\ub098"}) {
		t.Errorf("embedded = %q, scopes = %q; want NFC text", embedded, g.scopes)
	}
	if !strings.Contains(rec.Body.String(), "커밋 <규칙>") {
		t.Errorf("body escapes text: %s", rec.Body)
	}
	var out recallResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Reminders) != 1 || out.Reminders[0].Key != "r1" || len(out.Statements) != 1 || out.Statements[0].Key != "s1" ||
		len(out.Events) != 1 || out.Events[0].Key != "e1" {
		t.Errorf("response = %+v", out)
	}
}

func TestRecallWithoutScopesSkipsReminders(t *testing.T) {
	var embedded []string
	rec := post(newTestServer(&fakeGraph{}, &embedded), "/v1/recall", "Bearer test-key", `{"prompt":"p"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reminders":[]`) {
		t.Errorf("status = %d, body = %s; want an empty reminder list", rec.Code, rec.Body)
	}
}

func TestRecallCanceledByTheClientIsNotReportedAsSuccess(t *testing.T) {
	var embedded []string
	s := newTestServer(&fakeGraph{eventErr: context.Canceled}, &embedded)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/recall", strings.NewReader(`{"prompt":"p"}`))
	req.Header.Set("Authorization", "Bearer test-key")
	rec := httptest.NewRecorder()
	s.handler().ServeHTTP(rec, req)
	if rec.Code != statusCanceled {
		t.Errorf("status = %d, want %d", rec.Code, statusCanceled)
	}
}

func TestRecallRejectsBadBodies(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"empty body":   {"", http.StatusBadRequest},
		"broken JSON":  {"{", http.StatusBadRequest},
		"blank prompt": {`{"prompt":"  "}`, http.StatusBadRequest},
		"too large":    {`{"prompt":"` + strings.Repeat("a", maxRequestBytes) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		var embedded []string
		if rec := post(newTestServer(&fakeGraph{}, &embedded), "/v1/recall", "Bearer test-key", tc.body); rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, tc.want)
		}
	}
}

func TestRecallFailureKeepsDetailsInTheLog(t *testing.T) {
	var embedded []string
	var log bytes.Buffer
	s := newTestServer(&fakeGraph{eventErr: errors.New("connection reset by graph-host")}, &embedded)
	s.logger = newLogger(&log)
	rec := post(s, "/v1/recall", "Bearer test-key", `{"prompt":"p"}`)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "graph-host") {
		t.Errorf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if !strings.Contains(log.String(), `"severity":"WARNING"`) || !strings.Contains(log.String(), "graph-host") {
		t.Errorf("log = %s", log.String())
	}
}

func TestReadAPIKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api-key.txt")
	if _, err := readAPIKey(path); err == nil {
		t.Error("missing file: want an error")
	}
	for content, want := range map[string]string{"abc\r\n": "abc", " \n": ""} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readAPIKey(path)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("readAPIKey(%q) = %q, %v", content, got, err)
		}
	}
}
