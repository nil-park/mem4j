package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/claudecli"
	"github.com/nil-park/mem4j/internal/siwc"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestParseHookConfigQueryBackend(t *testing.T) {
	cfgAbsent, err := parseHookConfig([]byte(`{"default":{"scopes":["scope-a"]}}`), "config.json")
	if err != nil || cfgAbsent.queryBackend() != queryBackendCLI {
		t.Fatalf("absent queryBackend: cfg=%+v err=%v", cfgAbsent, err)
	}
	for _, want := range []string{"cli", "siwc"} {
		cfg, err := parseHookConfig([]byte(`{"default":{"queryBackend":`+mustJSON(t, want)+`}}`), "config.json")
		if err != nil || cfg.queryBackend() != want {
			t.Fatalf("queryBackend=%q: got %q err=%v", want, cfg.queryBackend(), err)
		}
	}
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"invalid value", `{"default":{"queryBackend":"api"}}`, []string{"queryBackend", `"cli"`, `"siwc"`}},
		{"empty value", `{"default":{"queryBackend":""}}`, []string{"queryBackend", `"cli"`, `"siwc"`}},
		{"null value", `{"default":{"queryBackend":null}}`, []string{"queryBackend", `"cli"`, `"siwc"`}},
		{"wrong type", `{"default":{"queryBackend":true}}`, []string{"queryBackend", `"cli"`, `"siwc"`}},
		{"directory entry", `{"C:/Git/repo-a":{"queryBackend":"siwc"}}`, []string{"queryBackend", `"default"`, "C:/Git/repo-a"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseHookConfig([]byte(tc.body), "config.json")
			if err == nil {
				t.Fatalf("expected error for %s", tc.body)
			}
			for _, sub := range tc.want {
				if !strings.Contains(err.Error(), sub) {
					t.Fatalf("err %q missing %q", err.Error(), sub)
				}
			}
		})
	}
}

func TestPromptRecallSIWCBackendAndNoFallback(t *testing.T) {
	for _, action := range []string{"claude-user-prompt", "codex-user-prompt", "agy-pre-invocation"} {
		t.Run(action, func(t *testing.T) {
			deps := defaultPromptRecallDeps(&store{}, &vertexEmbedder{}, action, queryBackendSIWC)
			if deps.queryBackend != queryBackendSIWC || deps.queryModel != claudecli.CodexQueryModel {
				t.Fatalf("deps backend=%q model=%q", deps.queryBackend, deps.queryModel)
			}
			if reflect.ValueOf(deps.queryFn).Pointer() != reflect.ValueOf(claudecli.RunSIWCQuery).Pointer() {
				t.Fatal("expected RunSIWCQuery for siwc backend")
			}
			deps.listEntities = func(context.Context) ([]Entity, error) { return nil, nil }
			deps.embedFn = func(context.Context, string) ([]float64, error) { return []float64{1}, nil }
			deps.recallStatements = func(context.Context, []string, []float64, float64, int) ([]Statement, error) {
				return nil, nil
			}
			deps.recallEvents = func(context.Context, []string, []float64, float64, int) ([]Event, error) {
				return nil, nil
			}
			deps.queryFn = func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				return claudecli.QueryResult{}, claudecli.CallMetrics{
					Tokens: claudecli.TokenUsage{InputTokens: 2990, CacheReadInputTokens: 5120, OutputTokens: 33},
				}, func() {}, nil
			}
			out := runPromptRecall(t.Context(), promptRecallInput{Prompt: "check", QueryBackend: queryBackendSIWC}, deps)
			entry := hookLogEntry{}
			applyPromptRecallLog(&entry, out)
			if entry.QueryBackend != queryBackendSIWC || entry.QueryModel != claudecli.CodexQueryModel || math.Abs(entry.QueryCostUSD-0.006822) > 1e-9 {
				t.Fatalf("unexpected log entry: %+v", entry)
			}

			// Failure preserves QueryErr and does not fall back to another CLI.
			calls := 0
			deps.queryFn = func(context.Context, claudecli.QueryInput) (claudecli.QueryResult, claudecli.CallMetrics, func(), error) {
				calls++
				return claudecli.QueryResult{}, claudecli.CallMetrics{}, func() {}, siwc.ErrSignedOut
			}
			failOut := runPromptRecall(t.Context(), promptRecallInput{Prompt: "check", QueryBackend: queryBackendSIWC}, deps)
			if calls != 1 || failOut.QueryBackend != queryBackendSIWC || !siwc.NeedsSignIn(failOut.QueryErr) {
				t.Fatalf("calls=%d backend=%q err=%v", calls, failOut.QueryBackend, failOut.QueryErr)
			}
		})
	}
}

func TestSessionStartSIWCCheck(t *testing.T) {
	dir := t.TempDir()
	siwcCfg := filepath.Join(dir, "siwc.json")
	writeViewFixture(t, siwcCfg, `{"default":{"scopes":["scope-a"],"queryBackend":"siwc"},"C:/Git/known":{},"C:/Git/off":{"autoMemory":false}}`)
	cliCfg := filepath.Join(dir, "cli.json")
	writeViewFixture(t, cliCfg, `{"default":{"scopes":["scope-a"],"queryBackend":"cli"},"C:/Git/known":{}}`)
	noScopesCfg := filepath.Join(dir, "noscope.json")
	writeViewFixture(t, noScopesCfg, `{"default":{"queryBackend":"siwc"}}`)
	noCred := filepath.Join(dir, "no-neo4j.txt")
	logPath := filepath.Join(dir, "hook.log")
	stateDir := filepath.Join(dir, "state")

	runCase := func(cfgPath, action, sessionID, stdin string, checkErr error) (string, hookLogEntry, sessionState, int) {
		t.Helper()
		calls := 0
		deps := sessionStartDeps{
			openStore: func(context.Context, string) (*store, func(), error) {
				return nil, nil, errors.New("store unavailable")
			},
			checkSIWC: func(ctx context.Context) error {
				calls++
				dl, ok := ctx.Deadline()
				if !ok || time.Until(dl) > sessionStartSIWCCheckTimeout {
					t.Errorf("checkSIWC context deadline ok=%v remaining=%v, want <= %v", ok, time.Until(dl), sessionStartSIWCCheckTimeout)
				}
				return checkErr
			},
		}
		var stdout, stderr bytes.Buffer
		runSessionStartHookWithDeps(action, hookOptions{
			configPath: cfgPath, credPath: noCred, logPath: logPath, stateDir: stateDir,
		}, strings.NewReader(stdin), &stdout, &stderr, deps)
		entry := readLastJSONLog(t, filepath.Join(dir, "logs", sessionID+".jsonl"))
		stPath, _ := resolveSessionStatePath(action == "agy-session-start", "", sessionID, stateDir)
		st, _ := loadSessionState(stPath)
		return stdout.String(), entry, st, calls
	}

	t.Setenv("CLAUDE_PROJECT_DIR", "")

	// Signed out on startup with unregistered dir combines both warnings and sets flag.
	out, entry, st, calls := runCase(siwcCfg, "claude-session-start", "s-comb", `{"session_id":"s-comb","cwd":"C:/Git/new-repo","source":"startup"}`, siwc.ErrSignedOut)
	var parsed hookContextOutput
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid output %q: %v", out, err)
	}
	if calls != 1 || !strings.Contains(parsed.SystemMessage, "C:/Git/new-repo") || !strings.Contains(parsed.SystemMessage, "로그인되어 있지 않습니다") || !strings.Contains(parsed.SystemMessage, "프롬프트만으로") || !strings.Contains(parsed.SystemMessage, "mem4j siwc login") || strings.Contains(parsed.SystemMessage, "SIWC query") || !st.SIWCAuthWarned || entry.SIWCCheckMs == nil || entry.SIWCCheckError == "" {
		t.Fatalf("combined startup: calls=%d msg=%q st=%+v entry=%+v", calls, parsed.SystemMessage, st, entry)
	}

	// Plan permission missing on resume warns in Codex too.
	out, entry, st, calls = runCase(siwcCfg, "codex-session-start", "s-resume", `{"session_id":"s-resume","cwd":"C:/Git/known","source":"resume"}`, siwc.ErrPlanUsageDisabled)
	if calls != 1 || !strings.Contains(out, "요금제 사용 권한이 없습니다") || !strings.Contains(out, "프롬프트만으로") || !strings.Contains(out, "mem4j siwc login") || strings.Contains(out, "SIWC query") || !st.SIWCAuthWarned || entry.SIWCCheckMs == nil {
		t.Fatalf("codex resume: calls=%d out=%q st=%+v entry=%+v", calls, out, st, entry)
	}

	// Temporary error logs only, does not warn, does not set flag.
	out, entry, st, calls = runCase(siwcCfg, "claude-session-start", "s-temp", `{"session_id":"s-temp","cwd":"C:/Git/known","source":"startup"}`, errors.New("network timeout"))
	if calls != 1 || strings.Contains(out, "mem4j siwc login") || st.SIWCAuthWarned || !strings.Contains(entry.SIWCCheckError, "network timeout") || entry.SIWCCheckMs == nil {
		t.Fatalf("temp error: calls=%d out=%q st=%+v entry=%+v", calls, out, st, entry)
	}

	// cli, compact, and autoMemory:false skip checkSIWC.
	_, entry, _, calls = runCase(cliCfg, "claude-session-start", "s-cli", `{"session_id":"s-cli","cwd":"C:/Git/known","source":"startup"}`, siwc.ErrSignedOut)
	if calls != 0 || entry.SIWCCheckMs != nil {
		t.Fatalf("cli must skip checkSIWC: calls=%d entry=%+v", calls, entry)
	}
	_, entry, _, calls = runCase(siwcCfg, "claude-session-start", "s-compact", `{"session_id":"s-compact","cwd":"C:/Git/known","source":"compact"}`, siwc.ErrSignedOut)
	if calls != 0 || entry.SIWCCheckMs != nil {
		t.Fatalf("compact must skip checkSIWC: calls=%d entry=%+v", calls, entry)
	}
	_, entry, _, calls = runCase(siwcCfg, "claude-session-start", "s-off", `{"session_id":"s-off","cwd":"C:/Git/off","source":"startup"}`, siwc.ErrSignedOut)
	if calls != 0 || entry.SIWCCheckMs != nil {
		t.Fatalf("autoMemory=false must skip checkSIWC: calls=%d entry=%+v", calls, entry)
	}

	// no_scopes still emits SIWC warning in agy and sets flag.
	out, entry, st, calls = runCase(noScopesCfg, "agy-session-start", "s-agy-noscope", `{"conversationId":"s-agy-noscope","workspacePaths":["C:/Git/new-repo"]}`, siwc.ErrSignedOut)
	if calls != 1 || !strings.Contains(out, "mem4j siwc login") || !strings.Contains(out, "이번 답변에서 사용자에게 한 줄로 알린다.") || !st.SIWCAuthWarned || entry.Status != "skipped" {
		t.Fatalf("agy no_scopes: calls=%d out=%q st=%+v entry=%+v", calls, out, st, entry)
	}

	// Write failure must not set SIWCAuthWarned.
	failStatePath, _ := resolveSessionStatePath(false, "", "s-write-fail", stateDir)
	runSessionStartHookWithDeps("claude-session-start", hookOptions{
		configPath: noScopesCfg, credPath: noCred, logPath: logPath, stateDir: stateDir,
	}, strings.NewReader(`{"session_id":"s-write-fail","cwd":"C:/Git/known","source":"startup"}`), failingWriter{}, &bytes.Buffer{}, sessionStartDeps{
		openStore: func(context.Context, string) (*store, func(), error) { return nil, nil, errors.New("unused") },
		checkSIWC: func(context.Context) error { return siwc.ErrSignedOut },
	})
	stFail, _ := loadSessionState(failStatePath)
	if stFail.SIWCAuthWarned {
		t.Fatal("write failure must not set SIWCAuthWarned")
	}
}

func TestPromptHookSIWCOncePerSessionAndClearOnSuccess(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["scope-a"],"queryBackend":"siwc"}}`)
	t.Setenv("CLAUDE_PROJECT_DIR", "")

	t.Run("claude and codex emit systemMessage once even with empty context", func(t *testing.T) {
		for _, action := range []string{"claude-user-prompt", "codex-user-prompt"} {
			t.Run(action, func(t *testing.T) {
				statePath := filepath.Join(dir, action+".json")
				_ = saveSessionState(statePath, sessionState{Scopes: []string{"scope-a"}})
				in := promptHookInput{prompt: "check this prompt", sessionID: action}

				runSync := func(qErr error) string {
					var stdout, stderr bytes.Buffer
					entry := hookLogEntry{Event: action, Status: "ok"}
					runSynchronousPromptHook(action, hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry, &stdout, &stderr,
						func(context.Context, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
							return promptRecallOutput{QueryBackend: queryBackendSIWC, QueryErr: qErr}, nil
						})
					return stdout.String()
				}

				out1 := runSync(siwc.ErrSignedOut)
				var parsed hookContextOutput
				if err := json.Unmarshal([]byte(out1), &parsed); err != nil {
					t.Fatalf("invalid json %q: %v", out1, err)
				}
				if !strings.Contains(parsed.SystemMessage, "mem4j siwc login") || parsed.HookSpecificOutput != nil {
					t.Fatalf("first warn = %q", out1)
				}
				if out2 := runSync(siwc.ErrSignedOut); out2 != "" {
					t.Fatalf("second warn must be suppressed, got %q", out2)
				}
				// Temporary error does not clear flag.
				if outTmp := runSync(errors.New("timeout")); outTmp != "" {
					t.Fatalf("temp err must not warn, got %q", outTmp)
				}
				if outStill := runSync(siwc.ErrSignedOut); outStill != "" {
					t.Fatalf("flag must remain set after temp err, got %q", outStill)
				}
				// Success clears flag so a later sign-out warns again.
				_ = runSync(nil)
				st, _ := loadSessionState(statePath)
				if st.SIWCAuthWarned {
					t.Fatal("success must clear SIWCAuthWarned")
				}
				outAgain := runSync(siwc.ErrPlanUsageDisabled)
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
			openStore: func(context.Context, string) (*store, func(), error) { return &store{}, func() {}, nil },
			recall: func(context.Context, *store, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
				return promptRecallOutput{QueryBackend: queryBackendSIWC, QueryErr: siwc.ErrSignedOut}, nil
			},
		}
		var stdout, stderr bytes.Buffer
		entry := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, promptHookInput{prompt: "first check", sessionID: "a1"}, statePath, &entry, &stdout, &stderr, deps)
		if strings.Contains(stdout.String(), "mem4j siwc login") {
			t.Fatalf("must suppress when session start already set flag: %s", stdout.String())
		}

		// Clear flag via success, then fail -> injects warning even with no memories.
		deps.recall = func(context.Context, *store, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
			return promptRecallOutput{QueryBackend: queryBackendSIWC}, nil
		}
		stdout.Reset()
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, promptHookInput{prompt: "second check", sessionID: "a1"}, statePath, &entry, &stdout, &stderr, deps)
		st, _ := loadSessionState(statePath)
		if st.SIWCAuthWarned {
			t.Fatal("agy success must clear SIWCAuthWarned")
		}

		deps.recall = func(context.Context, *store, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
			return promptRecallOutput{QueryBackend: queryBackendSIWC, QueryErr: siwc.ErrSignedOut}, nil
		}
		stdout.Reset()
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, promptHookInput{prompt: "third check", sessionID: "a1"}, statePath, &entry, &stdout, &stderr, deps)
		if !strings.Contains(stdout.String(), "mem4j siwc login") || !strings.Contains(stdout.String(), "이번 답변에서 사용자에게 한 줄로 알린다.") {
			t.Fatalf("agy warn output = %s", stdout.String())
		}
	})
}
