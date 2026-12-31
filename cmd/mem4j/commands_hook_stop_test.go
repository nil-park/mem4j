package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStopHookWritesTurnRecordAndPostToolUseBehavior(t *testing.T) {
	dir := t.TempDir()
	scratchDir := filepath.Join(dir, "scratch")
	turnsDir := filepath.Join(dir, "turns")
	logPath := filepath.Join(dir, "hook.log")

	statePath, err := resolveSessionStatePath(false, scratchDir, "sess-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveSessionState(statePath, sessionState{
		Turn: turnState{
			Index:        2,
			Prompt:       "fix hook_state",
			InjectedKeys: []string{"reminder:r1"},
			Identifiers:  []string{"hook_state.go"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	stopIn := `{"session_id":"sess-1","scratchpad_dir":` + mustJSON(t, scratchDir) +
		`,"last_assistant_message":"Updated ` + "`hook_state_lock.go`" + ` and ` + "`hook_state.go`" + `.","stop_hook_active":false}`
	if err := run(
		[]string{"hook", "claude-stop", "-log", logPath, "-turns-dir", turnsDir},
		strings.NewReader(stopIn),
		&stdout, &stderr,
	); err != nil || stdout.Len() != 0 {
		t.Fatalf("claude-stop: err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}

	raw, err := os.ReadFile(filepath.Join(turnsDir, "sess-1.jsonl"))
	if err != nil {
		t.Fatalf("read turn record: %v", err)
	}
	var rec turnRecord
	if err := json.Unmarshal(bytes.TrimSpace(raw), &rec); err != nil {
		t.Fatalf("unmarshal turn record: %v", err)
	}
	if rec.Turn != 2 || rec.Prompt != "fix hook_state" ||
		!slices.Equal(rec.InjectedKeys, []string{"reminder:r1"}) ||
		!slices.Equal(rec.Identifiers, []string{"hook_state.go", "hook_state_lock.go"}) {
		t.Fatalf("unexpected turn record: %+v", rec)
	}

	// PostToolUse with only a builtin command skips without modifying state.
	stdout.Reset()
	stderr.Reset()
	skipIn := `{"session_id":"sess-1","scratchpad_dir":` + mustJSON(t, scratchDir) +
		`,"tool_name":"Bash","tool_input":{"command":"ls -la"}}`
	if err := run(
		[]string{"hook", "claude-post-tool-use", "-log", logPath},
		strings.NewReader(skipIn),
		&stdout, &stderr,
	); err != nil || stdout.Len() != 0 {
		t.Fatalf("claude-post-tool-use skip: err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}

	// PostToolUse records tool-call identifiers into Turn.Identifiers with no output.
	stdout.Reset()
	stderr.Reset()
	readIn := `{"session_id":"sess-1","scratchpad_dir":` + mustJSON(t, scratchDir) +
		`,"cwd":"/repo","tool_name":"Read","tool_input":{"file_path":"/repo/mem4j/hook_notify.go"}}`
	if err := run(
		[]string{"hook", "claude-post-tool-use", "-log", logPath},
		strings.NewReader(readIn),
		&stdout, &stderr,
	); err != nil || stdout.Len() != 0 {
		t.Fatalf("claude-post-tool-use record: err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	st, err := loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(st.Turn.Identifiers, "hook_notify.go") || !slices.Contains(st.Turn.Identifiers, "mem4j/hook_notify.go") {
		t.Fatalf("expected identifiers recorded in turn state, got %v", st.Turn.Identifiers)
	}

	sessionLogPath, _, err := resolveHookLogPath(logPath, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	logBytes, err := os.ReadFile(sessionLogPath)
	if err != nil {
		t.Fatalf("read session hook log: %v", err)
	}
	var postEntries []hookLogEntry
	for _, line := range bytes.Split(bytes.TrimSpace(logBytes), []byte("\n")) {
		var entry hookLogEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatalf("unmarshal hook log line: %v", err)
		}
		if entry.Event == "claude-post-tool-use" {
			postEntries = append(postEntries, entry)
		}
	}
	if len(postEntries) != 2 ||
		postEntries[0].ToolName != "Bash" || postEntries[0].Status != "skipped" ||
		postEntries[1].ToolName != "Read" || postEntries[1].Status != "ok" {
		t.Fatalf("unexpected post-tool-use log entries: %+v", postEntries)
	}
}
