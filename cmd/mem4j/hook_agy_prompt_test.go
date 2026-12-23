package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/claudecli"
)

func TestScanAgyTranscriptTurns(t *testing.T) {
	longUser := strings.Repeat("u", maxTurnUserRunes) + "extra"
	longAnswer := "extra" + strings.Repeat("a", maxTurnAssistantRunes)
	lines := []string{
		agyUserInput(t, 0, "2026-12-24T00:00:00Z", "old prompt"),
		agyLine(t, map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "old answer"}),
		agyUserInput(t, 2, "2026-12-24T00:01:00Z", longUser),
		agyLine(t, map[string]any{"step_index": 3, "source": "MODEL", "type": "PLANNER_RESPONSE", "thinking": "secret", "tool_calls": []any{map[string]any{"name": "read_file"}}, "content": "first chunk"}),
		agyLine(t, map[string]any{"step_index": 4, "source": "SYSTEM_SDK", "type": "SYSTEM_MESSAGE", "content": "hook msg"}),
		agyLine(t, map[string]any{"step_index": 5, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": longAnswer}),
		agyLine(t, map[string]any{"step_index": 6, "source": "SYSTEM", "type": "USER_INPUT", "content": "system input"}),
		agyLine(t, map[string]any{"step_index": 7, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "after system input"}),
		agyUserInput(t, 8, "2026-12-24T00:02:00Z", "turn 3"),
		agyLine(t, map[string]any{"step_index": 9, "source": "SYSTEM", "type": "CHECKPOINT", "content": "compacted"}),
		agyLine(t, map[string]any{"step_index": 10, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "answer 3"}),
		agyUserInput(t, 11, "2026-12-24T00:03:00Z", "turn 4"),
		agyLine(t, map[string]any{"step_index": 12, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "answer 4"}),
		agyUserInput(t, 13, "2026-12-24T00:04:00Z", "current prompt"),
	}
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	userInputs, checkpoints, turns, err := scanAgyTranscript(path, "current prompt")
	if err != nil {
		t.Fatal(err)
	}
	if userInputs != 6 || checkpoints != 1 {
		t.Fatalf("counts = (userInputs=%d, checkpoints=%d), want (6, 1)", userInputs, checkpoints)
	}
	want := []claudecli.QueryTurn{
		{User: strings.Repeat("u", maxTurnUserRunes), Assistant: truncateTailRunes(strings.Repeat("a", maxTurnAssistantRunes)+"\nafter system input", maxTurnAssistantRunes)},
		{User: "turn 3", Assistant: "answer 3"},
		{User: "turn 4", Assistant: "answer 4"},
	}
	if !slices.Equal(turns, want) {
		t.Fatalf("turns = %+v\nwant %+v", turns, want)
	}

	// Same prompt text as a completed turn is preserved when current turn has not been written yet.
	completed := []string{
		agyUserInput(t, 0, "2026-12-24T00:00:00Z", "repeat prompt"),
		agyLine(t, map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "done"}),
	}
	if err := os.WriteFile(path, []byte(strings.Join(completed, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, turns2, err := scanAgyTranscript(path, "repeat prompt")
	if err != nil || len(turns2) != 1 || turns2[0].User != "repeat prompt" || turns2[0].Assistant != "done" {
		t.Fatalf("completed identical turn lost: turns=%+v err=%v", turns2, err)
	}
}

func TestAgyPromptHookRecallDedupCheckpointAndNoRetry(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["scope-a"]},"C:/Git/repo":{"entities":["repo-a"]}}`)
	statePath := filepath.Join(dir, "state.json")
	if err := saveSessionState(statePath, sessionState{
		Scopes:              []string{"scope-a"},
		KnownEntities:       []string{"repo-a"},
		InjectedKeys:        []string{"statement:old"},
		LastCheckpointCount: 1,
	}); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(dir, "transcript.jsonl")
	writeViewFixture(t, transcript, strings.Join([]string{
		agyUserInput(t, 0, "2026-12-24T00:00:00Z", "prev prompt"),
		agyLine(t, map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "prev answer"}),
		agyLine(t, map[string]any{"step_index": 2, "source": "SYSTEM", "type": "CHECKPOINT"}),
		agyUserInput(t, 3, "2026-12-24T00:01:00Z", "check recall"),
	}, "\n")+"\n")

	in := promptHookInput{
		prompt:         "check recall",
		workDirs:       []string{"C:/Git/repo"},
		sessionID:      "conv-1",
		rootSessionID:  "conv-1",
		transcriptPath: transcript,
	}

	var gotInput promptRecallInput
	recallCalls := 0
	deps := agyPromptDeps{
		openStore: func(context.Context, string) (*store, func(), error) { return &store{}, func() {}, nil },
		fetchSession: func(context.Context, *store, []string, []string, sessionEntityState, string) (string, []string, []string, error, error) {
			t.Fatal("unexpected session reload when checkpoint count unchanged")
			return "", nil, nil, nil, nil
		},
		recall: func(ctx context.Context, _ *store, _ hookOptions, action string, rin promptRecallInput) (promptRecallOutput, error) {
			recallCalls++
			if _, ok := ctx.Deadline(); !ok || action != "agy-pre-invocation" {
				t.Fatalf("unexpected recall ctx deadline or action=%q", action)
			}
			gotInput = rin
			return promptRecallOutput{
				Reminders:     []Reminder{{Key: "r1", Body: "rem body"}},
				Statements:    []Statement{{Key: "s1", Body: "stmt body"}},
				KnownEntities: []string{"repo-a", "repo-b"},
			}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	entry := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
	runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry, &stdout, &stderr, deps)

	if recallCalls != 1 || !slices.Equal(gotInput.InjectedKeys, []string{"statement:old"}) || len(gotInput.RecentTurns) != 1 || gotInput.RecentTurns[0].Assistant != "prev answer" || !slices.Equal(gotInput.DefaultEntities, []string{"repo-a"}) {
		t.Fatalf("recall input = %+v, calls=%d", gotInput, recallCalls)
	}
	var out agyInjectOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || len(out.InjectSteps) != 1 || out.InjectSteps[0].SystemMessage == nil || !strings.Contains(out.InjectSteps[0].SystemMessage.SystemMessage, "stmt body") {
		t.Fatalf("stdout = %s, err=%v", stdout.String(), err)
	}
	st, _ := loadSessionState(statePath)
	if st.Turn.Index != 1 || !slices.Equal(st.KnownEntities, []string{"repo-a", "repo-b"}) || !slices.Equal(st.InjectedKeys, []string{"statement:old", "reminder:r1", "statement:s1"}) {
		t.Fatalf("state after recall = %+v", st)
	}

	// Same turn again is skipped as duplicate_turn without calling recall.
	stdout.Reset()
	entry2 := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
	runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry2, &stdout, &stderr, deps)
	if entry2.Status != "skipped" || entry2.Reason != "duplicate_turn" || recallCalls != 1 {
		t.Fatalf("duplicate turn = %+v, calls=%d", entry2, recallCalls)
	}

	// New checkpoint clears InjectedKeys before recall and restores session context first.
	writeViewFixture(t, transcript, strings.Join([]string{
		agyUserInput(t, 0, "2026-12-24T00:00:00Z", "prev prompt"),
		agyLine(t, map[string]any{"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "prev answer"}),
		agyLine(t, map[string]any{"step_index": 2, "source": "SYSTEM", "type": "CHECKPOINT"}),
		agyLine(t, map[string]any{"step_index": 3, "source": "SYSTEM", "type": "CHECKPOINT"}),
		agyUserInput(t, 4, "2026-12-24T00:02:00Z", "after compact"),
	}, "\n")+"\n")
	in.prompt = "after compact"
	deps.fetchSession = func(context.Context, *store, []string, []string, sessionEntityState, string) (string, []string, []string, error, error) {
		return "session restored", nil, []string{"repo-a"}, nil, nil
	}
	stdout.Reset()
	entry3 := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
	runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry3, &stdout, &stderr, deps)
	if len(gotInput.InjectedKeys) != 0 {
		t.Fatalf("expected InjectedKeys cleared on checkpoint before recall, got %v", gotInput.InjectedKeys)
	}
	var cpOut agyInjectOutput
	if err := json.Unmarshal(stdout.Bytes(), &cpOut); err != nil || len(cpOut.InjectSteps) != 2 ||
		cpOut.InjectSteps[0].SystemMessage.SystemMessage != "session restored" ||
		!strings.Contains(cpOut.InjectSteps[1].SystemMessage.SystemMessage, "stmt body") {
		t.Fatalf("checkpoint output = %s, err=%v", stdout.String(), err)
	}
	stAfterCP, _ := loadSessionState(statePath)
	if stAfterCP.LastCheckpointCount != 2 || stAfterCP.Turn.Index != 2 {
		t.Fatalf("state after checkpoint = %+v", stAfterCP)
	}

	// Failed recall still records LastTurnKey so next model call in same turn does not retry.
	in.prompt = "fail once"
	failCalls := 0
	deps.recall = func(context.Context, *store, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
		failCalls++
		return promptRecallOutput{}, errors.New("embed down")
	}
	stdout.Reset()
	entry4 := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
	runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry4, &stdout, &stderr, deps)
	if entry4.Status != "error" || !strings.Contains(entry4.Error, "embed down") || strings.TrimSpace(stdout.String()) != "{}" {
		t.Fatalf("failed recall = %+v stdout=%q", entry4, stdout.String())
	}
	stdout.Reset()
	entry5 := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
	runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry5, &stdout, &stderr, deps)
	if entry5.Status != "skipped" || entry5.Reason != "duplicate_turn" || failCalls != 1 {
		t.Fatalf("expected no retry in same turn: entry=%+v failCalls=%d", entry5, failCalls)
	}
}

func TestAgyPromptHookPartialFailuresAndUnreadableTranscript(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["scope-a"]}}`)
	transcript := filepath.Join(dir, "transcript.jsonl")
	writeViewFixture(t, transcript, agyLine(t, map[string]any{"step_index": 0, "source": "SYSTEM", "type": "CHECKPOINT"})+"\n")

	t.Run("session reload failure keeps recall result and does not advance checkpoint", func(t *testing.T) {
		statePath := filepath.Join(dir, "s1.json")
		_ = saveSessionState(statePath, sessionState{Scopes: []string{"scope-a"}, LastCheckpointCount: 0})
		deps := agyPromptDeps{
			openStore: func(context.Context, string) (*store, func(), error) { return &store{}, func() {}, nil },
			fetchSession: func(context.Context, *store, []string, []string, sessionEntityState, string) (string, []string, []string, error, error) {
				return "", nil, nil, nil, errors.New("session fetch failed")
			},
			recall: func(context.Context, *store, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
				return promptRecallOutput{Reminders: []Reminder{{Key: "r1", Body: "recall survives"}}}, nil
			},
		}
		var stdout, stderr bytes.Buffer
		entry := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, promptHookInput{
			prompt: "check partial", sessionID: "c1", transcriptPath: transcript,
		}, statePath, &entry, &stdout, &stderr, deps)

		st, _ := loadSessionState(statePath)
		if st.LastCheckpointCount != 0 {
			t.Fatalf("checkpoint advanced after session failure: %d", st.LastCheckpointCount)
		}
		if entry.Status != "error" || !strings.Contains(entry.Error, "session fetch failed") {
			t.Fatalf("expected session error logged, got %+v", entry)
		}
		if !strings.Contains(stdout.String(), "recall survives") {
			t.Fatalf("recall result dropped: %s", stdout.String())
		}
	})

	t.Run("recall failure keeps session reload and advances checkpoint", func(t *testing.T) {
		statePath := filepath.Join(dir, "s2.json")
		_ = saveSessionState(statePath, sessionState{Scopes: []string{"scope-a"}, LastCheckpointCount: 0})
		deps := agyPromptDeps{
			openStore: func(context.Context, string) (*store, func(), error) { return &store{}, func() {}, nil },
			fetchSession: func(context.Context, *store, []string, []string, sessionEntityState, string) (string, []string, []string, error, error) {
				return "session survives", nil, []string{"repo-a"}, nil, nil
			},
			recall: func(context.Context, *store, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
				return promptRecallOutput{}, errors.New("recall failed")
			},
		}
		var stdout, stderr bytes.Buffer
		entry := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, promptHookInput{
			prompt: "check partial", sessionID: "c2", transcriptPath: transcript,
		}, statePath, &entry, &stdout, &stderr, deps)

		st, _ := loadSessionState(statePath)
		if st.LastCheckpointCount != 1 || !slices.Equal(st.KnownEntities, []string{"repo-a"}) {
			t.Fatalf("state after session success = %+v", st)
		}
		if entry.Status != "error" || !strings.Contains(entry.Error, "recall failed") {
			t.Fatalf("expected recall error logged, got %+v", entry)
		}
		if !strings.Contains(stdout.String(), "session survives") {
			t.Fatalf("session context dropped: %s", stdout.String())
		}
	})

	t.Run("unreadable transcript logs error and continues recall without turns", func(t *testing.T) {
		statePath := filepath.Join(dir, "s3.json")
		_ = saveSessionState(statePath, sessionState{Scopes: []string{"scope-a"}})
		var seenTurns int
		deps := agyPromptDeps{
			openStore: func(context.Context, string) (*store, func(), error) { return &store{}, func() {}, nil },
			recall: func(_ context.Context, _ *store, _ hookOptions, _ string, rin promptRecallInput) (promptRecallOutput, error) {
				seenTurns = len(rin.RecentTurns)
				return promptRecallOutput{Reminders: []Reminder{{Key: "r1", Body: "still ran"}}}, nil
			},
		}
		var stdout, stderr bytes.Buffer
		entry := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, promptHookInput{
			prompt: "check missing transcript", sessionID: "c3", transcriptPath: filepath.Join(dir, "missing.jsonl"),
		}, statePath, &entry, &stdout, &stderr, deps)

		if seenTurns != 0 || !strings.Contains(entry.Error, "read transcript turns") || !strings.Contains(stdout.String(), "still ran") {
			t.Fatalf("seenTurns=%d entry=%+v stdout=%s", seenTurns, entry, stdout.String())
		}
	})
}

func TestAgyPromptHookSubagentSkipAndCheckpointReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["scope-a"]}}`)
	statePath := filepath.Join(dir, "sub.json")
	_ = saveSessionState(statePath, sessionState{Scopes: []string{"scope-a"}, Turn: turnState{Index: 2}})

	in := promptHookInput{
		prompt:        "subagent task",
		sessionID:     "child-1",
		rootSessionID: "root-1",
	}
	deps := agyPromptDeps{
		openStore: func(context.Context, string) (*store, func(), error) { return &store{}, func() {}, nil },
		fetchSession: func(context.Context, *store, []string, []string, sessionEntityState, string) (string, []string, []string, error, error) {
			return "subagent session restored", nil, nil, nil, nil
		},
		recall: func(context.Context, *store, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
			t.Fatal("recall must not run for subagent")
			return promptRecallOutput{}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	entry := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
	runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry, &stdout, &stderr, deps)
	if entry.Status != "skipped" || entry.Reason != nonUserPromptReasonSubagent || entry.Turn != 2 || strings.TrimSpace(stdout.String()) != "{}" {
		t.Fatalf("subagent skip = %+v stdout=%q", entry, stdout.String())
	}

	transcript := filepath.Join(dir, "sub-transcript.jsonl")
	writeViewFixture(t, transcript, agyLine(t, map[string]any{"step_index": 0, "source": "SYSTEM", "type": "CHECKPOINT"})+"\n")
	in.transcriptPath = transcript
	stdout.Reset()
	entry2 := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
	runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry2, &stdout, &stderr, deps)
	if entry2.Status != "ok" || entry2.Reason != nonUserPromptReasonSubagent || !strings.Contains(stdout.String(), "subagent session restored") {
		t.Fatalf("subagent checkpoint reload = %+v stdout=%q", entry2, stdout.String())
	}
	st, _ := loadSessionState(statePath)
	if st.LastCheckpointCount != 1 || st.Turn.Index != 2 || st.LastTurnKey != "" {
		t.Fatalf("subagent state after reload = %+v", st)
	}
}

func TestAgyPromptHookSameTurnCheckpointSkipsRecallAndRetriesReloadOnly(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeViewFixture(t, cfgPath, `{"default":{"scopes":["scope-a"]}}`)
	transcript := filepath.Join(dir, "transcript.jsonl")
	writeViewFixture(t, transcript, strings.Join([]string{
		agyUserInput(t, 0, "2026-12-24T00:00:00Z", "check mid turn"),
		agyLine(t, map[string]any{"step_index": 1, "source": "SYSTEM", "type": "CHECKPOINT"}),
	}, "\n")+"\n")

	in := promptHookInput{
		prompt:         "check mid turn",
		sessionID:      "conv-mid",
		rootSessionID:  "conv-mid",
		transcriptPath: transcript,
	}

	t.Run("same-turn checkpoint restores session without calling recall or bumping turn", func(t *testing.T) {
		statePath := filepath.Join(dir, "mid-ok.json")
		turnKey := agyTurnKeyFromCount(1, true, "check mid turn")
		_ = saveSessionState(statePath, sessionState{
			Scopes:              []string{"scope-a"},
			InjectedKeys:        []string{"statement:old"},
			Turn:                turnState{Index: 3, Prompt: "check mid turn"},
			LastTurnKey:         turnKey,
			LastCheckpointCount: 0,
		})
		reloadCalls := 0
		deps := agyPromptDeps{
			openStore: func(context.Context, string) (*store, func(), error) { return &store{}, func() {}, nil },
			fetchSession: func(context.Context, *store, []string, []string, sessionEntityState, string) (string, []string, []string, error, error) {
				reloadCalls++
				return "session restored", nil, []string{"repo-a"}, nil, nil
			},
			recall: func(context.Context, *store, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
				t.Fatal("recall must not run on same-turn checkpoint")
				return promptRecallOutput{}, nil
			},
		}
		var stdout, stderr bytes.Buffer
		entry := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
		runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry, &stdout, &stderr, deps)

		if reloadCalls != 1 || entry.Status != "ok" || entry.Turn != 3 || !strings.Contains(stdout.String(), "session restored") {
			t.Fatalf("reloadCalls=%d entry=%+v stdout=%s", reloadCalls, entry, stdout.String())
		}
		st, _ := loadSessionState(statePath)
		if st.Turn.Index != 3 || st.LastCheckpointCount != 1 || len(st.InjectedKeys) != 0 || !slices.Equal(st.KnownEntities, []string{"repo-a"}) {
			t.Fatalf("unexpected state: %+v", st)
		}
	})

	t.Run("repeated reload failure in one turn calls recall at most once", func(t *testing.T) {
		statePath := filepath.Join(dir, "mid-fail.json")
		_ = saveSessionState(statePath, sessionState{
			Scopes:              []string{"scope-a"},
			InjectedKeys:        []string{"statement:old"},
			LastCheckpointCount: 0,
		})
		reloadCalls, recallCalls := 0, 0
		deps := agyPromptDeps{
			openStore: func(context.Context, string) (*store, func(), error) { return &store{}, func() {}, nil },
			fetchSession: func(context.Context, *store, []string, []string, sessionEntityState, string) (string, []string, []string, error, error) {
				reloadCalls++
				if reloadCalls < 3 {
					return "", nil, nil, nil, errors.New("reload failed")
				}
				return "session recovered", nil, nil, nil, nil
			},
			recall: func(context.Context, *store, hookOptions, string, promptRecallInput) (promptRecallOutput, error) {
				recallCalls++
				return promptRecallOutput{Reminders: []Reminder{{Key: "r1", Body: "recalled once"}}}, nil
			},
		}

		for i := range 3 {
			var stdout, stderr bytes.Buffer
			entry := hookLogEntry{Event: "agy-pre-invocation", Status: "ok"}
			runAgyPromptHook(hookOptions{configPath: cfgPath, threshold: 0.75, limit: 5}, in, statePath, &entry, &stdout, &stderr, deps)
			st, _ := loadSessionState(statePath)
			if i == 0 {
				if entry.Status != "error" || !strings.Contains(stdout.String(), "recalled once") || st.LastCheckpointCount != 0 || st.Turn.Index != 1 {
					t.Fatalf("call 1: entry=%+v st=%+v stdout=%s", entry, st, stdout.String())
				}
			} else if i == 1 {
				if entry.Status != "error" || strings.TrimSpace(stdout.String()) != "{}" || st.LastCheckpointCount != 0 || st.Turn.Index != 1 || len(st.InjectedKeys) != 0 {
					t.Fatalf("call 2: entry=%+v st=%+v stdout=%s", entry, st, stdout.String())
				}
			} else {
				if entry.Status != "ok" || !strings.Contains(stdout.String(), "session recovered") || st.LastCheckpointCount != 1 || st.Turn.Index != 1 || len(st.InjectedKeys) != 0 {
					t.Fatalf("call 3: entry=%+v st=%+v stdout=%s", entry, st, stdout.String())
				}
			}
		}
		if reloadCalls != 3 || recallCalls != 1 {
			t.Fatalf("reloadCalls=%d recallCalls=%d, want 3 and 1", reloadCalls, recallCalls)
		}
	})
}
