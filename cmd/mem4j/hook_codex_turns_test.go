package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/remote"
)

func codexAgentMessage(t *testing.T, ts, text string) string {
	t.Helper()
	return codexLine(t, "event_msg", ts, map[string]any{"type": "item_completed", "item": map[string]any{
		"type": "AgentMessage", "content": []any{map[string]any{"type": "Text", "text": text}},
	}})
}

func TestExtractCodexPromptTurnsBlankPath(t *testing.T) {
	for _, path := range []string{"", " \t"} {
		turns, ordinal, reason, err := extractCodexPromptTurns(path, "look up memory")
		if len(turns) != 0 || ordinal != 0 || reason != "" || err != nil {
			t.Fatalf("path=%q turns=%+v ordinal=%d reason=%q err=%v", path, turns, ordinal, reason, err)
		}
	}
}

func TestExtractCodexPromptTurns(t *testing.T) {
	const ts = "2026-12-23T00:00:00Z"
	longUser := strings.Repeat("u", maxTurnUserRunes) + "extra"
	longAnswer := "extra" + strings.Repeat("a", maxTurnAssistantRunes)
	lines := []string{
		codexTaskStarted(t, ts, "user"), codexUserMessage(t, ts, "old"), codexAgentMessage(t, ts, "old answer"),
		codexTaskStarted(t, ts, "user"), codexUserMessage(t, ts, longUser), codexAgentMessage(t, ts, longAnswer),
		codexTaskStarted(t, ts, "queue"), codexUserMessage(t, ts, "peer"), codexAgentMessage(t, ts, "must not attach"),
		codexTaskStarted(t, ts, "guardian_review"), codexAgentMessage(t, ts, "review response"),
		codexTaskStarted(t, ts, ""), codexUserMessage(t, ts, "legacy prompt"), codexAgentMessage(t, ts, "answer one"), codexAgentMessage(t, ts, "answer two"),
		codexUserMessage(t, ts, "steering"), codexAgentMessage(t, ts, "answer three"),
		codexTaskStarted(t, ts, "user"),
	}
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	want := []query.Turn{
		{User: strings.Repeat("u", maxTurnUserRunes), Assistant: strings.Repeat("a", maxTurnAssistantRunes)},
		{User: "legacy prompt", Assistant: "answer one\nanswer two"},
		{User: "steering", Assistant: "answer three"},
	}
	for _, currentRecorded := range []bool{false, true} {
		fixture := slices.Clone(lines)
		if currentRecorded {
			fixture = append(fixture, codexUserMessage(t, ts, "steering"))
		}
		writeViewFixture(t, path, strings.Join(fixture, "\n")+"\n")
		turns, ordinal, reason, err := extractCodexPromptTurns(path, "steering")
		if err != nil || reason != "" || ordinal != 5 || !slices.Equal(turns, want) {
			t.Fatalf("recorded=%t turns=%+v ordinal=%d reason=%q err=%v", currentRecorded, turns, ordinal, reason, err)
		}
	}
}

func TestCodexPromptHookSkipsNonUserTurns(t *testing.T) {
	const ts = "2026-12-23T00:00:00Z"
	for _, tc := range []struct{ trigger, parent, reason string }{
		{"queue", "", nonUserPromptReasonPeer},
		{"guardian_review", "", nonUserPromptReasonSubagent},
		{"", "parent", nonUserPromptReasonSubagent},
		{"other", "", nonUserPromptReasonSystem},
	} {
		t.Run(tc.reason+tc.trigger, func(t *testing.T) {
			dir := t.TempDir()
			cfgPath, logPath := filepath.Join(dir, "config.json"), filepath.Join(dir, "hook.log")
			writeViewFixture(t, cfgPath, `{"default":{"scopes":["user-a"]}}`)
			stateDir := filepath.Join(dir, "state")
			statePath, _ := resolveSessionStatePath(false, "", "session-a", stateDir)
			if err := saveSessionState(statePath, sessionState{Turn: turnState{Index: 3, Prompt: "previous prompt"}}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "rollout.jsonl")
			writeViewFixture(t, path, codexLine(t, "session_meta", ts, map[string]any{"parent_thread_id": tc.parent})+"\n"+codexTaskStarted(t, ts, tc.trigger)+"\n")
			stdin := `{"session_id":"session-a","prompt":"look up memory","transcript_path":` + mustJSON(t, path) + `}`
			var stdout, stderr bytes.Buffer
			if err := run([]string{"hook", "codex-user-prompt", "-config", cfgPath, "-state-dir", stateDir, "-log", logPath}, strings.NewReader(stdin), &stdout, &stderr); err != nil {
				t.Fatal(err)
			}
			st, err := loadSessionState(statePath)
			if err != nil || st.Turn.Index != 3 || st.Turn.Prompt != "previous prompt" || stdout.Len() != 0 {
				t.Fatalf("state=%+v stdout=%s err=%v", st, stdout.String(), err)
			}
			entry := readLastJSONLog(t, filepath.Join(dir, "logs", "session-a.jsonl"))
			if entry.Status != "skipped" || entry.Reason != tc.reason || entry.Turn != 3 || entry.PromptOrdinal != 0 {
				t.Fatalf("log = %+v", entry)
			}
		})
	}
}

func TestCodexPromptHookRecallStateAndOutput(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["user-a"]},"C:/Git/repo":{"entities":["repo-a"]}}`)
	t.Setenv("CLAUDE_PROJECT_DIR", "C:/Git/other")
	statePath := filepath.Join(dir, "state", "session-a.json")
	if err := saveSessionState(statePath, sessionState{KnownEntities: []string{"repo-a"}, InjectedKeys: []string{"reminder:old"}}); err != nil {
		t.Fatal(err)
	}
	for _, missingTranscript := range []bool{false, true} {
		path := filepath.Join(dir, "rollout.jsonl")
		if missingTranscript {
			path = filepath.Join(dir, "missing.jsonl")
		} else {
			writeViewFixture(t, path, codexTaskStarted(t, "2026-12-23T00:00:00Z", "user")+"\n")
		}
		stdin := `{"session_id":"session-a","cwd":"C:/Git/repo","scratchpad_dir":"C:/tmp/ignored","prompt":"look up memory","transcript_path":` + mustJSON(t, path) + `}`
		in, err := decodePromptInput("codex-user-prompt", strings.NewReader(stdin))
		if err != nil || !slices.Equal(in.workDirs, []string{"C:/Git/repo"}) || in.sessionDir != "" {
			t.Fatalf("input=%+v err=%v", in, err)
		}
		var stdout, stderr bytes.Buffer
		entry := hookLogEntry{Event: "codex-user-prompt", Status: "ok"}
		recallFn := func(ctx context.Context, _ string, input remote.RecallRequest) (recall.Output, error) {
			if _, ok := ctx.Deadline(); !ok || input.WorkingDir != "C:/Git/repo" || !slices.Equal(input.DefaultEntities, []string{"repo-a"}) || !slices.Equal(input.KnownEntities, []string{"repo-a"}) || len(input.RecentTurns) != 0 ||
				input.Harness != conversation.Codex || input.SessionID != "session-a" || input.RecallID != entry.RecallID {
				t.Fatalf("recall input=%+v", input)
			}
			if missingTranscript {
				if !slices.Equal(input.InjectedKeys, []string{"reminder:old", "reminder:new"}) {
					t.Fatalf("injected keys lost: %v", input.InjectedKeys)
				}
				return recall.Output{}, nil
			}
			return recall.Output{Reminders: []graph.Reminder{{Key: "new", Body: "memory body"}}}, nil
		}
		runSynchronousPromptHook("codex-user-prompt", hookOptions{configPath: cfgPath}, in, statePath, &entry, &stdout, &stderr, recallFn)
		if missingTranscript {
			if entry.Turn != 2 || !strings.Contains(entry.Error, "read transcript turns") || stdout.Len() != 0 {
				t.Fatalf("missing transcript entry=%+v stdout=%s", entry, stdout.String())
			}
		} else {
			var out hookContextOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.HookSpecificOutput == nil || out.HookSpecificOutput.HookEventName != "UserPromptSubmit" || !strings.Contains(out.HookSpecificOutput.AdditionalContext, "memory body") || entry.PromptOrdinal != 1 ||
				entry.RecallID == "" || recallIDIn(out.HookSpecificOutput.AdditionalContext) != entry.RecallID || entry.InjectedChars == 0 || entry.PromptHash != promptHash(" look up memory\n") {
				t.Fatalf("output=%s log=%+v err=%v", stdout.String(), entry, err)
			}
		}
	}
}

func TestCodexPromptHookServerFailureIsFailOpen(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["user-a"]}}`)
	stateDir := filepath.Join(dir, "state")
	logPath := filepath.Join(dir, "hook.log")
	transcript := filepath.Join(dir, "rollout.jsonl")
	writeViewFixture(t, transcript, codexTaskStarted(t, "2026-12-23T00:00:00Z", "user")+"\n")
	stdin := `{"session_id":"session-a","prompt":"look up memory","transcript_path":` + mustJSON(t, transcript) + `}`
	args := []string{"hook", "codex-user-prompt", "-config", cfgPath, "-state-dir", stateDir, "-log", logPath}
	var stdout, stderr bytes.Buffer
	if err := run(args, strings.NewReader(stdin), &stdout, &stderr); err != nil || stdout.Len() != 0 {
		t.Fatalf("run err=%v stdout=%s", err, stdout.String())
	}
	entry := readLastJSONLog(t, filepath.Join(dir, "logs", "session-a.jsonl"))
	if entry.Status != "error" || entry.Error == "" || entry.PromptOrdinal != 1 || entry.Turn != 1 {
		t.Fatalf("log=%+v", entry)
	}
}
