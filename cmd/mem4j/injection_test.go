package main

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/recalllog"
	"github.com/nil-park/mem4j/internal/remote"
)

func TestFindInjectionsInEachHarness(t *testing.T) {
	id := recalllog.NewID()
	prompt := addRecallID(mem4jPromptContextHeader+"\n기억", id)
	session := addRecallID(mem4jSessionContextHeader+"\n지침", id)
	// A memory can quote the header of another injection.
	quoting := addRecallID(mem4jPromptContextHeader+"\n"+addRecallID(mem4jSessionContextHeader+"\n인용", recalllog.NewID()), id)
	cutClaude := "<persisted-output>\nOutput too large (22KB). Full output saved to: C:\\Users\\user\\tool-results\\hook-1-additionalContext.txt\n\nPreview (first 2KB):\n" + prompt
	cutCodex := prompt + "\n…\nC:\\Temp\\hook_outputs\\s1\\0a-1b.txt"
	claude := func(kind, text string) string {
		return `{"type":"attachment","timestamp":"2026-12-31T01:00:00.5Z","attachment":{"type":"` + kind + `","content":[` + mustJSON(t, text) + `],"stdout":` + mustJSON(t, text) + `}}`
	}
	codex := func(role, text string) string {
		return `{"type":"response_item","timestamp":"2026-12-31T01:00:00.5Z","payload":{"type":"message","role":"` + role + `","content":[{"type":"input_text","text":` + mustJSON(t, text) + `}]}}`
	}
	for name, tc := range map[string]struct {
		harness       conversation.Harness
		lines         []string
		text, cutFile string
	}{
		"claude":            {conversation.Claude, []string{claude("hook_success", "x"+prompt), claude("hook_additional_context", prompt)}, prompt, ""},
		"claude, cut":       {conversation.Claude, []string{claude("hook_additional_context", cutClaude)}, cutClaude, "hook-1-additionalContext.txt"},
		"claude, quoting":   {conversation.Claude, []string{claude("hook_additional_context", quoting)}, quoting, ""},
		"claude, tool":      {conversation.Claude, []string{claude("hook_success", prompt)}, "", ""},
		"codex, cut":        {conversation.Codex, []string{codex("developer", cutCodex)}, cutCodex, "0a-1b.txt"},
		"codex, from user":  {conversation.Codex, []string{codex("user", prompt)}, "", ""},
		"codex, other file": {conversation.Codex, []string{codex("developer", prompt+"\nhook_outputs/<session_id>/<uuid>.txt")}, prompt + "\nhook_outputs/<session_id>/<uuid>.txt", ""},
		"agy, both": {conversation.Agy, []string{
			agySDKMessage(t, 1, "2026-12-31T01:00:00Z", "PreInvocation", session, false),
			agySDKMessage(t, 2, "2026-12-31T01:00:00Z", "PreInvocation", prompt, false),
		}, session + "\n\n" + prompt, ""},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTranscript(t, "transcript_full.jsonl", tc.lines...)
			found, err := findInjections(tc.harness, path, "s1")
			if err != nil || found[id].text != tc.text || found[id].cutFile != tc.cutFile {
				t.Errorf("found = %+v, err = %v", found[id], err)
			}
		})
	}
}

func TestSettledInjections(t *testing.T) {
	const day = "2026-12-31T"
	run := func(id, prompt, end string) hookLogEntry {
		return hookLogEntry{Event: "claude-user-prompt", RecallID: id, PromptHash: promptHash(prompt), Timestamp: day + end + "Z", DurationMs: 5000}
	}
	injected := func(e hookLogEntry) hookLogEntry { e.InjectedChars = 10; return e }
	start := hookLogEntry{Event: "claude-session-start", RecallID: "S", Timestamp: day + "01:00:00Z", InjectedChars: 10}
	prompt := func(id, text, at string) conversation.Item {
		return conversation.Item{Kind: conversation.KindPrompt, ID: id, Text: text, Time: day + at + "Z"}
	}
	short := run("", "응", "01:09:00")
	found := map[string]transcriptInjection{"S": {text: "지침", time: day + "01:00:01Z"}, "A": {text: "기억", time: day + "01:01:00Z"}}
	for name, tc := range map[string]struct {
		runs  []hookLogEntry
		items []conversation.Item
		want  []string // recall ID, prompt ID, and what is missing
	}{
		"session start needs no prompt": {[]hookLogEntry{start}, nil, []string{"S  "}},
		"prompt in the conversation":    {[]hookLogEntry{injected(run("A", " 배포하자\n", "01:01:05"))}, []conversation.Item{prompt("p1", "배포하자", "01:01:00")}, []string{"A p1 "}},
		"no memory for the prompt":      {[]hookLogEntry{run("B", "배포하자", "01:01:05")}, []conversation.Item{prompt("p1", "배포하자", "01:01:00")}, []string{"B p1 no text"}},
		"text not written yet":          {[]hookLogEntry{injected(run("B", "배포하자", "01:01:05"))}, []conversation.Item{prompt("p1", "배포하자", "01:01:00")}, nil},
		"text dropped by the harness": {[]hookLogEntry{injected(run("B", "배포하자", "01:01:05")), short},
			[]conversation.Item{prompt("p1", "배포하자", "01:01:00"), prompt("p2", "응", "01:09:00")}, []string{"B p1 no text"}},
		"queued prompt": {[]hookLogEntry{run("B", "하나", "01:01:05"), run("C", "대기", "01:02:05")}, []conversation.Item{prompt("p1", "하나", "01:01:00")}, []string{"B p1 no text"}},
		"cancelled, then a short prompt": {[]hookLogEntry{run("B", "취소", "01:01:05"), short},
			[]conversation.Item{prompt("p1", "응", "01:09:00")}, []string{"B  cancelled"}},
		"cancelled, then sent again": {[]hookLogEntry{run("B", "계속", "01:01:05"), run("C", "계속", "01:01:15")},
			[]conversation.Item{prompt("p1", "계속", "01:01:10")}, []string{"B  cancelled", "C p1 no text"}},
		"same text queued twice": {[]hookLogEntry{run("B", "계속", "01:00:05"), run("C", "계속", "01:04:05")},
			[]conversation.Item{prompt("p1", "계속", "01:05:00"), prompt("p2", "계속", "01:09:00")}, []string{"B p1 no text", "C p2 no text"}},
		"same text queued twice, second still waiting": {[]hookLogEntry{injected(run("A", "계속", "01:00:05")), injected(run("B", "계속", "01:04:05"))},
			[]conversation.Item{prompt("p1", "계속", "01:05:00")}, []string{"A p1 "}},
		"same text from before the IDs": {[]hookLogEntry{run("B", "계속", "03:00:05")}, []conversation.Item{prompt("p1", "계속", "01:05:00")}, nil},
		"already sent, but still paired": {[]hookLogEntry{run("B", "계속", "01:01:05"), run("C", "계속", "01:04:05"), {SentRecallIDs: []string{"B"}}},
			[]conversation.Item{prompt("p1", "계속", "01:01:00")}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, inj := range settledInjections(tc.runs, tc.items, found) {
				missing := ""
				if inj.Cancelled {
					missing = "cancelled"
				} else if inj.Text == "" {
					missing = "no text"
				}
				got = append(got, strings.Join([]string{inj.RecallID, inj.PromptID, missing}, " "))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUploadSendsEachInjectionOnce(t *testing.T) {
	dir := t.TempDir()
	cfgPath, logPath := filepath.Join(dir, "config.json"), filepath.Join(dir, "hook.log")
	writeViewFixture(t, cfgPath, `{"default":{"serverUrl":"https://mem4j.example.com"}}`)
	id := recalllog.NewID()
	text := addRecallID(mem4jPromptContextHeader+"\n기억", id)
	transcript := writeTranscript(t, "t.jsonl",
		`{"type":"user","uuid":"u1","timestamp":"2026-12-31T01:00:00Z","message":{"content":"배포하자"}}`,
		`{"type":"attachment","timestamp":"2026-12-31T01:00:05.25Z","attachment":{"type":"hook_additional_context","content":[`+mustJSON(t, text)+`]}}`)
	appendHookLog(logPath, "s1", hookLogEntry{
		Timestamp: "2026-12-31T01:00:05Z", Event: "claude-user-prompt", Status: "ok", RecallID: id, PromptHash: promptHash("배포하자"), InjectedChars: 10, Error: "boom", DurationMs: 5000,
	})
	job := uploadJob{harness: conversation.Claude, sessionID: "s1", transcriptPath: transcript, configPath: cfgPath, logPath: logPath}
	var sent []remote.SaveInjectionsRequest
	sendErr := errors.New("server down")
	deps := uploadDeps{
		saveConversation: func(context.Context, string, remote.SaveConversationRequest) (remote.SaveConversationResponse, error) {
			return remote.SaveConversationResponse{}, nil
		},
		saveInjections: func(_ context.Context, _ string, in remote.SaveInjectionsRequest) error {
			sent = append(sent, in)
			return sendErr
		},
	}
	runConversationUpload(job, &bytes.Buffer{}, deps)
	sendErr = nil
	runConversationUpload(job, &bytes.Buffer{}, deps)
	runConversationUpload(job, &bytes.Buffer{}, deps)
	if len(sent) != 2 {
		t.Fatalf("requests = %+v, want a failed one and a retry", sent)
	}
	want := remote.Injection{
		RecallID: id, Time: time.Date(2026, 12, 31, 1, 0, 5, 250_000_000, time.UTC), HookEvent: "UserPromptSubmit",
		DurationMs: 5000, Error: "boom", Text: text, PromptID: "u1",
	}
	if got := sent[1]; got.Harness != conversation.Claude || got.SessionID != "s1" || !slices.Equal(got.Injections, []remote.Injection{want}) {
		t.Errorf("request = %+v, want %+v", got, want)
	}
}
