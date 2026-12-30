package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
)

func TestResumeSavesARecordWithoutTheModel(t *testing.T) {
	conv := distill.Conversation{Harness: conversation.Codex, SessionID: "s", Generation: "7", Items: []conversation.Item{
		{Prompt: 1, Kind: conversation.KindPrompt, ID: "p1", Text: "a"},
	}}
	done, err := distill.Skipped(conv, "")
	if err != nil {
		t.Fatal(err)
	}
	rewritten := done
	rewritten.ItemsHash, rewritten.LastPromptID = "other", "missing"
	killed := distill.Run{Status: distill.StatusRunning}
	for name, c := range map[string]struct {
		runs     []distill.Run // newest first
		wantErr  bool
		status   string // empty when nothing is saved
		failures int
		stopped  bool
	}{
		"new content":              {nil, false, "", 0, false},
		"nothing new":              {[]distill.Run{killed, killed, done}, false, "ok", 0, false},
		"cannot continue":          {[]distill.Run{killed, rewritten}, true, "error", 2, false},
		"cannot continue, 3 times": {[]distill.Run{killed, killed, rewritten}, true, "error", 3, true},
	} {
		objects := map[string]*object{}
		var log bytes.Buffer
		rec := &recorder{store: testStore(t, objects, func(string) {}), logger: slog.New(slog.NewTextHandler(&log, nil)), items: conv.Items, failures: countFailures(c.runs)}
		if _, _, err := rec.resume(conv, c.runs); (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v", name, err)
		}
		status := ""
		for objectName, o := range objects {
			if strings.HasSuffix(objectName, "/run.json") {
				status = o.metadata["status"]
			}
		}
		if status != c.status || rec.failures != c.failures || strings.Contains(log.String(), "level=ERROR") != c.stopped {
			t.Errorf("%s: status = %q, failures = %d, log = %s", name, status, rec.failures, log.String())
		}
	}
}
