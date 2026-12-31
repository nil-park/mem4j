package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/cloudlog"
	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/recalllog"
	"github.com/nil-park/mem4j/internal/remote"
)

// logBuffer can be read while a handler is still writing.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type recordLine struct {
	Time      time.Time
	Message   string
	SessionID string
	RecallID  string
	Failed    bool
	CostUSD   float64
	Threshold float64
	PromptID  string
	Body      string
}

func readRecords(t *testing.T, log string) map[string]recordLine {
	t.Helper()
	records := map[string]recordLine{}
	for line := range strings.Lines(log) {
		var rec recordLine
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		if rec.Body != "" {
			records[rec.Message] = rec
		}
	}
	return records
}

func TestRecallRecordsHideMemoriesAndErrors(t *testing.T) {
	embeds := 0
	var log logBuffer
	s := newTestServer(t, &fakeSecretManager{versions: []string{encodeSignIn(t, validSignIn())}}, &embeds)
	s.logger = cloudlog.New(&log)
	s.recall.RecallEvents = func(context.Context, []string, []float64, float64, int) ([]graph.Event, error) {
		return nil, errors.New("search error with 비밀 프롬프트")
	}
	req := remote.RecallRequest{
		Input:   recall.Input{Prompt: "비밀 프롬프트", ActiveScopes: []string{"scope-a"}, Threshold: 0.75, Limit: 5},
		Harness: conversation.Codex, SessionID: "s1", RecallID: recalllog.NewID(),
	}
	client := connect(t, s, testKey)
	if _, err := client.PromptRecall(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return strings.Contains(log.String(), `"message":"decision"`) })
	for _, secret := range []string{"비밀", "배포", "repo-a", "statement:s1"} {
		if strings.Contains(log.String(), secret) {
			t.Errorf("log shows %q: %s", secret, log.String())
		}
	}
	if !strings.Contains(log.String(), `"failedSteps":["search"]`) {
		t.Errorf("log = %s", log.String())
	}
	records := readRecords(t, log.String())
	q, d := records[recalllog.Query], records[recalllog.Decision]
	if q.SessionID != "s1" || q.RecallID != req.RecallID || q.Failed || q.CostUSD <= 0 || d.Threshold != recall.DecisionThreshold {
		t.Errorf("query = %+v, decision = %+v", q, d)
	}
	if body, err := s.recallCipher.Open(recalllog.Query, req.RecallID, q.Body); err != nil || len(body.Entities) != 1 || body.Entities[0] != "repo-a" {
		t.Errorf("query body = %+v, err = %v", body, err)
	}
	body, err := s.recallCipher.Open(recalllog.Decision, req.RecallID, d.Body)
	if err != nil || len(body.Kept) != 1 || body.Kept[0].Key != "statement:s1" || body.Kept[0].Title != "배포 <규칙>" ||
		body.Kept[0].Score == nil || *body.Kept[0].Score != 0.9 {
		t.Errorf("decision body = %+v, err = %v", body, err)
	}
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
	}
}

func TestInjectionIsLoggedAtItsOwnTime(t *testing.T) {
	embeds := 0
	var log logBuffer
	s := newTestServer(t, &fakeSecretManager{}, &embeds)
	s.logger = cloudlog.New(&log)
	client := connect(t, s, testKey)
	at := time.Date(2026, 12, 31, 3, 4, 5, 600_000_000, time.UTC)
	valid := remote.Injection{RecallID: recalllog.NewID(), Time: at, HookEvent: "UserPromptSubmit", PromptID: "p1", Error: "C:/비밀 실패", Text: "주입한 기억"}

	if err := client.SaveInjections(t.Context(), remote.SaveInjectionsRequest{Harness: conversation.Claude, SessionID: "s1", Injections: []remote.Injection{valid}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(log.String(), "비밀") || strings.Contains(log.String(), "주입한") {
		t.Errorf("log = %s", log.String())
	}
	rec := readRecords(t, log.String())[recalllog.Inject]
	body, err := s.recallCipher.Open(recalllog.Inject, valid.RecallID, rec.Body)
	if err != nil || !rec.Time.Equal(at) || !rec.Failed || rec.PromptID != "p1" || body.Text != valid.Text || body.Error != valid.Error {
		t.Errorf("record = %+v, body = %+v, err = %v", rec, body, err)
	}

	before := log.String()
	badID, noTime := valid, valid
	badID.RecallID, noTime.Time = "x", time.Time{}
	for name, in := range map[string]remote.SaveInjectionsRequest{
		"no injections":   {Harness: conversation.Claude, SessionID: "s1"},
		"unknown harness": {Harness: "other", SessionID: "s1", Injections: []remote.Injection{valid}},
		"bad session":     {Harness: conversation.Claude, SessionID: "../s1", Injections: []remote.Injection{valid}},
		"one bad ID":      {Harness: conversation.Claude, SessionID: "s1", Injections: []remote.Injection{valid, badID}},
		"no time":         {Harness: conversation.Claude, SessionID: "s1", Injections: []remote.Injection{noTime}},
		"too many":        {Harness: conversation.Claude, SessionID: "s1", Injections: slices.Repeat([]remote.Injection{valid}, remote.MaxInjections+1)},
	} {
		if err := client.SaveInjections(t.Context(), in); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if log.String() != before {
		t.Errorf("rejected requests left records: %s", strings.TrimPrefix(log.String(), before))
	}
}
