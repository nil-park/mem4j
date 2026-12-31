package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/remote"
)

func TestMain(m *testing.M) {
	// Starting the test binary as an upload worker would run the tests again.
	startConversationUpload = func(uploadJob) error { return nil }
	os.Exit(m.Run())
}

func recordUploads(t *testing.T) *[]uploadJob {
	t.Helper()
	var jobs []uploadJob
	prev := startConversationUpload
	startConversationUpload = func(j uploadJob) error {
		jobs = append(jobs, j)
		return nil
	}
	t.Cleanup(func() { startConversationUpload = prev })
	return &jobs
}

func TestTurnEndHooksStartOneUpload(t *testing.T) {
	dir := t.TempDir()
	cfgPath, logPath := filepath.Join(dir, "config.json"), filepath.Join(dir, "hook.log")
	if err := os.WriteFile(cfgPath, []byte(`{"C:/off":{"autoMemory":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	claudeInput := `{"session_id":"s1","transcript_path":"C:/t.jsonl","scratchpad_dir":` + mustJSON(t, dir) + `,"cwd":"C:/on"}`
	for name, tc := range map[string]struct {
		action, stdin, stdout string
		want                  conversation.Harness
	}{
		"claude stop":        {"claude-stop", claudeInput, "", conversation.Claude},
		"claude session end": {"claude-session-end", claudeInput, "", conversation.Claude},
		"claude compact":     {"claude-pre-compact", claudeInput, "", ""},
		"codex":              {"codex-stop", `{"session_id":"s1","transcript_path":"C:/t.jsonl","cwd":"C:/on"}`, "{}\n", conversation.Codex},
		"codex, no file":     {"codex-stop", `{"session_id":"s1","transcript_path":null,"cwd":"C:/on"}`, "{}\n", ""},
		"codex, memory off":  {"codex-stop", `{"session_id":"s1","transcript_path":"C:/t.jsonl","cwd":"C:/off"}`, "{}\n", ""},
		"agy":                {"agy-stop", `{"conversationId":"s1","rootConversationId":"s1","transcriptPath":"C:/t.jsonl","workspacePaths":["C:/on"]}`, `{"decision":"stop"}` + "\n", conversation.Agy},
		"agy subagent":       {"agy-stop", `{"conversationId":"s1","rootConversationId":"root","transcriptPath":"C:/t.jsonl"}`, `{"decision":"stop"}` + "\n", ""},
		"agy, bad input":     {"agy-stop", `{`, `{"decision":"stop"}` + "\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			jobs := recordUploads(t)
			args := []string{"hook", tc.action, "-config", cfgPath, "-log", logPath}
			if strings.HasPrefix(tc.action, "claude") {
				args = append(args, "-turns-dir", dir)
			}
			var stdout, stderr bytes.Buffer
			if err := run(args, strings.NewReader(tc.stdin), &stdout, &stderr); err != nil {
				t.Fatal(err)
			}
			if stdout.String() != tc.stdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tc.stdout)
			}
			if tc.want == "" {
				if len(*jobs) != 0 {
					t.Errorf("jobs = %+v, want none", *jobs)
				}
				return
			}
			if len(*jobs) != 1 {
				t.Fatalf("jobs = %+v, want one", *jobs)
			}
			job := (*jobs)[0]
			if job.harness != tc.want || job.sessionID != "s1" || job.transcriptPath != "C:/t.jsonl" || !slices.Equal(job.workDirs, []string{"C:/on"}) ||
				job.configPath != cfgPath || job.logPath != logPath {
				t.Errorf("job = %+v", job)
			}
			job.turn = 3
			if _, err := parseConversationUploadHook(job.args()[2:]); err != nil {
				t.Errorf("worker rejects its arguments: %v", err)
			}
		})
	}
}

func TestRunConversationUpload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"serverUrl":"https://mem4j.example.com"},"C:/off":{"autoMemory":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	prompt := `{"type":"user","uuid":"u1","timestamp":"t1","message":{"content":"안녕"}}`
	for name, tc := range map[string]struct {
		transcript, workDir string
		outdated            bool
		err                 error
		wantSaves           int
		wantLog             string
	}{
		"saved":      {prompt, "C:/on", false, nil, 1, `"turn":3,"status":"ok","prompts":1,"uploadBytes":`},
		"outdated":   {prompt, "C:/on", true, nil, 1, `"reason":"outdated"`},
		"refused":    {prompt, "C:/on", false, errors.New("boom"), 1, `"error":"upload conversation: boom"`},
		"no prompts": {`{"type":"mode"}`, "C:/on", false, nil, 0, `"reason":"no_prompts"`},
		"memory off": {prompt, "C:/off", false, nil, 0, `"reason":"memory_disabled"`},
	} {
		t.Run(name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "hook.log")
			job := uploadJob{
				harness: conversation.Claude, sessionID: "s1", transcriptPath: writeTranscript(t, "t.jsonl", tc.transcript),
				workDirs: []string{tc.workDir}, turn: 3, configPath: cfgPath, logPath: logPath,
			}
			before := time.Now()
			saves := 0
			runConversationUpload(job, &bytes.Buffer{}, uploadDeps{saveConversation: func(_ context.Context, serverURL string, in remote.SaveConversationRequest) (remote.SaveConversationResponse, error) {
				saves++
				if serverURL != "https://mem4j.example.com" || in.Harness != conversation.Claude || in.SessionID != "s1" || in.Prompts != 1 ||
					in.RulesVersion != conversation.RulesVersion || !slices.Equal(in.WorkDirs, []string{tc.workDir}) || len(in.Data) == 0 ||
					in.ReadAt.Before(before) || in.ReadAt.After(time.Now()) {
					t.Errorf("url = %q, request = %+v", serverURL, in)
				}
				return remote.SaveConversationResponse{Outdated: tc.outdated}, tc.err
			}})
			if saves != tc.wantSaves {
				t.Errorf("saves = %d, want %d", saves, tc.wantSaves)
			}
			log, err := os.ReadFile(filepath.Join(filepath.Dir(logPath), "logs", "s1.jsonl"))
			if err != nil || !strings.Contains(string(log), tc.wantLog) {
				t.Errorf("log = %s, err = %v, want %s", log, err, tc.wantLog)
			}
		})
	}
}

func TestViewShowsOnlyFailedUploadsInTheirTurn(t *testing.T) {
	b := newViewStateBuilder()
	prompts := []viewPrompt{{Turn: 1, Timestamp: "2026-12-29T01:00:00Z"}, {Turn: 2, Timestamp: "2026-12-29T01:10:00Z"}}
	for _, line := range []string{
		`{"ts":"2026-12-29T01:01:00Z","event":"codex-stop","status":"ok"}`,
		`{"ts":"2026-12-29T01:01:02Z","event":"conversation-upload","status":"skipped","reason":"outdated"}`,
		`{"ts":"2026-12-29T01:11:00Z","event":"agy-stop","status":"error","error":"boom"}`,
		`{"ts":"2026-12-29T01:11:02Z","event":"conversation-upload","status":"error","error":"boom"}`,
		`{"ts":"2026-12-29T01:11:02Z","event":"conversation-upload","turn":1,"status":"error","error":"boom"}`,
	} {
		b.ingestHookLogLine(line)
	}
	items, _ := alignByTimestamp(prompts, b.items, nil)
	if len(items) != 3 || items[0].Turn != 2 || items[0].Mode != "sync" || items[1].Turn != 2 || items[1].Mode != "async" || items[2].Turn != 1 ||
		!strings.Contains(items[1].Message, "boom") {
		t.Errorf("items = %+v", items)
	}
}
