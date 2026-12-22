package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResolveMainModelFromTranscriptAndFallback(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "session.jsonl")
	lines := strings.Join([]string{
		`{"type":"user","message":{"role":"user","content":"hi"}}`,
		`{"type":"assistant","isSidechain":false,"message":{"model":"claude-sonnet-4-6"}}`,
		`{"type":"assistant","isSidechain":true,"message":{"model":"claude-haiku-4-5"}}`,
		`{"type":"assistant","isSidechain":false,"message":{"model":"claude-opus-5-5"}}`,
		`not-valid-json`,
	}, "\n") + "\n"
	if err := os.WriteFile(transcript, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveMainModel(transcript, "claude-sonnet-4"); got != "claude-opus-5-5" {
		t.Fatalf("resolveMainModel(transcript) = %q, want claude-opus-5-5", got)
	}
	if got := resolveMainModel(filepath.Join(dir, "missing.jsonl"), "claude-opus-4-6"); got != "claude-opus-4-6" {
		t.Fatalf("resolveMainModel(fallback) = %q, want claude-opus-4-6", got)
	}
	if got := resolveMainModel("", ""); got != "" {
		t.Fatalf("resolveMainModel(empty) = %q, want empty", got)
	}
}

func setupAsyncState(t *testing.T, sessionID string, st sessionState) (scratchDir, statePath, resultPath, logPath string) {
	t.Helper()
	dir := t.TempDir()
	scratchDir = filepath.Join(dir, "scratch")
	logPath = filepath.Join(dir, "hook.log")
	var err error
	statePath, err = resolveSessionStatePath(false, scratchDir, sessionID, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveSessionState(statePath, st); err != nil {
		t.Fatal(err)
	}
	return scratchDir, statePath, asyncRecallPathForState(statePath), logPath
}

func TestPostToolUseDeliversAsyncRecallAndFiltersInjected(t *testing.T) {
	scratchDir, statePath, resultPath, logPath := setupAsyncState(t, "sess-async", sessionState{
		Scopes:       []string{"박광석", "코드 작성"},
		InjectedKeys: []string{"statement:s1"},
		Turn:         turnState{Index: 3, Prompt: "이거 왜 안됨?", InjectedKeys: []string{"statement:s1"}},
	})
	if err := appendAsyncRecallResult(resultPath, asyncRecallResult{
		Turn:  3,
		Query: "mem4j state lock Windows retry",
		Reminders: []Reminder{
			{Key: "r1", Title: "잠금 규칙", Body: "잠금 본문", Scopes: []string{"박광석"}, Score: 0.91},
		},
		Statements: []Statement{
			{Key: "s1", Title: "이미 주입됨", Body: "중복 본문", Entities: []string{"mem4j"}, Score: 0.89},
			{Key: "s2", Title: "Windows 잠금 경합", Body: "새 사실 본문", Entities: []string{"mem4j"}, Score: 0.86},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	in := `{"session_id":"sess-async","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"tool_name":"Bash","tool_input":{"command":"ls -la"}}`
	if err := run([]string{"hook", "claude-post-tool-use", "-log", logPath}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatalf("claude-post-tool-use failed: %v (stderr=%q)", err, stderr.String())
	}

	var parsed hookContextOutput
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid PostToolUse output %q: %v", stdout.String(), err)
	}
	ctx := parsed.HookSpecificOutput.AdditionalContext
	if parsed.HookSpecificOutput.HookEventName != "PostToolUse" ||
		!strings.Contains(ctx, "mem4j state lock Windows retry") ||
		!strings.Contains(ctx, "잠금 본문") || !strings.Contains(ctx, "새 사실 본문") ||
		strings.Contains(ctx, "중복 본문") {
		t.Fatalf("unexpected PostToolUse output: %+v", parsed)
	}
	if _, err := os.Stat(resultPath); !os.IsNotExist(err) {
		t.Fatalf("expected result file deleted after delivery, err=%v", err)
	}
	st, err := loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, wantKey := range []string{"statement:s1", "reminder:r1", "statement:s2"} {
		if !slices.Contains(st.InjectedKeys, wantKey) || !slices.Contains(st.Turn.InjectedKeys, wantKey) {
			t.Fatalf("missing key %q in state (session=%v turn=%v)", wantKey, st.InjectedKeys, st.Turn.InjectedKeys)
		}
	}
}

func TestPostToolUseQueueFreshnessDedupAndLegacyRemoval(t *testing.T) {
	scratchDir, statePath, resultPath, logPath := setupAsyncState(t, "sess-queue", sessionState{
		Scopes: []string{"박광석"},
		Turn:   turnState{Index: 5, Prompt: "current prompt"},
	})
	legacyPath := filepath.Join(filepath.Dir(statePath), legacyAsyncRecallFileName)
	if err := os.WriteFile(legacyPath, []byte(`{"turn":5,"query":"legacy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, item := range []asyncRecallResult{
		{
			Turn:       3, // two turns old -> stale
			Query:      "stale query",
			Statements: []Statement{{Key: "s-stale", Title: "old", Body: "old body", Score: 0.9}},
		},
		{
			Turn:       4, // previous turn -> deliverable
			Query:      "prev query",
			Statements: []Statement{{Key: "s-shared", Title: "shared", Body: "shared body", Score: 0.88}},
		},
		{
			Turn:  5, // current turn -> deliverable, s-shared deduped against earlier entry
			Query: "curr query",
			Statements: []Statement{
				{Key: "s-shared", Title: "shared dup", Body: "shared dup body", Score: 0.87},
				{Key: "s-new", Title: "new", Body: "new body", Score: 0.85},
			},
		},
	} {
		if err := appendAsyncRecallResult(resultPath, item); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer
	in := `{"session_id":"sess-queue","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"tool_name":"Bash","tool_input":{"command":"ls"}}`
	if err := run([]string{"hook", "claude-post-tool-use", "-log", logPath}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatalf("claude-post-tool-use failed: %v (stderr=%q)", err, stderr.String())
	}

	var parsed hookContextOutput
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid PostToolUse output %q: %v", stdout.String(), err)
	}
	ctx := parsed.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctx, "prev query") || !strings.Contains(ctx, "shared body") ||
		!strings.Contains(ctx, "curr query") || !strings.Contains(ctx, "new body") ||
		strings.Contains(ctx, "old body") || strings.Contains(ctx, "shared dup body") {
		t.Fatalf("unexpected PostToolUse context: %q", ctx)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("expected legacy single file removed, err=%v", err)
	}

	sessionLogPath, _, _ := resolveHookLogPath(logPath, "sess-queue")
	rawLog, err := os.ReadFile(sessionLogPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	var entry hookLogEntry
	if err := json.Unmarshal(bytes.TrimSpace(rawLog), &entry); err != nil {
		t.Fatalf("parse log: %v", err)
	}
	if len(entry.StaleAsyncRecalls) != 1 || entry.StaleAsyncRecalls[0].Turn != 3 ||
		entry.StaleAsyncRecalls[0].Query != "stale query" || !slices.Equal(entry.StaleAsyncRecalls[0].Keys, []string{"statement:s-stale"}) {
		t.Fatalf("staleAsyncRecalls = %+v, want turn=3 query=stale query keys=[statement:s-stale]", entry.StaleAsyncRecalls)
	}
	if !slices.Contains(entry.DroppedKeys, "statement:s-shared") {
		t.Fatalf("droppedKeys = %v, want statement:s-shared", entry.DroppedKeys)
	}
}

func TestPostToolUseLogsStaleReasonWhenOnlyStaleEntries(t *testing.T) {
	scratchDir, _, resultPath, logPath := setupAsyncState(t, "sess-stale-only", sessionState{
		Turn: turnState{Index: 5, Prompt: "current prompt"},
	})
	if err := appendAsyncRecallResult(resultPath, asyncRecallResult{
		Turn:       3,
		Query:      "too old",
		Statements: []Statement{{Key: "s1", Title: "old", Body: "old body", Score: 0.9}},
	}); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	in := `{"session_id":"sess-stale-only","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"tool_name":"Bash","tool_input":{"command":"ls"}}`
	if err := run([]string{"hook", "claude-post-tool-use", "-log", logPath}, strings.NewReader(in), &stdout, &stderr); err != nil || stdout.Len() != 0 {
		t.Fatalf("stale-only delivery: err=%v stdout=%q", err, stdout.String())
	}
	sessionLogPath, _, _ := resolveHookLogPath(logPath, "sess-stale-only")
	rawLog, err := os.ReadFile(sessionLogPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	var entry hookLogEntry
	if err := json.Unmarshal(bytes.TrimSpace(rawLog), &entry); err != nil {
		t.Fatalf("parse log: %v", err)
	}
	if entry.Reason != "stale_async_recall" || len(entry.StaleAsyncRecalls) != 1 || entry.StaleAsyncRecalls[0].Turn != 3 {
		t.Fatalf("entry = %+v, want reason=stale_async_recall and 1 stale entry", entry)
	}
}

func TestUserPromptDeliversPreviousTurnAsyncRecallOnShortPromptAndNormalDrain(t *testing.T) {
	scratchDir, statePath, resultPath, logPath := setupAsyncState(t, "sess-prompt-async", sessionState{
		Scopes: []string{"박광석"},
		Turn:   turnState{Index: 5, Prompt: "turn 5"},
	})
	if err := appendNotification(notificationPathForState(statePath), "정제 알림", time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	for _, item := range []asyncRecallResult{
		{
			Turn:       4, // after advancing to turn 6, turn 4 is two turns old -> stale
			Query:      "stale turn 4",
			Statements: []Statement{{Key: "s-old", Title: "old", Body: "old body", Score: 0.9}},
		},
		{
			Turn:       5, // previous turn relative to turn 6 -> deliverable
			Query:      "turn 5 augment",
			Statements: []Statement{{Key: "s-prev", Title: "prev", Body: "prev turn body", Score: 0.88}},
		},
	} {
		if err := appendAsyncRecallResult(resultPath, item); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer
	promptIn := `{"session_id":"sess-prompt-async","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"prompt":"응"}`
	cfgPath := filepath.Join(filepath.Dir(statePath), "missing-config.json")
	if err := run([]string{"hook", "claude-user-prompt", "-config", cfgPath, "-log", logPath}, strings.NewReader(promptIn), &stdout, &stderr); err != nil {
		t.Fatalf("claude-user-prompt failed: %v (stderr=%q)", err, stderr.String())
	}

	var parsed hookContextOutput
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid UserPromptSubmit output %q: %v", stdout.String(), err)
	}
	ctx := parsed.HookSpecificOutput.AdditionalContext
	if parsed.HookSpecificOutput.HookEventName != "UserPromptSubmit" ||
		!strings.Contains(ctx, "정제 알림") || !strings.Contains(ctx, "turn 5 augment") ||
		!strings.Contains(ctx, "prev turn body") || strings.Contains(ctx, "old body") {
		t.Fatalf("unexpected short-prompt output: %q", ctx)
	}

	sessionLogPath, _, _ := resolveHookLogPath(logPath, "sess-prompt-async")
	rawLog, err := os.ReadFile(sessionLogPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	var entry hookLogEntry
	if err := json.Unmarshal(bytes.TrimSpace(rawLog), &entry); err != nil {
		t.Fatalf("parse log: %v", err)
	}
	if entry.Status != "ok" || !slices.Equal(entry.AsyncInjectedKeys, []string{"statement:s-prev"}) ||
		!slices.Equal(entry.AsyncQueries, []string{"turn 5 augment"}) ||
		len(entry.StaleAsyncRecalls) != 1 || entry.StaleAsyncRecalls[0].Turn != 4 {
		t.Fatalf("unexpected prompt log entry: %+v", entry)
	}

	// Normal-path drain after the prompt's own recall recorded statement:s-own.
	if err := updateSessionState(statePath, func(cur *sessionState) {
		cur.Turn.Index = 7
		cur.InjectedKeys = appendUniqueStrings(cur.InjectedKeys, []string{"statement:s-own"})
	}); err != nil {
		t.Fatal(err)
	}
	if err := appendAsyncRecallResult(resultPath, asyncRecallResult{
		Turn:  6,
		Query: "turn 6 augment",
		Statements: []Statement{
			{Key: "s-own", Title: "already recalled", Body: "dup own body", Score: 0.9},
			{Key: "s-extra", Title: "extra", Body: "extra async body", Score: 0.85},
		},
	}); err != nil {
		t.Fatal(err)
	}
	var normalEntry hookLogEntry
	var normalStderr bytes.Buffer
	asyncBlock := drainPromptAsyncRecall(statePath, &normalEntry, &normalStderr)
	if !strings.Contains(asyncBlock, "turn 6 augment") || !strings.Contains(asyncBlock, "extra async body") ||
		strings.Contains(asyncBlock, "dup own body") {
		t.Fatalf("unexpected normal-path async block: %q", asyncBlock)
	}
	if !slices.Equal(normalEntry.AsyncInjectedKeys, []string{"statement:s-extra"}) ||
		!slices.Equal(normalEntry.AsyncQueries, []string{"turn 6 augment"}) {
		t.Fatalf("unexpected normal-path log fields: %+v", normalEntry)
	}
}

func TestPostToolUseEmitsAsyncRecallWhenStateLockHeld(t *testing.T) {
	origWait := stateLockMaxWait
	stateLockMaxWait = 40 * time.Millisecond
	t.Cleanup(func() { stateLockMaxWait = origWait })

	scratchDir, statePath, resultPath, logPath := setupAsyncState(t, "sess-lock", sessionState{
		InjectedKeys: []string{"statement:s1"},
		Turn:         turnState{Index: 2, Prompt: "test"},
	})
	if err := os.WriteFile(statePath+".lock", []byte("99999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := appendAsyncRecallResult(resultPath, asyncRecallResult{
		Turn:  2,
		Query: "lock fallback query",
		Statements: []Statement{
			{Key: "s1", Title: "dup", Body: "dup body", Score: 0.9},
			{Key: "s2", Title: "kept", Body: "kept body", Score: 0.85},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	in := `{"session_id":"sess-lock","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"tool_name":"Bash","tool_input":{"command":"ls"}}`
	if err := run([]string{"hook", "claude-post-tool-use", "-log", logPath}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatalf("claude-post-tool-use failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "kept body") || strings.Contains(stdout.String(), "dup body") {
		t.Fatalf("expected unlocked fallback emission, got %q", stdout.String())
	}
}

func TestClaudeSessionStartClearsSessionEnded(t *testing.T) {
	dir := t.TempDir()
	scratchDir := filepath.Join(dir, "scratch")
	cfgPath := filepath.Join(dir, "config.json")
	logPath := filepath.Join(dir, "hook.log")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	statePath, _ := resolveSessionStatePath(false, scratchDir, "sess-resume", "")
	if err := saveSessionState(statePath, sessionState{SessionEnded: true}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	in := `{"session_id":"sess-resume","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"source":"resume","model":"claude-opus-5-5"}`
	if err := run([]string{"hook", "claude-session-start", "-config", cfgPath, "-log", logPath}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatalf("claude-session-start failed: %v (stderr=%q)", err, stderr.String())
	}
	st, err := loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if st.SessionEnded {
		t.Fatal("expected claude-session-start to clear SessionEnded")
	}
}
