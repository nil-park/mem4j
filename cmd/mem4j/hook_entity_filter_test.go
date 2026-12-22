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
	"time"
)

func TestResolveConfiguredEntityFilter(t *testing.T) {
	cfg := hookConfig{
		Dirs: map[string]dirConfig{
			"C:/Git":        {Entities: []string{"공통"}},
			"C:/Git/parent": {Entities: []string{"부모"}},
			"C:/Empty":      {Entities: []string{}},
			"C:/Spaces":     {Entities: []string{"   ", "\t"}},
			"C:/Git/a":      {Entities: []string{"A", "  A  "}},
			"C:/Git/b":      {Entities: []string{"B"}},
		},
	}

	if restricted, defaults := resolveConfiguredEntityFilter(cfg, nil); restricted || len(defaults) != 0 {
		t.Fatalf("empty workDirs = (%v, %v)", restricted, defaults)
	}
	if restricted, defaults := resolveConfiguredEntityFilter(cfg, []string{"C:/Other/dir"}); restricted || len(defaults) != 0 {
		t.Fatalf("unregistered = (%v, %v)", restricted, defaults)
	}
	if restricted, defaults := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/parent"}); !restricted || !slices.Equal(defaults, []string{"부모"}) {
		t.Fatalf("exact parent = (%v, %v), want (true, [부모])", restricted, defaults)
	}
	if restricted, defaults := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/parent/sub"}); restricted || len(defaults) != 0 {
		t.Fatalf("subdir must not match = (%v, %v), want (false, nil)", restricted, defaults)
	}
	if restricted, defaults := resolveConfiguredEntityFilter(cfg, []string{"C:/Empty"}); !restricted || len(defaults) != 0 {
		t.Fatalf("explicit empty array = (%v, %v), want (true, nil)", restricted, defaults)
	}
	if restricted, defaults := resolveConfiguredEntityFilter(cfg, []string{"C:/Spaces"}); !restricted || len(defaults) != 0 {
		t.Fatalf("whitespace-only array = (%v, %v), want (true, nil)", restricted, defaults)
	}
	if restricted, defaults := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/a", "C:/Git/b"}); !restricted || !slices.Equal(defaults, []string{"A", "B"}) {
		t.Fatalf("multi-root both registered = (%v, %v), want (true, [A B])", restricted, defaults)
	}
	if restricted, defaults := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/a", "C:/Other/unregistered"}); restricted || len(defaults) != 0 {
		t.Fatalf("multi-root partial match = (%v, %v), want (false, nil)", restricted, defaults)
	}
}

func TestSessionStateEntityStateAndRecallQuery(t *testing.T) {
	unfiltered := sessionState{EntityFilter: false}
	esUnfiltered := unfiltered.entityState()
	if esUnfiltered.enabled || len(esUnfiltered.active) != 0 {
		t.Fatalf("unfiltered must stay disabled: %+v", esUnfiltered)
	}
	if shouldQuery, filter := resolveEntityRecallQuery(esUnfiltered); !shouldQuery || filter != nil {
		t.Fatalf("unfiltered recall query = (%v, %v), want (true, nil)", shouldQuery, filter)
	}
	if shouldQuery, filter := resolveEntityRecallQuery(sessionEntityState{enabled: false, active: []string{"mem4j"}}); !shouldQuery || filter != nil {
		t.Fatalf("disabled state with active slice must return (true, nil): (%v, %v)", shouldQuery, filter)
	}

	emptyRestricted := sessionState{EntityFilter: true}
	esEmpty := emptyRestricted.entityState()
	if !esEmpty.enabled || len(esEmpty.active) != 0 {
		t.Fatalf("empty restricted = %+v, want enabled with empty active", esEmpty)
	}
	if shouldQuery, filter := resolveEntityRecallQuery(esEmpty); shouldQuery || filter != nil {
		t.Fatalf("empty restricted recall query = (%v, %v), want (false, nil)", shouldQuery, filter)
	}

	restricted := sessionState{EntityFilter: true, DefaultEntities: []string{"other-domain", "mem4j"}}
	esRestricted := restricted.entityState()
	if !esRestricted.enabled || !slices.Equal(esRestricted.active, []string{"other-domain", "mem4j"}) {
		t.Fatalf("restricted active = %+v", esRestricted)
	}
	if shouldQuery, filter := resolveEntityRecallQuery(esRestricted); !shouldQuery || !slices.Equal(filter, []string{"other-domain", "mem4j"}) {
		t.Fatalf("restricted recall query = (%v, %v), want (true, [other-domain mem4j])", shouldQuery, filter)
	}
}

func TestLegacySessionStateIgnoresAddedEntities(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	legacy := `{"scopes":["user-a"],"entityFilter":true,"defaultEntities":["repo-a"],"addedEntities":["legacy-b"],"injectedKeys":["statement:s1"]}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := loadSessionState(path)
	if err != nil {
		t.Fatalf("loadSessionState failed on legacy state: %v", err)
	}
	if !st.EntityFilter || !slices.Equal(st.DefaultEntities, []string{"repo-a"}) || !slices.Equal(st.InjectedKeys, []string{"statement:s1"}) {
		t.Fatalf("unexpected legacy state load: %+v", st)
	}
	if es := st.entityState(); !slices.Equal(es.active, []string{"repo-a"}) {
		t.Fatalf("legacy addedEntities must not activate: %+v", es)
	}
}

func TestBuildSessionEntityContextFiltersMissingNames(t *testing.T) {
	ctx := buildSessionEntityContext(
		sessionEntityState{
			enabled:  true,
			defaults: []string{" other-domain ", "typo-name", "typo-name"},
			active:   []string{"other-domain", "typo-name", "mem4j"},
		},
		[]Entity{{Name: "mem4j"}, {Name: "other-domain"}, {Name: "mem4j"}},
	)
	if !slices.Equal(ctx.allNames, []string{"mem4j", "other-domain"}) {
		t.Fatalf("allNames = %v", ctx.allNames)
	}
	if !slices.Equal(ctx.missing, []string{"typo-name"}) {
		t.Fatalf("missing = %v", ctx.missing)
	}
	if !slices.Equal(ctx.defaults, []string{"other-domain"}) || !slices.Equal(ctx.active, []string{"mem4j", "other-domain"}) {
		t.Fatalf("valid defaults/active must exclude missing names: defaults=%v active=%v", ctx.defaults, ctx.active)
	}
}

func TestFormatSessionContextEntitySection(t *testing.T) {
	t.Run("disabled omits entity section", func(t *testing.T) {
		text := formatSessionContext(
			[]string{"user-a"},
			"C:/tmp/state.json",
			[]Instruction{{Key: "k1", Title: "rule", Scopes: []string{"user-a"}, Body: "body"}},
			[]Scope{{Name: "user-a", Description: "user"}},
			sessionEntityContext{},
			claudeSessionSoftLimit,
			false,
		)
		if strings.Contains(text, "Entity") {
			t.Fatalf("unfiltered session must omit entity section: %s", text)
		}
	})

	t.Run("claude shows default entities without filter or entity use instructions", func(t *testing.T) {
		entityCtx := buildSessionEntityContext(
			sessionEntityState{
				enabled:  true,
				defaults: []string{"repo-a", "missing-a"},
				active:   []string{"repo-a", "missing-a"},
			},
			[]Entity{{Name: "repo-a"}, {Name: "other-repo"}},
		)
		text := formatSessionContext(
			[]string{"user-a"},
			`C:\tmp\state.json`,
			[]Instruction{{Key: "k1", Title: "rule", Scopes: []string{"user-a"}, Body: "body"}},
			[]Scope{{Name: "user-a", Description: "user"}},
			entityCtx,
			claudeSessionSoftLimit,
			false,
		)
		wants := []string{
			"</scope>\n\n### 기본 Entity",
			"이 세션의 기본 Entity: repo-a",
			"설정된 기본 Entity 중 그래프에 없는 이름: missing-a (오타 여부를 확인한다)",
			"새 기억(Statement, Event)이 이 디렉터리의 작업에 관한 것이면, 다른 Entity에 연결하더라도 해당하는 기본 Entity(repo-a) 하나 이상에 함께 연결한다.",
		}
		for _, w := range wants {
			if !strings.Contains(text, w) {
				t.Errorf("missing %q in:\n%s", w, text)
			}
		}
		for _, forbidden := range []string{"entity use", "등록된 전체 Entity", "만 자동으로 주입한다", "other-repo"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("unexpected %q in:\n%s", forbidden, text)
			}
		}
	})

	t.Run("claude omits empty default section", func(t *testing.T) {
		text := formatSessionContext(
			[]string{"user-a"},
			"C:/tmp/state.json",
			nil,
			[]Scope{{Name: "user-a", Description: "user"}},
			sessionEntityContext{sessionEntityState: sessionEntityState{enabled: true}},
			0,
			false,
		)
		if strings.Contains(text, "Entity") {
			t.Fatalf("empty claude defaults must omit entity section: %s", text)
		}
	})

	t.Run("agy shows filter wording without entity use instructions", func(t *testing.T) {
		entityCtx := buildSessionEntityContext(
			sessionEntityState{
				enabled:  true,
				defaults: []string{"repo-a", "missing-a"},
				active:   []string{"repo-a", "missing-a"},
			},
			[]Entity{{Name: "repo-a"}, {Name: "other-repo"}},
		)
		text := formatSessionContext(
			[]string{"user-a"},
			"C:/tmp/state.json",
			nil,
			[]Scope{{Name: "user-a", Description: "user"}},
			entityCtx,
			0,
			true,
		)
		if !strings.Contains(text, "### 활성 Entity 필터") ||
			!strings.Contains(text, "이 세션에는 다음 Entity에 연결된 Statement와 Event만 자동으로 주입한다: repo-a") ||
			!strings.Contains(text, "missing-a") {
			t.Fatalf("unexpected agy entity section:\n%s", text)
		}
		for _, forbidden := range []string{"entity use", "등록된 전체 Entity"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("unexpected %q in:\n%s", forbidden, text)
			}
		}
	})

	t.Run("agy explicit empty defaults omit linking rule and show none", func(t *testing.T) {
		text := formatSessionContext(
			[]string{"user-a"},
			"",
			nil,
			[]Scope{{Name: "user-a", Description: "user"}},
			sessionEntityContext{sessionEntityState: sessionEntityState{enabled: true}},
			0,
			true,
		)
		if !strings.Contains(text, "이 세션에는 자동으로 주입할 Statement와 Event가 없다.") {
			t.Fatalf("expected empty active filter line: %s", text)
		}
		if strings.Contains(text, "새 기억(Statement, Event)") {
			t.Fatalf("empty defaults must omit linking rule: %s", text)
		}
	})
}

func TestPromptHooksReplaceDefaultEntities(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfgBody := `{"default":{"scopes":["user-a","host-a"]},"C:/Git/domain-a":{"scopes":["-user-a"],"entities":["domain-a"]}}`
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, "scratch")
	statePath, _ := resolveSessionStatePath(false, scratchDir, "s-ent", "")
	if err := saveSessionState(statePath, sessionState{Scopes: []string{"user-a", "host-a"}}); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "hook.log")

	runPrompt := func(cwd string) hookLogEntry {
		t.Helper()
		var stdout, stderr bytes.Buffer
		in := `{"session_id":"s-ent","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"cwd":` + mustJSON(t, cwd) + `,"prompt":"응"}`
		if err := run([]string{"hook", "claude-user-prompt", "-config", cfgPath, "-log", logPath}, strings.NewReader(in), &stdout, &stderr); err != nil {
			t.Fatalf("claude-user-prompt: %v", err)
		}
		return readLastJSONLog(t, filepath.Join(dir, "logs", "s-ent.jsonl"))
	}

	e1 := runPrompt("C:/Git/domain-a")
	if e1.EntityFilter || !slices.Equal(e1.ActiveEntities, []string{"domain-a"}) {
		t.Fatalf("claude domain-a log = %+v", e1)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["user-a","host-a"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e2 := runPrompt("C:/Git/domain-a")
	if e2.EntityFilter || len(e2.ActiveEntities) != 0 {
		t.Fatalf("cleared config log = %+v", e2)
	}
	st, _ := loadSessionState(statePath)
	if st.EntityFilter || len(st.DefaultEntities) != 0 {
		t.Fatalf("cleared config state = %+v", st)
	}
}

func TestShortPromptConfigErrorAndLockFallbackKeepEntityFilter(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	badCfg := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badCfg, []byte(`{invalid`), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "hook.log")

	scratchDir := filepath.Join(dir, "scratch")
	claudeState, _ := resolveSessionStatePath(false, scratchDir, "s-ebad", "")
	if err := saveSessionState(claudeState, sessionState{Scopes: []string{"user-a"}, EntityFilter: true, DefaultEntities: []string{"domain-a"}}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"hook", "claude-user-prompt", "-config", badCfg, "-log", logPath}, strings.NewReader(`{"session_id":"s-ebad","scratchpad_dir":`+mustJSON(t, scratchDir)+`,"prompt":"응"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	stC, _ := loadSessionState(claudeState)
	if !stC.EntityFilter || !slices.Equal(stC.DefaultEntities, []string{"domain-a"}) {
		t.Fatalf("claude bad config lost default entities: %+v", stC)
	}

	brainDir := filepath.Join(dir, "brain", "c-ebad")
	agyState, _ := resolveSessionStatePath(true, brainDir, "c-ebad", "")
	if err := saveSessionState(agyState, sessionState{Scopes: []string{"user-a"}, EntityFilter: true, DefaultEntities: []string{"domain-a"}}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"hook", "agy-pre-invocation", "-config", badCfg, "-log", logPath}, strings.NewReader(`{"conversationId":"c-ebad","artifactDirectoryPath":`+mustJSON(t, brainDir)+`,"lastUserInput":"응"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	stA, _ := loadSessionState(agyState)
	if !stA.EntityFilter || !slices.Equal(stA.DefaultEntities, []string{"domain-a"}) {
		t.Fatalf("agy bad config lost entity filter: %+v", stA)
	}

	goodCfg := filepath.Join(dir, "good.json")
	if err := os.WriteFile(goodCfg, []byte(`{"default":{"scopes":["user-a"]},"C:/Git/domain-a":{"entities":["domain-a"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"hook", "agy-pre-invocation", "-config", goodCfg, "-log", logPath}, strings.NewReader(`{"conversationId":"c-ebad","artifactDirectoryPath":`+mustJSON(t, brainDir)+`,"workspacePaths":["C:/Git/mem4j"],"lastUserInput":"네"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	stAGood, _ := loadSessionState(agyState)
	if stAGood.EntityFilter || len(stAGood.DefaultEntities) != 0 {
		t.Fatalf("agy short prompt did not replace entity filter: %+v", stAGood)
	}

	origWait := stateLockMaxWait
	stateLockMaxWait = 40 * time.Millisecond
	t.Cleanup(func() { stateLockMaxWait = origWait })
	lockState, _ := resolveSessionStatePath(false, scratchDir, "s-elock", "")
	if err := saveSessionState(lockState, sessionState{Scopes: []string{"user-a"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockState+".lock", []byte("99999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"hook", "claude-user-prompt", "-config", goodCfg, "-log", logPath}, strings.NewReader(`{"session_id":"s-elock","scratchpad_dir":`+mustJSON(t, scratchDir)+`,"cwd":"C:/Git/domain-a","prompt":"응"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	lockEntry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-elock.jsonl"))
	if lockEntry.EntityFilter || !slices.Equal(lockEntry.ActiveEntities, []string{"domain-a"}) {
		t.Fatalf("lock fallback log = %+v", lockEntry)
	}
}

func TestSessionStartPersistsDefaultEntities(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["user-a"]},"C:/Git/domain-a":{"scopes":["-user-a"],"entities":["domain-a"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	brainDir := filepath.Join(dir, "brain", "c-ent-empty")
	statePath, _ := resolveSessionStatePath(true, brainDir, "c-ent-empty", "")
	var stdout, stderr bytes.Buffer
	if err := run([]string{"hook", "agy-session-start", "-config", cfgPath, "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(`{"conversationId":"c-ent-empty","artifactDirectoryPath":`+mustJSON(t, brainDir)+`,"workspacePaths":["C:/Git/domain-a"]}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	st, _ := loadSessionState(statePath)
	if !st.EntityFilter || !slices.Equal(st.DefaultEntities, []string{"domain-a"}) {
		t.Fatalf("agy-session-start no_scopes lost entity filter: %+v", st)
	}

	stateDir := filepath.Join(dir, "state")
	cfgPath2 := filepath.Join(dir, "config2.json")
	if err := os.WriteFile(cfgPath2, []byte(`{"default":{"scopes":["user-a"]},"C:/Git/domain-a":{"entities":["domain-a"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"hook", "codex-session-start", "-config", cfgPath2, "-state-dir", stateDir, "-credentials", filepath.Join(dir, "no-neo4j.txt"), "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(`{"session_id":"x-ent2","cwd":"C:/Git/domain-a","source":"startup"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	xEntry := readLastJSONLog(t, filepath.Join(dir, "logs", "x-ent2.jsonl"))
	if xEntry.EntityFilter || !slices.Equal(xEntry.ActiveEntities, []string{"domain-a"}) {
		t.Fatalf("codex-session-start log = %+v", xEntry)
	}

	// Verify JSON omits entityFilter when disabled.
	raw, _ := json.Marshal(xEntry)
	if strings.Contains(string(raw), "entityFilter") {
		t.Fatalf("codex-session-start log should omit entityFilter: %s", string(raw))
	}
}

func TestResolveSessionEntitiesCacheFailureAndPersistError(t *testing.T) {
	boom := errors.New("neo4j timeout")
	failList := func(context.Context) ([]Entity, error) { return nil, boom }

	// Cache-only lookup failure returns cacheErr instead of fatalErr.
	entCtx, names, fatalErr, cacheErr := resolveSessionEntities(context.Background(), sessionEntityState{enabled: false}, true, failList)
	if fatalErr != nil || !errors.Is(cacheErr, boom) || names != nil || entCtx.enabled {
		t.Fatalf("cache-only failure = (ctx=%+v, names=%v, fatal=%v, cache=%v)", entCtx, names, fatalErr, cacheErr)
	}

	// Enabled entity filter failure remains fatal.
	_, _, fatalErr2, cacheErr2 := resolveSessionEntities(context.Background(), sessionEntityState{enabled: true, defaults: []string{"repo-a"}}, true, failList)
	if !errors.Is(fatalErr2, boom) || cacheErr2 != nil {
		t.Fatalf("enabled filter failure = (fatal=%v, cache=%v)", fatalErr2, cacheErr2)
	}

	// Persisting knownEntities logs errors instead of discarding them.
	dir := t.TempDir()
	badStatePath := filepath.Join(dir, "state-as-dir")
	if err := os.Mkdir(badStatePath, 0o700); err != nil {
		t.Fatal(err)
	}
	var entry hookLogEntry
	var stderr bytes.Buffer
	persistKnownEntities(badStatePath, []string{"repo-a"}, &entry, &stderr)
	if !strings.Contains(entry.Error, "save known entities") || !strings.Contains(stderr.String(), "mem4j hook:") {
		t.Fatalf("expected save error logged, entry=%q stderr=%q", entry.Error, stderr.String())
	}
}
