package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/remote"
)

func TestSessionStartInjectsServerContext(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeTestFile(t, cfgPath, `{"default":{"scopes":["user-a","user-b"],"serverUrl":"https://mem4j.example"},"C:/Git/repo-a":{"scopes":["-user-b"],"entities":["repo-a","gone"]}}`)
	stateDir := filepath.Join(dir, "state")

	start := func(action, sessionID, instruction string) (string, hookLogEntry) {
		t.Helper()
		deps := sessionStartDeps{
			fetchSession: func(ctx context.Context, serverURL string, scopes []string) (remote.SessionContext, error) {
				if _, ok := ctx.Deadline(); !ok || serverURL != "https://mem4j.example" || !slices.Equal(scopes, []string{"user-a"}) {
					t.Errorf("request: deadline=%v server=%q scopes=%v", ok, serverURL, scopes)
				}
				return remote.SessionContext{
					Instructions: []graph.Instruction{{Key: "i1", Title: "t", Body: instruction, Scopes: []string{"user-a"}}},
					AllScopes:    []graph.Scope{{Name: "user-a", Description: "d"}, {Name: "user-b", Description: "excluded one"}},
					Entities:     []graph.Entity{{Name: "repo-b"}, {Name: "repo-a"}},
				}, nil
			},
		}
		stdin := `{"session_id":"` + sessionID + `","cwd":"C:/Git/repo-a","source":"compact"}`
		var stdout, stderr bytes.Buffer
		runSessionStartHookWithDeps(action, hookOptions{configPath: cfgPath, stateDir: stateDir, logPath: filepath.Join(dir, "hook.log")},
			strings.NewReader(stdin), &stdout, &stderr, deps)
		var out hookContextOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.HookSpecificOutput == nil {
			t.Fatalf("stdout = %q, stderr = %q, err = %v", stdout.String(), stderr.String(), err)
		}
		return out.HookSpecificOutput.AdditionalContext, readLastJSONLog(t, filepath.Join(dir, "logs", sessionID+".jsonl"))
	}

	text, entry := start("codex-session-start", "s-short", "instruction body")
	if !strings.Contains(text, "instruction body") || !strings.Contains(text, `name="user-a"`) || strings.Contains(text, "excluded one") {
		t.Errorf("text = %s", text)
	}
	if !slices.Equal(entry.MissingEntities, []string{"gone"}) {
		t.Errorf("missing entities = %v", entry.MissingEntities)
	}
	if entry.RecallID == "" || recallIDIn(text) != entry.RecallID || entry.InjectedChars != len([]rune(text)) || entry.InstructionsOmitted {
		t.Errorf("text = %s, log = %+v", text, entry)
	}
	st, err := loadSessionState(filepath.Join(stateDir, "s-short.json"))
	if err != nil || !slices.Equal(st.KnownEntities, []string{"repo-a", "repo-b"}) {
		t.Errorf("known entities = %v, err = %v", st.KnownEntities, err)
	}

	long := strings.Repeat("가", claudeSessionSoftLimit+1)
	if text, _ := start("codex-session-start", "s-codex", long); !strings.Contains(text, long) {
		t.Error("Codex must get every instruction")
	}
	if text, entry := start("claude-session-start", "s-claude", long); strings.Contains(text, long) || !strings.Contains(text, "mem4j instruction recall -state") || !entry.InstructionsOmitted {
		t.Errorf("Claude Code must get a recall hint instead of long instructions: %d bytes", len(text))
	}
}

func TestSessionStartPrunesOldSessionLogs(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeTestFile(t, cfgPath, `{"default":{"scopes":["user-a"],"serverUrl":"https://mem4j.example"}}`)
	logDir := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const day = 24 * time.Hour
	for name, age := range map[string]time.Duration{"old.jsonl": 31 * day, "recent.jsonl": 29 * day, "resumed.jsonl": 31 * day} {
		path := filepath.Join(logDir, name)
		writeTestFile(t, path, `{"event":"earlier"}`+"\n")
		modified := time.Now().Add(-age)
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}

	deps := sessionStartDeps{
		fetchSession: func(context.Context, string, []string) (remote.SessionContext, error) {
			return remote.SessionContext{}, nil
		},
	}
	var stdout, stderr bytes.Buffer
	runSessionStartHookWithDeps("codex-session-start", hookOptions{configPath: cfgPath, stateDir: filepath.Join(dir, "state"), logPath: filepath.Join(dir, "hook.log")},
		strings.NewReader(`{"session_id":"resumed","cwd":"C:/Git/repo-a","source":"compact"}`), &stdout, &stderr, deps)

	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"recent.jsonl", "resumed.jsonl"}) {
		t.Errorf("session logs = %v", names)
	}
	raw, err := os.ReadFile(filepath.Join(logDir, "resumed.jsonl"))
	if err != nil || !strings.Contains(string(raw), `"earlier"`) {
		t.Errorf("resumed session lost its earlier entries: %s, err = %v", raw, err)
	}
}
