package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/remote"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestParseHookConfigServerURL(t *testing.T) {
	cfg, err := parseHookConfig([]byte(`{"default":{"serverUrl":"https://mem4j.example"}}`), "config.json")
	if err != nil || cfg.ServerURL != "https://mem4j.example" {
		t.Fatalf("serverUrl = %q, err = %v", cfg.ServerURL, err)
	}
	for body, want := range map[string]string{
		`{"default":{"serverUrl":1}}`:                 "serverUrl",
		`{"C:/Git/repo-a":{"serverUrl":"https://a"}}`: `only allowed in "default"`,
		`{"default":{"queryBackend":"siwc"}}`:         `unknown key "queryBackend"`,
	} {
		if _, err := parseHookConfig([]byte(body), "config.json"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want it to mention %q", body, err, want)
		}
	}
}

func TestPromptRecallLogIncludesQueryCost(t *testing.T) {
	entry := hookLogEntry{}
	applyPromptRecallLog(&entry, recall.Output{
		QueryModel:  "gpt-6.2-sol",
		QueryTokens: &recall.TokenUsage{Input: 2990, CacheRead: 5120, Output: 33},
	})
	if math.Abs(entry.QueryCostUSD-0.006822) > 1e-9 || entry.QueryTokens == nil || entry.QueryTokens.CacheRead != 5120 {
		t.Errorf("entry = %+v", entry)
	}
}

func TestPromptHookKeepsNotificationsWhenTheServerIsUnavailable(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["scope-a"]}}`)
	statePath := filepath.Join(dir, "state.json")
	_ = saveSessionState(statePath, sessionState{Scopes: []string{"scope-a"}})
	if err := appendNotification(notificationPathForState(statePath), "saved memory", time.Now()); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	entry := hookLogEntry{Status: "ok"}
	runSynchronousPromptHook("claude-user-prompt", hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5},
		promptHookInput{prompt: "check this prompt", sessionID: "s"}, statePath, &entry, &stdout, &stderr, recallFromServer)
	if !strings.Contains(stdout.String(), "saved memory") || entry.Status != "error" || !strings.Contains(entry.Error, "serverUrl") {
		t.Errorf("stdout = %q, entry = %+v", stdout.String(), entry)
	}
}

func TestPromptHookAcceptsAMissingTranscriptOnlyAtTheFirstPrompt(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["scope-a"]}}`)
	in := promptHookInput{prompt: "check this prompt", sessionID: "s", transcriptPath: filepath.Join(dir, "missing.jsonl")}
	noMemories := func(context.Context, string, remote.RecallRequest) (recall.Output, error) {
		return recall.Output{}, nil
	}
	for turn, wantErr := range []bool{false, true} {
		var stdout, stderr bytes.Buffer
		entry := hookLogEntry{Status: "ok"}
		runSynchronousPromptHook("claude-user-prompt", hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5},
			in, filepath.Join(dir, "state.json"), &entry, &stdout, &stderr, noMemories)
		if (entry.Error != "") != wantErr {
			t.Errorf("prompt %d: error = %q", turn+1, entry.Error)
		}
	}
}

func TestSessionStartSIWCCheck(t *testing.T) {
	dir := t.TempDir()
	siwcCfg := filepath.Join(dir, "siwc.json")
	writeViewFixture(t, siwcCfg, `{"default":{"scopes":["scope-a"]},"C:/Git/known":{},"C:/Git/off":{"autoMemory":false}}`)
	noScopesCfg := filepath.Join(dir, "noscope.json")
	writeViewFixture(t, noScopesCfg, `{"default":{}}`)
	logPath := filepath.Join(dir, "hook.log")
	stateDir := filepath.Join(dir, "state")

	signedOut := remote.SignInCheck{State: recall.SignedOut, Error: "signed out"}
	fetchErr := errors.New("server unavailable")
	runCase := func(cfgPath, action, sessionID, stdin string, check remote.SignInCheck, checkErr error) (string, hookLogEntry, sessionState, int) {
		t.Helper()
		calls := 0
		deps := sessionStartDeps{
			fetchSession: func(context.Context, string, []string) (remote.SessionContext, error) {
				return remote.SessionContext{}, fetchErr
			},
			checkSignIn: func(ctx context.Context, _ string) (remote.SignInCheck, error) {
				calls++
				dl, ok := ctx.Deadline()
				if !ok || time.Until(dl) > sessionStartSIWCCheckTimeout {
					t.Errorf("checkSIWC context deadline ok=%v remaining=%v, want <= %v", ok, time.Until(dl), sessionStartSIWCCheckTimeout)
				}
				return check, checkErr
			},
		}
		var stdout, stderr bytes.Buffer
		runSessionStartHookWithDeps(action, hookOptions{
			configPath: cfgPath, logPath: logPath, stateDir: stateDir,
		}, strings.NewReader(stdin), &stdout, &stderr, deps)
		entry := readLastJSONLog(t, filepath.Join(dir, "logs", sessionID+".jsonl"))
		stPath, _ := resolveSessionStatePath(action == "agy-session-start", "", sessionID, stateDir)
		st, _ := loadSessionState(stPath)
		return stdout.String(), entry, st, calls
	}

	t.Setenv("CLAUDE_PROJECT_DIR", "")

	// Signed out on startup with unregistered dir combines both warnings and sets flag.
	out, entry, st, calls := runCase(siwcCfg, "claude-session-start", "s-comb", `{"session_id":"s-comb","cwd":"C:/Git/new-repo","source":"startup"}`, signedOut, nil)
	var parsed hookContextOutput
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid output %q: %v", out, err)
	}
	if calls != 1 || !strings.Contains(parsed.SystemMessage, "C:/Git/new-repo") || !strings.Contains(parsed.SystemMessage, "로그인되어 있지 않습니다") || !strings.Contains(parsed.SystemMessage, "프롬프트만으로") || !strings.Contains(parsed.SystemMessage, "mem4j siwc login") || strings.Contains(parsed.SystemMessage, "SIWC query") || !st.SIWCAuthWarned || entry.SIWCCheckMs == nil || entry.SIWCCheckError == "" {
		t.Fatalf("combined startup: calls=%d msg=%q st=%+v entry=%+v", calls, parsed.SystemMessage, st, entry)
	}

	// Plan permission missing on resume warns in Codex too.
	out, entry, st, calls = runCase(siwcCfg, "codex-session-start", "s-resume", `{"session_id":"s-resume","cwd":"C:/Git/known","source":"resume"}`, remote.SignInCheck{State: recall.PlanUsageDisabled, Error: "no scope"}, nil)
	if calls != 1 || !strings.Contains(out, "요금제 사용 권한이 없습니다") || !strings.Contains(out, "프롬프트만으로") || !strings.Contains(out, "mem4j siwc login") || strings.Contains(out, "SIWC query") || !st.SIWCAuthWarned || entry.SIWCCheckMs == nil {
		t.Fatalf("codex resume: calls=%d out=%q st=%+v entry=%+v", calls, out, st, entry)
	}

	// Temporary error logs only, does not warn, does not set flag.
	out, entry, st, calls = runCase(siwcCfg, "claude-session-start", "s-temp", `{"session_id":"s-temp","cwd":"C:/Git/known","source":"startup"}`, remote.SignInCheck{}, errors.New("network timeout"))
	if calls != 1 || strings.Contains(out, "mem4j siwc login") || st.SIWCAuthWarned || !strings.Contains(entry.SIWCCheckError, "network timeout") || entry.SIWCCheckMs == nil {
		t.Fatalf("temp error: calls=%d out=%q st=%+v entry=%+v", calls, out, st, entry)
	}

	// A missing server address warns without counting as a sign-in warning.
	out, _, st, _ = runCase(siwcCfg, "claude-session-start", "s-setup", `{"session_id":"s-setup","cwd":"C:/Git/known","source":"startup"}`, remote.SignInCheck{}, remote.ErrSetup)
	if !strings.Contains(out, "default.serverUrl") || st.SIWCAuthWarned {
		t.Fatalf("setup error: out=%q st=%+v", out, st)
	}

	// The same setup problem in both requests warns once, and it still warns
	// after compaction, when only the instructions are requested.
	fetchErr = remote.ErrSetup
	for _, source := range []string{"startup", "compact"} {
		out, _, _, calls = runCase(siwcCfg, "claude-session-start", "s-setup-"+source, `{"session_id":"s-setup-`+source+`","cwd":"C:/Git/known","source":"`+source+`"}`, remote.SignInCheck{}, remote.ErrSetup)
		if strings.Count(out, "default.serverUrl") != 1 || (calls == 0) != (source == "compact") {
			t.Fatalf("setup error in both requests on %s: calls=%d out=%q", source, calls, out)
		}
	}
	fetchErr = errors.New("server unavailable")

	// compact and autoMemory:false skip the check.
	_, entry, _, calls = runCase(siwcCfg, "claude-session-start", "s-compact", `{"session_id":"s-compact","cwd":"C:/Git/known","source":"compact"}`, signedOut, nil)
	if calls != 0 || entry.SIWCCheckMs != nil {
		t.Fatalf("compact must skip checkSIWC: calls=%d entry=%+v", calls, entry)
	}
	_, entry, _, calls = runCase(siwcCfg, "claude-session-start", "s-off", `{"session_id":"s-off","cwd":"C:/Git/off","source":"startup"}`, signedOut, nil)
	if calls != 0 || entry.SIWCCheckMs != nil {
		t.Fatalf("autoMemory=false must skip checkSIWC: calls=%d entry=%+v", calls, entry)
	}

	// no_scopes still emits SIWC warning in agy and sets flag.
	out, entry, st, calls = runCase(noScopesCfg, "agy-session-start", "s-agy-noscope", `{"conversationId":"s-agy-noscope","workspacePaths":["C:/Git/new-repo"]}`, signedOut, nil)
	if calls != 1 || !strings.Contains(out, "mem4j siwc login") || !strings.Contains(out, "이번 답변에서 사용자에게 한 줄로 알린다.") || !st.SIWCAuthWarned || entry.Status != "skipped" {
		t.Fatalf("agy no_scopes: calls=%d out=%q st=%+v entry=%+v", calls, out, st, entry)
	}

	// Write failure must not set SIWCAuthWarned.
	failStatePath, _ := resolveSessionStatePath(false, "", "s-write-fail", stateDir)
	runSessionStartHookWithDeps("claude-session-start", hookOptions{
		configPath: noScopesCfg, logPath: logPath, stateDir: stateDir,
	}, strings.NewReader(`{"session_id":"s-write-fail","cwd":"C:/Git/known","source":"startup"}`), failingWriter{}, &bytes.Buffer{}, sessionStartDeps{
		checkSignIn: func(context.Context, string) (remote.SignInCheck, error) { return signedOut, nil },
	})
	stFail, _ := loadSessionState(failStatePath)
	if stFail.SIWCAuthWarned {
		t.Fatal("write failure must not set SIWCAuthWarned")
	}
}

func TestPromptHookSIWCOncePerSessionAndClearOnSuccess(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["scope-a"]}}`)
	t.Setenv("CLAUDE_PROJECT_DIR", "")

	t.Run("claude and codex emit systemMessage once even with empty context", func(t *testing.T) {
		for _, action := range []string{"claude-user-prompt", "codex-user-prompt"} {
			t.Run(action, func(t *testing.T) {
				statePath := filepath.Join(dir, action+".json")
				_ = saveSessionState(statePath, sessionState{Scopes: []string{"scope-a"}})
				in := promptHookInput{prompt: "check this prompt", sessionID: action}

				runSync := func(state recall.SignInState) string {
					var stdout, stderr bytes.Buffer
					entry := hookLogEntry{Event: action, Status: "ok"}
					runSynchronousPromptHook(action, hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry, &stdout, &stderr,
						func(context.Context, string, remote.RecallRequest) (recall.Output, error) {
							return recall.Output{SignIn: state}, nil
						})
					return stdout.String()
				}

				out1 := runSync(recall.SignedOut)
				var parsed hookContextOutput
				if err := json.Unmarshal([]byte(out1), &parsed); err != nil {
					t.Fatalf("invalid json %q: %v", out1, err)
				}
				if !strings.Contains(parsed.SystemMessage, "mem4j siwc login") || parsed.HookSpecificOutput != nil {
					t.Fatalf("first warn = %q", out1)
				}
				if out2 := runSync(recall.SignedOut); out2 != "" {
					t.Fatalf("second warn must be suppressed, got %q", out2)
				}
				// Temporary error does not clear flag.
				if outTmp := runSync(recall.SignInUnknown); outTmp != "" {
					t.Fatalf("temp err must not warn, got %q", outTmp)
				}
				if outStill := runSync(recall.SignedOut); outStill != "" {
					t.Fatalf("flag must remain set after temp err, got %q", outStill)
				}
				// Success clears flag so a later sign-out warns again.
				_ = runSync(recall.SignedIn)
				st, _ := loadSessionState(statePath)
				if st.SIWCAuthWarned {
					t.Fatal("success must clear SIWCAuthWarned")
				}
				outAgain := runSync(recall.PlanUsageDisabled)
				if !strings.Contains(outAgain, "mem4j siwc login") {
					t.Fatalf("expected warning after clear, got %q", outAgain)
				}
			})
		}
	})

	t.Run("agy injects this-answer notice even when nothing else is injected and respects session start flag", func(t *testing.T) {
		statePath := filepath.Join(dir, "agy-warn.json")
		_ = saveSessionState(statePath, sessionState{Scopes: []string{"scope-a"}, SIWCAuthWarned: true})
		deps := agyPromptDeps{
			recall: func(context.Context, string, remote.RecallRequest) (recall.Output, error) {
				return recall.Output{SignIn: recall.SignedOut}, nil
			},
		}
		var stdout, stderr bytes.Buffer
		entry := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, promptHookInput{prompt: "first check", sessionID: "a1"}, statePath, &entry, &stdout, &stderr, deps)
		if strings.Contains(stdout.String(), "mem4j siwc login") {
			t.Fatalf("must suppress when session start already set flag: %s", stdout.String())
		}

		// Clear flag via success, then fail -> injects warning even with no memories.
		deps.recall = func(context.Context, string, remote.RecallRequest) (recall.Output, error) {
			return recall.Output{SignIn: recall.SignedIn}, nil
		}
		stdout.Reset()
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, promptHookInput{prompt: "second check", sessionID: "a1"}, statePath, &entry, &stdout, &stderr, deps)
		st, _ := loadSessionState(statePath)
		if st.SIWCAuthWarned {
			t.Fatal("agy success must clear SIWCAuthWarned")
		}

		deps.recall = func(context.Context, string, remote.RecallRequest) (recall.Output, error) {
			return recall.Output{SignIn: recall.SignedOut}, nil
		}
		stdout.Reset()
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, promptHookInput{prompt: "third check", sessionID: "a1"}, statePath, &entry, &stdout, &stderr, deps)
		if !strings.Contains(stdout.String(), "mem4j siwc login") || !strings.Contains(stdout.String(), "이번 답변에서 사용자에게 한 줄로 알린다.") {
			t.Fatalf("agy warn output = %s", stdout.String())
		}
	})
}
