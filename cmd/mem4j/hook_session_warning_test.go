package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/remote"
)

func TestFormatUnregisteredDirWarning(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		workDirs []string
		want     string
	}{
		{
			name:     "default scopes only",
			body:     `{"default":{"scopes":["user-a","host-a"]}}`,
			workDirs: []string{"C:/Git/new-repo"},
			want:     `세션을 시작한 경로(C:/Git/new-repo)에 mem4j 기본 스코프나 Entity가 설정되어 있지 않습니다. 기본값인 "host-a", "user-a" 스코프를 씁니다.`,
		},
		{
			name:     "default scopes and entities",
			body:     `{"default":{"scopes":["user-a"],"entities":["shared"]}}`,
			workDirs: []string{"C:/Git/new-repo"},
			want:     `세션을 시작한 경로(C:/Git/new-repo)에 mem4j 기본 스코프나 Entity가 설정되어 있지 않습니다. 기본값인 "user-a" 스코프와 "shared" Entity를 씁니다.`,
		},
		{
			name:     "default entities only",
			body:     `{"default":{"entities":["shared"]}}`,
			workDirs: []string{"C:/Git/new-repo"},
			want:     `세션을 시작한 경로(C:/Git/new-repo)에 mem4j 기본 스코프나 Entity가 설정되어 있지 않습니다. 기본값인 "shared" Entity를 씁니다.`,
		},
		{
			name:     "no effective defaults",
			body:     `{"default":{"scopes":["temp","-temp"]}}`,
			workDirs: []string{"C:/Git/new-repo"},
			want:     `세션을 시작한 경로(C:/Git/new-repo)에 mem4j 기본 스코프나 Entity가 설정되어 있지 않습니다. 적용되는 기본값이 없습니다.`,
		},
		{
			name:     "registered empty object suppresses warning",
			body:     `{"default":{"scopes":["user-a"]},"C:/Git/new-repo":{}}`,
			workDirs: []string{"C:/Git/new-repo"},
			want:     "",
		},
		{
			name:     "multiple unregistered dirs listed and deduplicated",
			body:     `{"default":{"scopes":["user-a"]},"C:/Git/known":{}}`,
			workDirs: []string{"C:/Git/known", "C:/Git/new-1", `C:\Git\new-1`, "C:/Git/new-2"},
			want:     `세션을 시작한 경로(C:/Git/new-1, C:/Git/new-2)에 mem4j 기본 스코프나 Entity가 설정되어 있지 않습니다. 기본값인 "user-a" 스코프를 씁니다.`,
		},
		{
			name:     "empty workDirs produces no warning",
			body:     `{"default":{"scopes":["user-a"]}}`,
			workDirs: nil,
			want:     "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := parseHookConfig([]byte(tc.body), "config.json")
			if err != nil {
				t.Fatal(err)
			}
			if got := formatUnregisteredDirWarning(cfg, tc.workDirs); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSessionStartWarningTimingAndChannels(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["user-a"]},"C:/Git/known":{},"C:/Git/off":{"autoMemory":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "hook.log")
	stateDir := filepath.Join(dir, "state")

	runStart := func(action, stdin string) (string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		runSessionStartHookWithDeps(action, hookOptions{configPath: cfgPath, stateDir: stateDir, logPath: logPath},
			strings.NewReader(stdin), &stdout, &stderr, sessionStartDeps{
				fetchSession: func(context.Context, string, []string) (remote.SessionContext, error) {
					return remote.SessionContext{}, errors.New("server unavailable")
				},
				checkSignIn: func(context.Context, string) (remote.SignInCheck, error) {
					return remote.SignInCheck{State: recall.SignedIn}, nil
				},
			})
		return stdout.String(), stderr.String()
	}

	t.Run("claude startup warns even when the server fails and uses CLAUDE_PROJECT_DIR", func(t *testing.T) {
		t.Setenv("CLAUDE_PROJECT_DIR", "C:/Git/new-repo")
		out, _ := runStart("claude-session-start", `{"session_id":"c-warn","cwd":"C:/Git/known","source":"startup"}`)
		var parsed hookContextOutput
		if err := json.Unmarshal([]byte(out), &parsed); err != nil {
			t.Fatalf("invalid json %q: %v", out, err)
		}
		if !strings.Contains(parsed.SystemMessage, "C:/Git/new-repo") || parsed.HookSpecificOutput != nil {
			t.Fatalf("unexpected claude startup warning output: %q", out)
		}

		t.Setenv("CLAUDE_PROJECT_DIR", "C:/Git/known")
		outKnown, _ := runStart("claude-session-start", `{"session_id":"c-known","cwd":"C:/Git/new-repo","source":"startup"}`)
		if strings.Contains(outKnown, "systemMessage") {
			t.Fatalf("registered CLAUDE_PROJECT_DIR must not warn: %q", outKnown)
		}

		t.Setenv("CLAUDE_PROJECT_DIR", "C:/Git/off")
		outOff, _ := runStart("claude-session-start", `{"session_id":"c-off","cwd":"C:/Git/new-repo","source":"startup"}`)
		if outOff != "" {
			t.Fatalf("autoMemory disabled must not warn: %q", outOff)
		}
	})

	t.Run("claude and codex warn only on startup", func(t *testing.T) {
		t.Setenv("CLAUDE_PROJECT_DIR", "")
		for _, source := range []string{"resume", "clear", "compact", ""} {
			outC, _ := runStart("claude-session-start", `{"session_id":"c-src","cwd":"C:/Git/new-repo","source":`+mustJSON(t, source)+`}`)
			if strings.Contains(outC, "systemMessage") {
				t.Fatalf("claude source=%q must not warn: %q", source, outC)
			}
			outX, _ := runStart("codex-session-start", `{"session_id":"x-src","cwd":"C:/Git/new-repo","source":`+mustJSON(t, source)+`}`)
			if strings.Contains(outX, "systemMessage") {
				t.Fatalf("codex source=%q must not warn: %q", source, outX)
			}
		}
		outXStart, _ := runStart("codex-session-start", `{"session_id":"x-warn","cwd":"C:/Git/new-repo","source":"startup"}`)
		var parsed hookContextOutput
		if err := json.Unmarshal([]byte(outXStart), &parsed); err != nil {
			t.Fatalf("invalid codex json %q: %v", outXStart, err)
		}
		if !strings.Contains(parsed.SystemMessage, "C:/Git/new-repo") || parsed.HookSpecificOutput != nil {
			t.Fatalf("unexpected codex startup warning output: %q", outXStart)
		}
	})

	t.Run("no_scopes still emits warning", func(t *testing.T) {
		t.Setenv("CLAUDE_PROJECT_DIR", "")
		emptyCfg := filepath.Join(dir, "empty-default.json")
		if err := os.WriteFile(emptyCfg, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if err := run([]string{"hook", "claude-session-start", "-config", emptyCfg, "-state-dir", stateDir, "-log", logPath}, strings.NewReader(`{"session_id":"c-noscope","cwd":"C:/Git/new-repo","source":"startup"}`), &stdout, &stderr); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stdout.String(), "적용되는 기본값이 없습니다.") {
			t.Fatalf("claude no_scopes stdout = %q", stdout.String())
		}
		stdout.Reset()
		if err := run([]string{"hook", "agy-session-start", "-config", emptyCfg, "-state-dir", stateDir, "-log", logPath}, strings.NewReader(`{"conversationId":"a-noscope","workspacePaths":["C:/Git/new-repo"]}`), &stdout, &stderr); err != nil {
			t.Fatal(err)
		}
		out := stdout.String()
		if !strings.Contains(out, "적용되는 기본값이 없습니다.") || !strings.Contains(out, "이번 답변에서 사용자에게 한 줄로 알린다.") || strings.Contains(out, `"errorMessage"`) {
			t.Fatalf("agy no_scopes stdout = %q", out)
		}
	})

	t.Run("invalid config warns on every SessionStart source without errorMessage", func(t *testing.T) {
		t.Setenv("CLAUDE_PROJECT_DIR", "")
		badCfg := filepath.Join(dir, "bad.json")
		if err := os.WriteFile(badCfg, []byte(`{"default":{"entites":["shared"]}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, source := range []string{"startup", "resume", "clear", "compact", ""} {
			var stdout, stderr bytes.Buffer
			if err := run([]string{"hook", "claude-session-start", "-config", badCfg, "-state-dir", stateDir, "-log", logPath}, strings.NewReader(`{"session_id":"c-bad","cwd":"C:/Git/known","source":`+mustJSON(t, source)+`}`), &stdout, &stderr); err != nil {
				t.Fatal(err)
			}
			var parsed hookContextOutput
			if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
				t.Fatalf("source=%q invalid json %q: %v", source, stdout.String(), err)
			}
			if !strings.Contains(parsed.SystemMessage, "bad.json") || !strings.Contains(parsed.SystemMessage, "entites") {
				t.Fatalf("source=%q systemMessage=%q, want path and entites", source, parsed.SystemMessage)
			}
		}
		var stdout, stderr bytes.Buffer
		if err := run([]string{"hook", "agy-session-start", "-config", badCfg, "-state-dir", stateDir, "-log", logPath}, strings.NewReader(`{"conversationId":"a-bad","workspacePaths":["C:/Git/known"]}`), &stdout, &stderr); err != nil {
			t.Fatal(err)
		}
		out := stdout.String()
		if !strings.Contains(out, "bad.json") || !strings.Contains(out, "entites") || !strings.Contains(out, "이번 답변에서 사용자에게 한 줄로 알린다.") || strings.Contains(out, `"errorMessage"`) {
			t.Fatalf("agy bad config stdout = %q", out)
		}
	})
}

func TestWriteHookSessionOutputKeepsFieldsSeparate(t *testing.T) {
	var both bytes.Buffer
	if err := writeHookSessionOutput(&both, "ctx body", "warn msg"); err != nil {
		t.Fatal(err)
	}
	var parsed hookContextOutput
	if err := json.Unmarshal(both.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.SystemMessage != "warn msg" || parsed.HookSpecificOutput == nil || parsed.HookSpecificOutput.AdditionalContext != "ctx body" {
		t.Fatalf("unexpected both output: %s", both.String())
	}

	var ctxOnly bytes.Buffer
	if err := writeHookSessionOutput(&ctxOnly, "ctx body", ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ctxOnly.String(), "systemMessage") {
		t.Fatalf("context-only output must omit systemMessage: %s", ctxOnly.String())
	}
	if got := prependAgyUserNotice("warn msg", "ctx body"); got != "warn msg\n이번 답변에서 사용자에게 한 줄로 알린다.\n\nctx body" {
		t.Fatalf("prependAgyUserNotice = %q", got)
	}
}
