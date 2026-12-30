package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/cloudlog"
	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/remote"
)

// fakeStorage keeps one object and applies ifGenerationMatch.
type fakeStorage struct {
	t *testing.T

	mu         sync.Mutex
	name       string
	generation int
	metadata   map[string]string
	data       []byte
	status     int    // when set, every request fails with it
	onStat     func() // runs after an object is read, holding mu
}

func (f *fakeStorage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status != 0 {
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, `{"error":{"message":"no access"}}`)
		return
	}
	if r.Method == http.MethodGet {
		name, ok := strings.CutPrefix(r.URL.EscapedPath(), "/storage/v1/b/bucket-a/o/")
		if !ok || strings.Contains(name, "/") {
			f.t.Errorf("object path = %s, want an escaped name", r.URL.EscapedPath())
		}
		if f.generation == 0 {
			http.Error(w, "missing", http.StatusNotFound)
		} else {
			_ = json.NewEncoder(w).Encode(map[string]any{"generation": strconv.Itoa(f.generation), "metadata": f.metadata})
		}
		if f.onStat != nil {
			f.onStat()
		}
		return
	}
	if got := r.URL.Query().Get("ifGenerationMatch"); got != strconv.Itoa(f.generation) {
		http.Error(w, "changed", http.StatusPreconditionFailed)
		return
	}
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		f.t.Error(err)
	}
	parts := multipart.NewReader(r.Body, params["boundary"])
	var object struct {
		Name            string            `json:"name"`
		ContentEncoding string            `json:"contentEncoding"`
		Metadata        map[string]string `json:"metadata"`
	}
	part, err := parts.NextPart()
	if err != nil || json.NewDecoder(part).Decode(&object) != nil || object.ContentEncoding != "" {
		f.t.Errorf("object = %+v, err = %v", object, err)
	}
	if part, err = parts.NextPart(); err != nil {
		f.t.Fatal(err)
	}
	f.data, _ = io.ReadAll(part)
	f.name, f.metadata = object.Name, object.Metadata
	f.generation++
	_, _ = io.WriteString(w, `{}`)
}

func newConversationClient(t *testing.T, storage *fakeStorage, log io.Writer) *remote.Client {
	t.Helper()
	storage.t = t
	srv := httptest.NewServer(storage)
	t.Cleanup(srv.Close)
	embeds := 0
	s := newTestServer(t, &fakeSecretManager{}, &embeds)
	s.logger = cloudlog.New(log)
	s.conversations = newConversationStore(srv.Client(), "bucket-a")
	s.conversations.bucket.BaseURL = srv.URL
	return connect(t, s, testKey)
}

var readAt = time.Date(2026, 12, 29, 1, 2, 3, 400, time.UTC)

func saveRequest(readAt time.Time, prompts, rules int, body string) remote.SaveConversationRequest {
	return remote.SaveConversationRequest{
		Harness: conversation.Claude, SessionID: "session-1", ReadAt: readAt, Prompts: prompts, RulesVersion: rules,
		WorkDirs: []string{"C:/저장소"}, Data: append([]byte{0x1f, 0x8b}, body...),
	}
}

func TestSaveConversationReplacesOnlyWithNewerContent(t *testing.T) {
	var log bytes.Buffer
	storage := &fakeStorage{}
	client := newConversationClient(t, storage, &log)
	for _, step := range []struct {
		name         string
		in           remote.SaveConversationRequest
		wantOutdated bool
		wantErr      string
		wantBody     string
	}{
		{"first", saveRequest(readAt, 3, 1, "first"), false, "", "first"},
		{"same time", saveRequest(readAt, 3, 1, "same"), true, "", "first"},
		{"older", saveRequest(readAt.Add(-time.Nanosecond), 4, 1, "older"), true, "", "first"},
		{"newer", saveRequest(readAt.Add(time.Nanosecond), 3, 1, "newer"), false, "", "newer"},
		{"fewer prompts", saveRequest(readAt.Add(time.Second), 2, 1, "fewer"), false, "fewer prompts", "newer"},
		{"fewer prompts under new rules", saveRequest(readAt.Add(time.Second), 2, 2, "rules"), false, "", "rules"},
		{"fewer prompts under old rules", saveRequest(readAt.Add(time.Minute), 1, 1, "old rules"), false, "fewer prompts", "rules"},
	} {
		out, err := client.SaveConversation(t.Context(), step.in)
		if (err == nil) != (step.wantErr == "") || (err != nil && !strings.Contains(err.Error(), step.wantErr)) || out.Outdated != step.wantOutdated {
			t.Errorf("%s: out = %+v, err = %v", step.name, out, err)
		}
		if got := string(storage.data[2:]); got != step.wantBody {
			t.Errorf("%s: saved %q, want %q", step.name, got, step.wantBody)
		}
	}
	if storage.name != "transcripts/claude/session-1.jsonl.gz" || storage.metadata["workDirs"] != `["C:/저장소"]` {
		t.Errorf("name = %s, metadata = %v", storage.name, storage.metadata)
	}
	if strings.Count(log.String(), `"severity":"ERROR"`) != 2 {
		t.Errorf("log = %s, want an error for each refused conversation", log.String())
	}
}

func TestSaveConversationChecksAgainAfterAConflict(t *testing.T) {
	storage := &fakeStorage{}
	client := newConversationClient(t, storage, io.Discard)
	storage.onStat = func() { // A newer upload lands between the check and the write.
		storage.onStat = nil
		storage.generation = 7
		storage.metadata = map[string]string{"readAt": readAt.Add(time.Hour).Format(time.RFC3339Nano), "prompts": "9", "rulesVersion": "1"}
		storage.data = []byte("newer")
	}
	out, err := client.SaveConversation(t.Context(), saveRequest(readAt, 3, 1, "late"))
	if err != nil || !out.Outdated || string(storage.data) != "newer" {
		t.Errorf("out = %+v, err = %v, data = %s", out, err, storage.data)
	}

	stats := 0
	storage.onStat = func() { stats++; storage.generation++ }
	if _, err := client.SaveConversation(t.Context(), saveRequest(readAt.Add(2*time.Hour), 9, 1, "x")); err == nil || stats != conversationAttempts {
		t.Errorf("err = %v after %d attempts, want a failure after %d", err, stats, conversationAttempts)
	}
}

func TestSaveConversationFailures(t *testing.T) {
	storage := &fakeStorage{}
	client := newConversationClient(t, storage, io.Discard)
	for name, change := range map[string]func(*remote.SaveConversationRequest){
		"harness":    func(in *remote.SaveConversationRequest) { in.Harness = "other" },
		"session ID": func(in *remote.SaveConversationRequest) { in.SessionID = "../x" },
		"time":       func(in *remote.SaveConversationRequest) { in.ReadAt = time.Time{} },
		"prompts":    func(in *remote.SaveConversationRequest) { in.Prompts = 0 },
		"rules":      func(in *remote.SaveConversationRequest) { in.RulesVersion = 0 },
		"data":       func(in *remote.SaveConversationRequest) { in.Data = []byte("plain") },
	} {
		in := saveRequest(readAt, 1, 1, "x")
		change(&in)
		if _, err := client.SaveConversation(t.Context(), in); err == nil || !strings.Contains(err.Error(), "incomplete") {
			t.Errorf("%s: err = %v, want a rejected request", name, err)
		}
	}
	big := saveRequest(readAt, 1, 1, "")
	big.Data = append(big.Data, make([]byte, remote.MaxRequestBytes+1)...)
	if _, err := client.SaveConversation(t.Context(), big); err != nil {
		t.Errorf("larger than a recall request: %v", err)
	}
	big.Data = append(big.Data, make([]byte, remote.MaxConversationBytes)...)
	if _, err := client.SaveConversation(t.Context(), big); err == nil {
		t.Error("oversized conversation was accepted")
	}

	generation := storage.generation
	storage.metadata = map[string]string{}
	if _, err := client.SaveConversation(t.Context(), saveRequest(readAt.Add(time.Hour), 1, 1, "x")); err == nil || storage.generation != generation {
		t.Errorf("unreadable metadata: err = %v, generation = %d", err, storage.generation)
	}
	storage.status = http.StatusServiceUnavailable
	if _, err := client.SaveConversation(t.Context(), saveRequest(readAt, 1, 1, "x")); err == nil || !strings.Contains(err.Error(), "503 no access") {
		t.Errorf("storage failure: err = %v", err)
	}
}
