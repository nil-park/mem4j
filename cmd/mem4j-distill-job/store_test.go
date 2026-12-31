package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
)

type object struct {
	generation int
	data       []byte
	metadata   map[string]string
}

func testStore(t *testing.T, objects map[string]*object, afterStat func(name string)) store {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			saveUpload(t, r, objects)
			_, _ = w.Write([]byte("{}"))
			return
		}
		escaped, isObject := strings.CutPrefix(r.URL.EscapedPath(), "/storage/v1/b/b/o/")
		if !isObject {
			items := []map[string]any{}
			for _, name := range slices.Sorted(maps.Keys(objects)) {
				if strings.HasPrefix(name, r.URL.Query().Get("prefix")) {
					items = append(items, map[string]any{"name": name, "generation": fmt.Sprint(objects[name].generation), "metadata": objects[name].metadata})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
			return
		}
		name, _ := url.PathUnescape(escaped)
		o := objects[name]
		switch {
		case o == nil:
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Query().Get("alt") != "media":
			_ = json.NewEncoder(w).Encode(map[string]any{"generation": fmt.Sprint(o.generation), "metadata": o.metadata})
			afterStat(name)
		case r.URL.Query().Get("generation") != fmt.Sprint(o.generation):
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = w.Write(o.data)
		}
	}))
	t.Cleanup(srv.Close)
	return store{&gcs.Bucket{Client: srv.Client(), BaseURL: srv.URL, Name: "b"}}
}

func saveUpload(t *testing.T, r *http.Request, objects map[string]*object) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		t.Error(err)
		return
	}
	parts := multipart.NewReader(r.Body, params["boundary"])
	var resource struct {
		Name     string
		Metadata map[string]string
	}
	part, err := parts.NextPart()
	if err == nil {
		err = json.NewDecoder(part).Decode(&resource)
	}
	if err == nil {
		part, err = parts.NextPart()
	}
	if err != nil {
		t.Error(err)
		return
	}
	data, err := io.ReadAll(part)
	if err != nil {
		t.Error(err)
	}
	objects[resource.Name] = &object{generation: 1, data: data, metadata: resource.Metadata}
}

func TestBaselinesCoverOnlyConversationsWithoutASuccess(t *testing.T) {
	var conv conversation.Conversation
	conv.Add(conversation.Item{Kind: conversation.KindPrompt, ID: "p1", Text: "안녕"})
	data, err := conv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	saved := func() *object {
		return &object{5, data, map[string]string{"workDirs": `[]`, "rulesVersion": "1"}}
	}
	objects := map[string]*object{
		"transcripts/agy/new.jsonl.gz":    saved(),
		"transcripts/agy/failed.jsonl.gz": saved(),
		"transcripts/codex/done.jsonl.gz": saved(),
		"distill/agy/failed/1/run.json":   {generation: 1, metadata: map[string]string{"status": "error"}},
		"distill/codex/done/1/run.json":   {generation: 1, metadata: map[string]string{"status": "ok", "generation": "4", "complete": "true"}},
	}
	s := testStore(t, objects, func(string) {})
	if err := s.saveBaselines(t.Context(), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	conversations, records, err := s.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range distill.ListProgress(conversations, records) {
		if p.IsDue() != (p.ID == "done") {
			t.Errorf("%+v", p)
		}
	}
	runs, err := s.loadRuns(t.Context(), conversation.Agy, "new")
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if first, _, err := distill.Resume(conv.Items, runs); err != nil || first != 2 {
		t.Errorf("first = %d, %v", first, err)
	}
}

func TestLoadConversationWhileItIsReplaced(t *testing.T) {
	var conv conversation.Conversation
	conv.Add(conversation.Item{Kind: conversation.KindPrompt, Text: "안녕"})
	data, err := conv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	saved := &object{1, data, map[string]string{"workDirs": `["C:/저장소"]`, "rulesVersion": "2"}}
	uploads := 1
	s := testStore(t, map[string]*object{"transcripts/codex/s.jsonl.gz": saved}, func(string) {
		if uploads > 0 {
			uploads--
			saved.generation++
		}
	})
	got, err := s.loadConversation(t.Context(), conversation.Codex, "s")
	if err != nil || got.Generation != "2" || got.RulesVersion != 2 || len(got.Items) != 1 || got.WorkDirs[0] != "C:/저장소" {
		t.Errorf("got %+v, %v", got, err)
	}
	uploads = conversationAttempts
	if _, err := s.loadConversation(t.Context(), conversation.Codex, "s"); err == nil {
		t.Error("a copy that kept changing was accepted")
	}
	if _, err := s.loadConversation(t.Context(), conversation.Codex, "missing"); err == nil {
		t.Error("a missing conversation was accepted")
	}
}

func TestLoadRunsStopsAtTheLatestSuccess(t *testing.T) {
	record := func(status distill.Status) *object {
		return &object{generation: 1, data: []byte(`{"status":"` + string(status) + `"}`)}
	}
	s := testStore(t, map[string]*object{
		"distill/codex/s/3/report.md": record("not a record"),
		"distill/codex/s/1/run.json":  record(distill.StatusOK),
		"distill/codex/s/2/run.json":  record(distill.StatusOK),
		"distill/codex/s/3/run.json":  record(distill.StatusError),
	}, func(string) {})
	runs, err := s.loadRuns(t.Context(), conversation.Codex, "s")
	if err != nil || len(runs) != 2 || runs[0].Status != distill.StatusError || runs[1].Status != distill.StatusOK {
		t.Errorf("runs = %+v, %v", runs, err)
	}
}
