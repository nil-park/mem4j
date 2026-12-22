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

func TestResolveConfiguredScopeSetsExclusionRules(t *testing.T) {
	t.Run("exact directory match excludes base scope and ignores subdirs", func(t *testing.T) {
		cfg := hookConfig{
			Default: dirConfig{Scopes: []string{"박광석", "kwang@NilPark-A520M-K"}},
			Dirs: map[string]dirConfig{
				"C:/Git":       {Scopes: []string{"-박광석"}},
				"C:/Git/mem4j": {Scopes: []string{"mem4j 리포지토리"}},
			},
		}
		addRoot, exclRoot := resolveConfiguredScopeSets(cfg, []string{`C:\Git`})
		if !slices.Equal(addRoot, []string{"kwang@NilPark-A520M-K"}) || !slices.Equal(exclRoot, []string{"박광석"}) {
			t.Fatalf("root = (%v, %v)", addRoot, exclRoot)
		}
		addOther, exclOther := resolveConfiguredScopeSets(cfg, []string{`C:\Git\other`})
		if !slices.Equal(addOther, []string{"kwang@NilPark-A520M-K", "박광석"}) || len(exclOther) != 0 {
			t.Fatalf("other subdir = (%v, %v)", addOther, exclOther)
		}
		addChild, exclChild := resolveConfiguredScopeSets(cfg, []string{`C:\Git\mem4j`})
		if !slices.Equal(addChild, []string{"kwang@NilPark-A520M-K", "mem4j 리포지토리", "박광석"}) || len(exclChild) != 0 {
			t.Fatalf("child = (%v, %v)", addChild, exclChild)
		}
		addSub, exclSub := resolveConfiguredScopeSets(cfg, []string{`C:\Git\mem4j\cmd`})
		if !slices.Equal(addSub, []string{"kwang@NilPark-A520M-K", "박광석"}) || len(exclSub) != 0 {
			t.Fatalf("grandchild subdir = (%v, %v)", addSub, exclSub)
		}
	})

	t.Run("order within same array", func(t *testing.T) {
		cfgExcludeLast := hookConfig{
			Dirs: map[string]dirConfig{"C:/Git/a": {Scopes: []string{"x", "-x"}}},
		}
		add, excl := resolveConfiguredScopeSets(cfgExcludeLast, []string{"C:/Git/a"})
		if len(add) != 0 || !slices.Equal(excl, []string{"x"}) {
			t.Fatalf("[x, -x] = (%v, %v)", add, excl)
		}
		cfgAddLast := hookConfig{
			Dirs: map[string]dirConfig{"C:/Git/a": {Scopes: []string{"-x", "x"}}},
		}
		add2, excl2 := resolveConfiguredScopeSets(cfgAddLast, []string{"C:/Git/a"})
		if !slices.Equal(add2, []string{"x"}) || len(excl2) != 0 {
			t.Fatalf("[-x, x] = (%v, %v)", add2, excl2)
		}
	})

	t.Run("multi-root unions adds and excludes", func(t *testing.T) {
		cfg := hookConfig{
			Default: dirConfig{Scopes: []string{"박광석", "kwang@NilPark-A520M-K"}},
			Dirs: map[string]dirConfig{
				"C:/Git/legal": {Scopes: []string{"-박광석", "법률"}},
				"C:/Git/mem4j": {Scopes: []string{"mem4j 리포지토리"}},
			},
		}
		add, excl := resolveConfiguredScopeSets(cfg, []string{"C:/Git/legal", "C:/Git/mem4j"})
		wantAdd := []string{"kwang@NilPark-A520M-K", "mem4j 리포지토리", "박광석", "법률"}
		if !slices.Equal(add, wantAdd) || !slices.Equal(excl, []string{"박광석"}) {
			t.Fatalf("multi-root = (%v, %v)", add, excl)
		}
		st := sessionState{Scopes: add, ExcludedScopes: excl}
		if got := st.activeScopes(nil); !slices.Equal(got, []string{"kwang@NilPark-A520M-K", "mem4j 리포지토리", "법률"}) {
			t.Fatalf("multi-root active = %v", got)
		}
	})

	t.Run("empty workDirs evaluates base scopes including exclusions", func(t *testing.T) {
		cfg := hookConfig{
			Default: dirConfig{Scopes: []string{"박광석", "kwang@NilPark-A520M-K", "-박광석"}},
		}
		add, excl := resolveConfiguredScopeSets(cfg, nil)
		if !slices.Equal(add, []string{"kwang@NilPark-A520M-K"}) || !slices.Equal(excl, []string{"박광석"}) {
			t.Fatalf("empty workDirs = (%v, %v)", add, excl)
		}
	})

	t.Run("whitespace and empty entries", func(t *testing.T) {
		cfg := hookConfig{
			Default: dirConfig{Scopes: []string{"박광석", "   ", "-", "-   ", "- 박광석"}},
		}
		add, excl := resolveConfiguredScopeSets(cfg, nil)
		if len(add) != 0 || !slices.Equal(excl, []string{"박광석"}) {
			t.Fatalf("whitespace entries = (%v, %v)", add, excl)
		}
	})
}

func TestAgySessionStartPersistsExcludedScopesWhenEmpty(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석"]},"C:/Git/legal":{"scopes":["-박광석"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	brainDir := filepath.Join(dir, "brain", "c-empty")
	statePath, err := resolveSessionStatePath(true, brainDir, "c-empty", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveSessionState(statePath, sessionState{Scopes: []string{"박광석"}}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	in := `{"conversationId":"c-empty","artifactDirectoryPath":` + mustJSON(t, brainDir) + `,"workspacePaths":["C:/Git/legal"]}`
	if err := run([]string{"hook", "agy-session-start", "-config", cfgPath, "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatalf("agy-session-start: %v", err)
	}
	st, err := loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.ExcludedScopes, []string{"박광석"}) || len(st.activeScopes(nil)) != 0 {
		t.Fatalf("state = %+v, want excluded=[박광석] active=[]", st)
	}
	entry := readLastJSONLog(t, filepath.Join(dir, "logs", "c-empty.jsonl"))
	if entry.Status != "skipped" || entry.Reason != "no_scopes" {
		t.Fatalf("log = %+v, want skipped/no_scopes", entry)
	}
}

func TestPromptHooksReloadExcludedAndKeepScopes(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfgBody := `{"default":{"scopes":["박광석","kwang@NilPark-A520M-K"]},"C:/Git/legal":{"scopes":["-박광석"]}}`
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, "scratch")
	statePath, err := resolveSessionStatePath(false, scratchDir, "s-cwd", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveSessionState(statePath, sessionState{Scopes: []string{"박광석", "kwang@NilPark-A520M-K"}}); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "hook.log")

	runClaudePrompt := func(cwd, prompt string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		in := `{"session_id":"s-cwd","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":` + mustJSON(t, cwd) + `,"prompt":` + mustJSON(t, prompt) + `}`
		if err := run([]string{"hook", "claude-user-prompt", "-config", cfgPath, "-log", logPath}, strings.NewReader(in), &stdout, &stderr); err != nil {
			t.Fatalf("claude-user-prompt: %v", err)
		}
	}
	runClaudePrompt("C:/Git/legal", "응")
	st, err := loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Scopes, []string{"kwang@NilPark-A520M-K", "박광석"}) || !slices.Equal(st.ExcludedScopes, []string{"박광석"}) {
		t.Fatalf("after legal config: state = %+v", st)
	}
	entry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-cwd.jsonl"))
	if !slices.Equal(entry.ActiveScopes, []string{"kwang@NilPark-A520M-K"}) || entry.Reason != "short_prompt" {
		t.Fatalf("after legal config log = %+v", entry)
	}

	// Updating config for the same directory restores recall without losing base scope or persisting added scopes.
	updatedCfg := `{"default":{"scopes":["박광석","kwang@NilPark-A520M-K"]},"C:/Git/legal":{"scopes":["other repo"]}}`
	if err := os.WriteFile(cfgPath, []byte(updatedCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	runClaudePrompt("C:/Git/legal", "응")
	st, err = loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(st.Scopes, "other repo") || len(st.ExcludedScopes) != 0 {
		t.Fatalf("claude-user-prompt must not persist cfgAdd and must clear excludedScopes: %+v", st)
	}
	if _, active, _, err := applyInstructionRecallScopes(st, nil); err != nil || !slices.Contains(active, "박광석") {
		t.Fatalf("restored recall = (%v, %v)", active, err)
	}

	// Empty state path still resolves config scopes for claude-user-prompt.
	emptyCfg := `{"default":{"scopes":["박광석","kwang@NilPark-A520M-K"]},"C:/Git/legal":{"scopes":["-박광석"]}}`
	if err := os.WriteFile(cfgPath, []byte(emptyCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyLog := filepath.Join(dir, "empty-state.log")
	var stdout, stderr bytes.Buffer
	if err := run([]string{"hook", "claude-user-prompt", "-config", cfgPath, "-log", emptyLog}, strings.NewReader(`{"cwd":"C:/Git/legal","prompt":"응"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	emptyEntry := readLastJSONLog(t, emptyLog)
	if !slices.Equal(emptyEntry.ActiveScopes, []string{"kwang@NilPark-A520M-K"}) {
		t.Fatalf("empty state path activeScopes = %v", emptyEntry.ActiveScopes)
	}
}

func TestClaudeShortPromptMissingConfigKeepsExcludedScopes(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	scratchDir := filepath.Join(dir, "scratch")
	logPath := filepath.Join(dir, "hook.log")
	missingCfg := filepath.Join(dir, "missing.json")
	missingState, _ := resolveSessionStatePath(false, scratchDir, "s-miss", "")
	if err := saveSessionState(missingState, sessionState{Scopes: []string{"박광석", "kwang@NilPark-A520M-K"}, ExcludedScopes: []string{"박광석"}}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	in := `{"session_id":"s-miss","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"prompt":"응"}`
	if err := run([]string{"hook", "claude-user-prompt", "-config", missingCfg, "-log", logPath}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatalf("claude-user-prompt missing config: %v", err)
	}
	stMiss, _ := loadSessionState(missingState)
	if !slices.Equal(stMiss.ExcludedScopes, []string{"박광석"}) {
		t.Fatalf("claude lost excludedScopes on missing config: %+v", stMiss)
	}
	missEntry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-miss.jsonl"))
	if missEntry.Status != "skipped" || missEntry.Reason != "short_prompt" {
		t.Fatalf("missing config claude entry = %+v, want skipped/short_prompt", missEntry)
	}
}

func TestClaudePromptLockFallbackAppliesExcludedScopes(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	origWait := stateLockMaxWait
	stateLockMaxWait = 40 * time.Millisecond
	t.Cleanup(func() { stateLockMaxWait = origWait })

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석","kwang@NilPark-A520M-K"]},"C:/Git/legal":{"scopes":["-박광석"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, "scratch")
	statePath, _ := resolveSessionStatePath(false, scratchDir, "s-lock", "")
	if err := saveSessionState(statePath, sessionState{Scopes: []string{"박광석", "kwang@NilPark-A520M-K"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath+".lock", []byte("99999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	in := `{"session_id":"s-lock","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":"C:/Git/legal","prompt":"응"}`
	if err := run([]string{"hook", "claude-user-prompt", "-config", cfgPath, "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	entry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-lock.jsonl"))
	if !slices.Equal(entry.ActiveScopes, []string{"kwang@NilPark-A520M-K"}) {
		t.Fatalf("claude prompt lock fallback activeScopes = %v", entry.ActiveScopes)
	}
}

func TestSessionStartMergesAndExcludesScopesBeforeStoreConnect(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석","kwang@NilPark-A520M-K"]},"C:/Git/legal":{"scopes":["-박광석","법률"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, "scratch")
	statePath, _ := resolveSessionStatePath(false, scratchDir, "s-merge", "")
	if err := saveSessionState(statePath, sessionState{Scopes: []string{"박광석"}}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	in := `{"session_id":"s-merge","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":"C:/Git/legal","source":"startup"}`
	if err := run([]string{"hook", "claude-session-start", "-config", cfgPath, "-credentials", filepath.Join(dir, "no-neo4j.txt"), "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatalf("claude-session-start: %v", err)
	}
	st, err := loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Scopes, []string{"kwang@NilPark-A520M-K", "박광석", "법률"}) || !slices.Equal(st.ExcludedScopes, []string{"박광석"}) {
		t.Fatalf("saved state = %+v", st)
	}
	entry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-merge.jsonl"))
	if !slices.Equal(entry.ActiveScopes, []string{"kwang@NilPark-A520M-K", "법률"}) {
		t.Fatalf("session start activeScopes = %v", entry.ActiveScopes)
	}
}

func TestShortPromptConfigErrorKeepsExcludedScopesAndErrorStatus(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	badCfg := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badCfg, []byte(`{invalid`), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "hook.log")

	// Claude Code short prompt.
	scratchDir := filepath.Join(dir, "scratch")
	claudeState, _ := resolveSessionStatePath(false, scratchDir, "s-err", "")
	if err := saveSessionState(claudeState, sessionState{Scopes: []string{"박광석", "kwang@NilPark-A520M-K"}, ExcludedScopes: []string{"박광석"}}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	inClaude := `{"session_id":"s-err","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"prompt":"응"}`
	if err := run([]string{"hook", "claude-user-prompt", "-config", badCfg, "-log", logPath}, strings.NewReader(inClaude), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	stClaude, _ := loadSessionState(claudeState)
	if !slices.Equal(stClaude.ExcludedScopes, []string{"박광석"}) {
		t.Fatalf("claude lost excludedScopes on bad config: %+v", stClaude)
	}
	claudeEntry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-err.jsonl"))
	if claudeEntry.Status != "error" || claudeEntry.Reason != "short_prompt" {
		t.Fatalf("claude entry = %+v, want error/short_prompt", claudeEntry)
	}

	// agy short prompt.
	brainDir := filepath.Join(dir, "brain", "c-err")
	agyState, _ := resolveSessionStatePath(true, brainDir, "c-err", "")
	if err := saveSessionState(agyState, sessionState{Scopes: []string{"박광석", "kwang@NilPark-A520M-K"}, ExcludedScopes: []string{"박광석"}}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	inAgy := `{"conversationId":"c-err","artifactDirectoryPath":` + mustJSON(t, brainDir) + `,"lastUserInput":"ping"}`
	if err := run([]string{"hook", "agy-pre-invocation", "-config", badCfg, "-log", logPath}, strings.NewReader(inAgy), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	stAgy, _ := loadSessionState(agyState)
	if !slices.Equal(stAgy.ExcludedScopes, []string{"박광석"}) {
		t.Fatalf("agy lost excludedScopes on bad config: %+v", stAgy)
	}
	agyEntry := readLastJSONLog(t, filepath.Join(dir, "logs", "c-err.jsonl"))
	if agyEntry.Status != "error" || agyEntry.Reason != "short_prompt" || !slices.Equal(agyEntry.ActiveScopes, []string{"kwang@NilPark-A520M-K"}) {
		t.Fatalf("agy entry = %+v, want error/short_prompt active=[kwang@NilPark-A520M-K]", agyEntry)
	}
}

func TestAgyShortPromptUpdatesExcludedScopes(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석","kwang@NilPark-A520M-K"]},"C:/Git/legal":{"scopes":["-박광석"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	brainDir := filepath.Join(dir, "brain", "c-short")
	statePath, _ := resolveSessionStatePath(true, brainDir, "c-short", "")
	if err := saveSessionState(statePath, sessionState{Scopes: []string{"박광석", "kwang@NilPark-A520M-K"}}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	in := `{"conversationId":"c-short","artifactDirectoryPath":` + mustJSON(t, brainDir) + `,"workspacePaths":["C:/Git/legal"],"lastUserInput":"응"}`
	if err := run([]string{"hook", "agy-pre-invocation", "-config", cfgPath, "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	st, err := loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.ExcludedScopes, []string{"박광석"}) || !slices.Equal(st.activeScopes(nil), []string{"kwang@NilPark-A520M-K"}) {
		t.Fatalf("agy short prompt state = %+v", st)
	}
}

func TestSessionStartLockFallbackAppliesExcludedScopes(t *testing.T) {
	origWait := stateLockMaxWait
	stateLockMaxWait = 40 * time.Millisecond
	t.Cleanup(func() { stateLockMaxWait = origWait })

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석"]},"C:/Git/legal":{"scopes":["-박광석"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(dir, "state")
	statePath, _ := resolveSessionStatePath(false, "", "x-lock", stateDir)
	if err := saveSessionState(statePath, sessionState{Scopes: []string{"박광석"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath+".lock", []byte("99999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	in := `{"session_id":"x-lock","cwd":"C:/Git/legal","source":"startup"}`
	if err := run([]string{"hook", "codex-session-start", "-config", cfgPath, "-state-dir", stateDir, "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	entry := readLastJSONLog(t, filepath.Join(dir, "logs", "x-lock.jsonl"))
	if entry.Reason != "no_scopes" || len(entry.ActiveScopes) != 0 {
		t.Fatalf("codex lock fallback entry = %+v, want no_scopes", entry)
	}
}

func TestFilterExcludedScopesAndAsyncDrainScopes(t *testing.T) {
	got := filterExcludedScopes(
		[]Scope{{Name: "박광석"}, {Name: "문서 작성"}},
		[]string{"박광석"},
	)
	if len(got) != 1 || got[0].Name != "문서 작성" {
		t.Fatalf("filterExcludedScopes = %+v", got)
	}

	out := planAsyncQueueDrain(
		[]asyncRecallResult{{Turn: 2, Query: "q", Statements: []Statement{{Key: "s1", Body: "b"}}}},
		sessionState{Scopes: []string{"박광석", "kwang@NilPark-A520M-K"}, ExcludedScopes: []string{"박광석"}, Turn: turnState{Index: 2}},
	)
	if len(out.blocks) != 1 || !slices.Equal(out.blocks[0].scopes, []string{"kwang@NilPark-A520M-K"}) {
		t.Fatalf("async drain scopes = %+v", out.blocks)
	}
}

func TestScopeAndInstructionRecallExclusionValidation(t *testing.T) {
	if _, err := parseScopeCreate([]string{"-name", "-foo", "-description", "d"}); err == nil {
		t.Fatal("expected scope create to reject -foo")
	}
	if _, err := parseScopeCreate([]string{"-name", " -foo", "-description", "d"}); err == nil {
		t.Fatal("expected scope create to reject leading-space -foo")
	}
	if _, err := parseInstructionRecall([]string{"-state", "s.json", "-scope", "-박광석"}); err == nil {
		t.Fatal("expected instruction recall to reject -박광석")
	}
	if _, err := parseInstructionRecall([]string{"-scope", "박광석"}); err != nil {
		t.Fatalf("instruction recall without -state should parse: %v", err)
	}

	st := sessionState{Scopes: []string{"kwang@NilPark-A520M-K"}, ExcludedScopes: []string{"박광석"}}
	next, active, blocked, err := applyInstructionRecallScopes(st, []string{"박광석", "문서 작성", "박광석"})
	if err != nil {
		t.Fatalf("mixed recall err: %v", err)
	}
	if !slices.Equal(blocked, []string{"박광석"}) {
		t.Fatalf("blocked = %v, want [박광석]", blocked)
	}
	if !slices.Equal(next.Scopes, []string{"kwang@NilPark-A520M-K", "문서 작성"}) || !slices.Equal(active, []string{"kwang@NilPark-A520M-K", "문서 작성"}) {
		t.Fatalf("mixed recall next=%v active=%v", next.Scopes, active)
	}

	allExcluded := sessionState{ExcludedScopes: []string{"박광석"}}
	if _, _, blockedAll, err := applyInstructionRecallScopes(allExcluded, []string{"박광석"}); err == nil || !strings.Contains(err.Error(), "excluded") || !slices.Equal(blockedAll, []string{"박광석"}) {
		t.Fatalf("all excluded = (blocked=%v, err=%v)", blockedAll, err)
	}

	stateOnlyExcluded := sessionState{Scopes: []string{"박광석"}, ExcludedScopes: []string{"박광석"}}
	if _, _, blockedState, err := applyInstructionRecallScopes(stateOnlyExcluded, nil); err == nil || !strings.Contains(err.Error(), "excluded") || len(blockedState) != 0 {
		t.Fatalf("state-only excluded = (blocked=%v, err=%v)", blockedState, err)
	}

	if _, _, _, err := applyInstructionRecallScopes(sessionState{}, nil); err == nil || !strings.Contains(err.Error(), "no scopes specified") {
		t.Fatalf("empty state recall err = %v", err)
	}
}

func readLastJSONLog(t *testing.T, path string) hookLogEntry {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log %s: %v", path, err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var entry hookLogEntry
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &entry); err != nil {
		t.Fatalf("parse log %s: %v", path, err)
	}
	return entry
}
