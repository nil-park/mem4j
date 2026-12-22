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

func TestAutoMemoryDisabledSkipsEveryHookSubcommand(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석"],"autoMemory":false}}`), 0o600); err != nil {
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
		{"default autoMemory with opus", hookConfig{}, baseJob, true},
		{"autoMemory on with fable", hookConfig{Default: dirConfig{AutoMemory: &memOn}}, gatherJob{Trigger: "session-end", SessionID: "s1", StatePath: "/tmp/state.json", ModelAlias: "fable"}, true},
		{"autoMemory off with opus", hookConfig{Default: dirConfig{AutoMemory: &memOff}}, baseJob, false},
		{"autoMemory on with sonnet", hookConfig{Default: dirConfig{AutoMemory: &memOn}}, gatherJob{Trigger: "session-end", SessionID: "s1", StatePath: "/tmp/state.json", ModelAlias: "sonnet"}, false},
		{"autoMemory on with haiku", hookConfig{Default: dirConfig{AutoMemory: &memOn}}, gatherJob{Trigger: "session-end", SessionID: "s1", StatePath: "/tmp/state.json", ModelAlias: "haiku"}, false},
		{"missing session ID", hookConfig{Default: dirConfig{AutoMemory: &memOn}}, gatherJob{Trigger: "session-end", StatePath: "/tmp/state.json", ModelAlias: "opus"}, false},
		{"missing state path", hookConfig{Default: dirConfig{AutoMemory: &memOn}}, gatherJob{Trigger: "session-end", SessionID: "s1", ModelAlias: "opus"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldStartGatherWorker(tc.cfg, tc.job); got != tc.want {
				t.Fatalf("shouldStartGatherWorker = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWorkersExitImmediatelyWhenAutoMemoryDisabled(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"autoMemory":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var entry hookLogEntry
	var stderr bytes.Buffer
	failGather := func(context.Context, string, string, []claudecli.GatherTurnInput) (claudecli.GatherReport, claudecli.CallMetrics, error) {
		t.Fatal("gather must not run when autoMemory is disabled")
		return claudecli.GatherReport{}, claudecli.CallMetrics{}, nil
	}
	job := gatherJob{Trigger: "session-end", SessionID: "s1", StatePath: filepath.Join(dir, "state.json"), ModelAlias: "opus", ConfigPath: cfgPath}
	runGatherWorker(context.Background(), job, failGather, &entry, &stderr)
	if entry.Status != "skipped" || entry.Reason != "memory_disabled" {
		t.Fatalf("gather worker entry = %+v, want skipped/memory_disabled", entry)
	}

	var augEntry hookLogEntry
	if checkWorkerAutoMemoryEnabled(cfgPath, nil, &augEntry) || augEntry.Status != "skipped" || augEntry.Reason != "memory_disabled" {
		t.Fatalf("augment worker autoMemory check = %+v, want skipped/memory_disabled", augEntry)
	}
}

func TestPerDirectoryAutoMemorySwitch(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfgOffDefault := `{"default":{"autoMemory":false,"scopes":["user-a"]},"C:/Git/enabled":{"autoMemory":true},"C:/Git/inherit":{}}`
	if err := os.WriteFile(cfgPath, []byte(cfgOffDefault), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := loadHookConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.autoMemoryEnabledFor(nil) {
		t.Fatal("unknown dir must follow default=false")
	}
	if !cfg.autoMemoryEnabledFor([]string{"C:/Git/enabled"}) {
		t.Fatal("enabled dir must override default=false")
	}
	if cfg.autoMemoryEnabledFor([]string{"C:/Git/enabled/sub"}) {
		t.Fatal("subdir must not inherit enabled override")
	}
	if cfg.autoMemoryEnabledFor([]string{"C:/Git/inherit"}) {
		t.Fatal("dir without autoMemory must follow default=false")
	}
	if cfg.autoMemoryEnabledFor([]string{"C:/Git/enabled", "C:/Git/other"}) {
		t.Fatal("multi-root with one disabled dir must return false")
	}

	cfgOnDefault := `{"default":{"scopes":["user-a"]},"C:/Git/disabled":{"autoMemory":false},"C:/Git/enabled":{"autoMemory":true}}`
	if err := os.WriteFile(cfgPath, []byte(cfgOnDefault), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, err := loadHookConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg2.autoMemoryEnabledFor(nil) || !cfg2.autoMemoryEnabledFor([]string{"C:/Git/other"}) {
		t.Fatal("unknown and unregistered dirs must default to true")
	}
	if cfg2.autoMemoryEnabledFor([]string{"C:/Git/disabled"}) || cfg2.autoMemoryEnabledFor([]string{"C:/Git/enabled", "C:/Git/disabled"}) {
		t.Fatal("disabled dir or mixed multi-root must return false")
	}

	t.Setenv("CLAUDE_PROJECT_DIR", "C:/Git/disabled")
	scratchDir := filepath.Join(dir, "scratch")
	turnsDir := filepath.Join(dir, "turns")
	cases := []struct {
		action        string
		extraFlags    []string
		stdin         string
		wantOut       string
		wantSessionID string
	}{
		{"claude-session-start", nil, `{"session_id":"s-d1","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":"C:/Git/enabled","source":"startup"}`, "", "s-d1"},
		{"claude-user-prompt", nil, `{"session_id":"s-d2","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":"C:/Git/enabled","prompt":"hello world test"}`, "", "s-d2"},
		{"claude-post-tool-use", nil, `{"session_id":"s-d3","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":"C:/Git/enabled","tool_name":"Bash","tool_input":{"command":"go test"}}`, "", ""},
		{"claude-stop", []string{"-turns-dir", turnsDir}, `{"session_id":"s-d4","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":"C:/Git/enabled","last_assistant_message":"done"}`, "", ""},
		{"claude-pre-compact", []string{"-turns-dir", turnsDir}, `{"session_id":"s-d5","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":"C:/Git/enabled"}`, "", ""},
		{"claude-session-end", []string{"-turns-dir", turnsDir}, `{"session_id":"s-d6","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":"C:/Git/enabled"}`, "", ""},
		{"agy-session-start", nil, `{"conversationId":"a-d1","artifactDirectoryPath":` + mustJSON(t, scratchDir) + `,"workspacePaths":["C:/Git/disabled"]}`, "{}\n", "a-d1"},
		{"agy-pre-invocation", nil, `{"conversationId":"a-d2","artifactDirectoryPath":` + mustJSON(t, scratchDir) + `,"workspacePaths":["C:/Git/disabled"],"lastUserInput":"hello world test"}`, "{}\n", "a-d2"},
		{"codex-session-start", nil, `{"session_id":"x-d1","cwd":"C:/Git/disabled","source":"startup"}`, "", "x-d1"},
	}
	for _, tc := range cases {
		t.Run("disabled/"+tc.action, func(t *testing.T) {
			subDir := t.TempDir()
			logPath := filepath.Join(subDir, "hook.log")
			args := append([]string{"hook", tc.action, "-config", cfgPath, "-log", logPath}, tc.extraFlags...)
			var stdout, stderr bytes.Buffer
			if err := run(args, strings.NewReader(tc.stdin), &stdout, &stderr); err != nil {
				t.Fatalf("%s failed: %v", tc.action, err)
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
				t.Fatalf("%s log missing: %v", tc.action, err)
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

	// Workers honor WorkDirs stored in job files, including runAugmentWorkerHook and buildGatherJob.
	builtGather := buildGatherJob("session-end", claudeLifecycleInput{SessionID: "s-g", TranscriptPath: "t.jsonl"}, []string{"C:/Git/disabled"}, "st.json", 4, "opus", cfgPath, "l", "sd", "td")
	if builtGather.WorkDirs == nil || len(builtGather.WorkDirs) != 1 || builtGather.WorkDirs[0] != "C:/Git/disabled" {
		t.Fatalf("buildGatherJob lost WorkDirs: %+v", builtGather)
	}
	augJobPath := filepath.Join(dir, "aug-disabled.json")
	augLogPath := filepath.Join(dir, "aug-hook.log")
	if err := saveAugmentJob(augJobPath, augmentJob{
		SessionID:      "s-aw-off",
		StatePath:      filepath.Join(dir, "state.json"),
		TranscriptPath: filepath.Join(dir, "missing-transcript.jsonl"),
		WorkDirs:       []string{"C:/Git/disabled"},
		Prompt:         "question",
		TurnIndex:      2,
		ConfigPath:     cfgPath,
		LogPath:        augLogPath,
	}); err != nil {
		t.Fatal(err)
	}
	var augStderr bytes.Buffer
	runAugmentWorkerHook(augJobPath, &augStderr)
	augOffEntry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-aw-off.jsonl"))
	if augOffEntry.Status != "skipped" || augOffEntry.Reason != "memory_disabled" {
		t.Fatalf("runAugmentWorkerHook disabled dir = %+v", augOffEntry)
	}

	if err := os.WriteFile(cfgPath, []byte(cfgOffDefault), 0o600); err != nil {
		t.Fatal(err)
	}
	augOnJobPath := filepath.Join(dir, "aug-enabled.json")
	if err := saveAugmentJob(augOnJobPath, augmentJob{
		SessionID:      "s-aw-on",
		StatePath:      filepath.Join(dir, "state.json"),
		TranscriptPath: filepath.Join(dir, "missing-transcript.jsonl"),
		WorkDirs:       []string{"C:/Git/enabled"},
		Prompt:         "question",
		TurnIndex:      2,
		ConfigPath:     cfgPath,
		LogPath:        augLogPath,
	}); err != nil {
		t.Fatal(err)
	}
	runAugmentWorkerHook(augOnJobPath, &augStderr)
	augOnEntry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-aw-on.jsonl"))
	if augOnEntry.Reason == "memory_disabled" {
		t.Fatalf("runAugmentWorkerHook enabled override unexpectedly disabled: %+v", augOnEntry)
	}

	if err := os.WriteFile(cfgPath, []byte(cfgOnDefault), 0o600); err != nil {
		t.Fatal(err)
	}
	var gatherEntry hookLogEntry
	failGather := func(context.Context, string, string, []claudecli.GatherTurnInput) (claudecli.GatherReport, claudecli.CallMetrics, error) {
		t.Fatal("gather must not run when directory autoMemory is disabled")
		return claudecli.GatherReport{}, claudecli.CallMetrics{}, nil
	}
	job := gatherJob{Trigger: "session-end", SessionID: "s-g", StatePath: filepath.Join(dir, "state.json"), WorkDirs: []string{"C:/Git/disabled"}, ModelAlias: "opus", ConfigPath: cfgPath}
	var stderr bytes.Buffer
	runGatherWorker(context.Background(), job, failGather, &gatherEntry, &stderr)
	if gatherEntry.Status != "skipped" || gatherEntry.Reason != "memory_disabled" {
		t.Fatalf("gather worker disabled dir = %+v", gatherEntry)
	}
}
