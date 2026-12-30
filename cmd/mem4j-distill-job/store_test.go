package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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
		escaped, isObject := strings.CutPrefix(r.URL.EscapedPath(), "/storage/v1/b/b/o/")
		if !isObject {
			var items []map[string]string
			for _, name := range []string{"distill/codex/s/1/report.md", "distill/codex/s/1/run.json", "distill/codex/s/2/run.json", "distill/codex/s/3/run.json"} {
				items = append(items, map[string]string{"name": name})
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
		"distill/codex/s/1/run.json": record(distill.StatusOK),
		"distill/codex/s/2/run.json": record(distill.StatusOK),
		"distill/codex/s/3/run.json": record(distill.StatusError),
	}, func(string) {})
	runs, err := s.loadRuns(t.Context(), conversation.Codex, "s")
	if err != nil || len(runs) != 2 || runs[0].Status != distill.StatusError || runs[1].Status != distill.StatusOK {
		t.Errorf("runs = %+v, %v", runs, err)
	}
}
