package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/claudecli"
)

func TestNonUserPromptReason(t *testing.T) {
	cases := []struct {
		name   string
		prompt string
		want   string
	}{
		{
			name:   "peer block",
			prompt: "<cross-session-message from=\"agy-1\" from-name=\"agy-1\" from-mode=\"prompting\">\nreply-42.md\n</cross-session-message>",
			want:   nonUserPromptReasonPeer,
		},
		{
			name:   "peer block without attributes",
			prompt: "<cross-session-message>reply-42.md</cross-session-message>",
			want:   nonUserPromptReasonPeer,
		},
		{
			name:   "peer block with surrounding whitespace",
			prompt: " \n\t<cross-session-message from=\"agy-1\">reply-42.md</cross-session-message>\r\n ",
			want:   nonUserPromptReasonPeer,
		},
		{
			name:   "task notification block",
			prompt: "<task-notification>\n<task-id>abc</task-id>\n<status>completed</status>\n</task-notification>",
			want:   nonUserPromptReasonTaskNotification,
		},
		{
			name:   "task notification with surrounding whitespace",
			prompt: " \n<task-notification>done</task-notification>\t ",
			want:   nonUserPromptReasonTaskNotification,
		},
		{
			name:   "user prompt mentioning peer tag in middle",
			prompt: "Please inspect <cross-session-message from=\"agy-1\">body</cross-session-message> handling.",
			want:   "",
		},
		{
			name:   "user prompt mentioning task notification in middle",
			prompt: "Why does <task-notification>done</task-notification> trigger recall?",
			want:   "",
		},
		{
			name:   "peer prefix only",
			prompt: "<cross-session-message from=\"agy-1\">body",
			want:   "",
		},
		{
			name:   "task notification prefix only",
			prompt: "<task-notification>body",
			want:   "",
		},
		{
			name:   "empty",
			prompt: "",
			want:   "",
		},
		{
			name:   "whitespace only",
			prompt: "   \n\t ",
			want:   "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := nonUserPromptReason(tc.prompt); got != tc.want {
				t.Errorf("nonUserPromptReason(%q) = %q, want %q", tc.prompt, got, tc.want)
			}
		})
	}
}

func TestNonUserPromptsLeaveStateUntouchedAndNextUserPromptAdvancesTurn(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, "scratch")
	logPath := filepath.Join(dir, "hook.log")
	statePath, err := resolveSessionStatePath(false, scratchDir, "s-peer", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveSessionState(statePath, sessionState{
		Scopes: []string{"박광석"},
		Turn: turnState{
			Index:  1,
			Prompt: "previous user prompt",
		},
	}); err != nil {
		t.Fatal(err)
	}

	ts := time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)
	notifPath := notificationPathForState(statePath)
	if err := appendNotification(notifPath, "새 사실 1건을 저장했다.", ts); err != nil {
		t.Fatal(err)
	}
	pendingPath := pendingInstructionPathForState(statePath)
	if err := appendPendingInstruction(pendingPath, claudecli.InstructionProposal{
		Scopes: []string{"박광석"},
		Title:  "제안 지침",
		Body:   "본문",
		Reason: "사유",
	}, ts); err != nil {
		t.Fatal(err)
	}
	asyncPath := asyncRecallPathForState(statePath)
	if err := appendAsyncRecallResult(asyncPath, asyncRecallResult{Turn: 1, Query: "prev query"}); err != nil {
		t.Fatal(err)
	}

	runPrompt := func(prompt string) string {
		t.Helper()
		stdin := `{"session_id":"s-peer","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"prompt":` + mustJSON(t, prompt) + `}`
		var stdout, stderr bytes.Buffer
		if err := run(
			[]string{"hook", "claude-user-prompt", "-config", cfgPath, "-log", logPath},
			strings.NewReader(stdin),
			&stdout, &stderr,
		); err != nil {
			t.Fatalf("claude-user-prompt failed: %v (stderr=%q)", err, stderr.String())
		}
		return stdout.String()
	}

	peerPrompt := "<cross-session-message from=\"agy-1\" from-name=\"agy-1\" from-mode=\"prompting\">\nC:/tmp/reply-43.md\n</cross-session-message>"
	if out := runPrompt(peerPrompt); out != "" {
		t.Fatalf("expected empty stdout for peer prompt, got %q", out)
	}

	taskNotif := "<task-notification>\n<task-id>task-1</task-id>\n<status>completed</status>\n</task-notification>"
	if out := runPrompt(taskNotif); out != "" {
		t.Fatalf("expected empty stdout for task notification, got %q", out)
	}

	st, err := loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Turn.Index != 1 || st.Turn.Prompt != "previous user prompt" {
		t.Fatalf("state turn modified by non-user prompts: %+v", st.Turn)
	}
	rawAsync, err := os.ReadFile(asyncPath)
	if err != nil || !strings.Contains(string(rawAsync), "prev query") {
		t.Fatalf("expected async recall queue preserved, raw=%q err=%v", string(rawAsync), err)
	}

	// Next user prompt (short prompt to avoid store access) increments turn to 2,
	// removes async recall result, and consumes the preserved notifications.
	if out := runPrompt("ok"); !strings.Contains(out, "새 사실 1건을 저장했다.") {
		t.Fatalf("expected preserved notification on next user prompt, got %q", out)
	}

	st, err = loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Turn.Index != 2 || st.Turn.Prompt != "ok" {
		t.Fatalf("after user prompt turn state = %+v, want index=2 prompt=ok", st.Turn)
	}
	if _, err := os.Stat(asyncPath); !os.IsNotExist(err) {
		t.Fatalf("expected async recall queue consumed on user prompt, err=%v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "logs", "s-peer.jsonl"))
	if err != nil {
		t.Fatalf("read session log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("log lines = %d, want 3: %s", len(lines), string(raw))
	}
	var entries [3]hookLogEntry
	for i, line := range lines {
		if err := json.Unmarshal([]byte(line), &entries[i]); err != nil {
			t.Fatalf("unmarshal log line %d: %v", i, err)
		}
	}
	if entries[0].Status != "skipped" || entries[0].Reason != nonUserPromptReasonPeer || entries[0].Turn != 1 {
		t.Fatalf("entry 0 = %+v, want skipped/peer_prompt turn=1", entries[0])
	}
	if entries[1].Status != "skipped" || entries[1].Reason != nonUserPromptReasonTaskNotification || entries[1].Turn != 1 {
		t.Fatalf("entry 1 = %+v, want skipped/task_notification turn=1", entries[1])
	}
	if entries[2].Turn != 2 {
		t.Fatalf("entry 2 = %+v, want turn=2", entries[2])
	}
}
