package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		{"codex-user-prompt", nil, `{"session_id":"x1","prompt":"hello world test"}`, "", "x1"},
		{"agy-pre-invocation", nil, `{"conversationId":"c1","artifactDirectoryPath":` + mustJSON(t, scratchDir) + `,"lastUserInput":"hello world test"}`, "{}\n", "c1"},
		{"claude-post-tool-use", nil, `{"session_id":"s1","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"tool_name":"Bash","tool_input":{"command":"go test"}}`, "", ""},
		{"claude-stop", []string{"-turns-dir", turnsDir}, `{"session_id":"s1","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"last_assistant_message":"done"}`, "", ""},
		{"claude-session-end", nil, `{"session_id":"s1","scratchpad_dir":` + mustJSON(t, scratchDir) + `}`, "", ""},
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
		{"claude-session-end", nil, `{"session_id":"s-d6","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":"C:/Git/enabled"}`, "", ""},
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
}
