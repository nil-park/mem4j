package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/claudecli"
)

func TestMemoryDisabledSkipsEveryHookSubcommand(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석"],"memory":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, "scratch")
	turnsDir := filepath.Join(dir, "turns")

	cases := []struct {
		action        string
		extraFlags    []string
		stdin         string
		wantOut       string
		wantSessionID string
	}{
		{"claude-session-start", nil, `{"session_id":"s1","scratchpad_dir":` + mustJSON(t, scratchDir) + `}`, "", "s1"},
		{"agy-session-start", nil, `{"conversationId":"c1","artifactDirectoryPath":` + mustJSON(t, scratchDir) + `}`, "{}\n", "c1"},
		{"codex-session-start", nil, `{"session_id":"x1","hook_event_name":"SessionStart","source":"startup"}`, "", "x1"},
		{"claude-user-prompt", nil, `{"session_id":"s1","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"prompt":"hello world test"}`, "", "s1"},
		{"agy-pre-invocation", nil, `{"conversationId":"c1","artifactDirectoryPath":` + mustJSON(t, scratchDir) + `,"lastUserInput":"hello world test"}`, "{}\n", "c1"},
		{"claude-post-tool-use", nil, `{"session_id":"s1","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"tool_name":"Bash","tool_input":{"command":"go test"}}`, "", ""},
		{"claude-stop", []string{"-turns-dir", turnsDir}, `{"session_id":"s1","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"last_assistant_message":"done"}`, "", ""},
		{"claude-pre-compact", []string{"-turns-dir", turnsDir}, `{"session_id":"s1","scratchpad_dir":` + mustJSON(t, scratchDir) + `}`, "", ""},
		{"claude-session-end", []string{"-turns-dir", turnsDir}, `{"session_id":"s1","scratchpad_dir":` + mustJSON(t, scratchDir) + `}`, "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			subDir := t.TempDir()
			logPath := filepath.Join(subDir, "hook.log")
			args := append([]string{"hook", tc.action, "-config", cfgPath, "-log", logPath}, tc.extraFlags...)
			var stdout, stderr bytes.Buffer
			if err := run(args, strings.NewReader(tc.stdin), &stdout, &stderr); err != nil {
				t.Fatalf("%s failed: %v (stderr=%q)", tc.action, err, stderr.String())
			}
			if stdout.String() != tc.wantOut {
				t.Fatalf("%s stdout = %q, want %q", tc.action, stdout.String(), tc.wantOut)
			}
			wantPath := logPath
			if tc.wantSessionID != "" {
				wantPath = filepath.Join(subDir, "logs", tc.wantSessionID+".jsonl")
			}
			raw, err := os.ReadFile(wantPath)
			if err != nil {
				t.Fatalf("%s log missing at %s: %v", tc.action, wantPath, err)
			}
			var entry hookLogEntry
			if err := json.Unmarshal(bytes.TrimSpace(raw), &entry); err != nil {
				t.Fatalf("%s log JSON: %v", tc.action, err)
			}
			if entry.Status != "skipped" || entry.Reason != "memory_disabled" {
				t.Fatalf("%s log = %+v, want skipped/memory_disabled", tc.action, entry)
			}
		})
	}
}

func TestClaudeSessionEndMarksSessionEnded(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, "scratch")
	turnsDir := filepath.Join(dir, "turns")
	statePath, err := resolveSessionStatePath(false, scratchDir, "s-end", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveSessionState(statePath, sessionState{
		Model: "claude-sonnet-4-6",
		Turn:  turnState{Index: 1, Prompt: "test prompt"},
	}); err != nil {
		t.Fatal(err)
	}

	logPath := filepath.Join(dir, "hook.log")
	stdin := `{"session_id":"s-end","scratchpad_dir":` + mustJSON(t, scratchDir) + `}`
	var stdout, stderr bytes.Buffer
	args := []string{"hook", "claude-session-end", "-config", cfgPath, "-log", logPath, "-turns-dir", turnsDir}
	if err := run(args, strings.NewReader(stdin), &stdout, &stderr); err != nil {
		t.Fatalf("claude-session-end failed: %v (stderr=%q)", err, stderr.String())
	}

	raw, err := os.ReadFile(filepath.Join(dir, "logs", "s-end.jsonl"))
	if err != nil {
		t.Fatalf("session log missing: %v", err)
	}
	var entry hookLogEntry
	if err := json.Unmarshal(bytes.TrimSpace(raw), &entry); err != nil {
		t.Fatalf("session log JSON: %v", err)
	}
	if entry.WorkerStarted || entry.Turn != 1 {
		t.Fatalf("claude-session-end entry = %+v, want workerStarted=false turn=1", entry)
	}

	st, err := loadSessionState(statePath)
	if err != nil || !st.SessionEnded {
		t.Fatalf("expected claude-session-end to mark sessionEnded, st=%+v err=%v", st, err)
	}
}

func TestShouldStartGatherWorker(t *testing.T) {
	memOff := false
	memOn := true
	baseJob := gatherJob{Trigger: "session-end", SessionID: "s1", StatePath: "/tmp/state.json", ModelAlias: "opus"}

	cases := []struct {
		name string
		cfg  hookConfig
		job  gatherJob
		want bool
	}{
		{"default memory with opus", hookConfig{}, baseJob, true},
		{"memory on with fable", hookConfig{Memory: &memOn}, gatherJob{Trigger: "session-end", SessionID: "s1", StatePath: "/tmp/state.json", ModelAlias: "fable"}, true},
		{"memory off with opus", hookConfig{Memory: &memOff}, baseJob, false},
		{"memory on with sonnet", hookConfig{Memory: &memOn}, gatherJob{Trigger: "session-end", SessionID: "s1", StatePath: "/tmp/state.json", ModelAlias: "sonnet"}, false},
		{"memory on with haiku", hookConfig{Memory: &memOn}, gatherJob{Trigger: "session-end", SessionID: "s1", StatePath: "/tmp/state.json", ModelAlias: "haiku"}, false},
		{"missing session ID", hookConfig{Memory: &memOn}, gatherJob{Trigger: "session-end", StatePath: "/tmp/state.json", ModelAlias: "opus"}, false},
		{"missing state path", hookConfig{Memory: &memOn}, gatherJob{Trigger: "session-end", SessionID: "s1", ModelAlias: "opus"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldStartGatherWorker(tc.cfg, tc.job); got != tc.want {
				t.Fatalf("shouldStartGatherWorker = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWorkersExitImmediatelyWhenMemoryDisabled(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"memory":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var entry hookLogEntry
	var stderr bytes.Buffer
	failGather := func(context.Context, string, string, []claudecli.GatherTurnInput) (claudecli.GatherReport, claudecli.CallMetrics, error) {
		t.Fatal("gather must not run when memory is disabled")
		return claudecli.GatherReport{}, claudecli.CallMetrics{}, nil
	}
	job := gatherJob{Trigger: "session-end", SessionID: "s1", StatePath: filepath.Join(dir, "state.json"), ModelAlias: "opus", ConfigPath: cfgPath}
	runGatherWorker(context.Background(), job, failGather, &entry, &stderr)
	if entry.Status != "skipped" || entry.Reason != "memory_disabled" {
		t.Fatalf("gather worker entry = %+v, want skipped/memory_disabled", entry)
	}

	var augEntry hookLogEntry
	if checkWorkerMemoryEnabled(cfgPath, &augEntry) || augEntry.Status != "skipped" || augEntry.Reason != "memory_disabled" {
		t.Fatalf("augment worker memory check = %+v, want skipped/memory_disabled", augEntry)
	}
}
