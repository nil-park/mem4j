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
	unfiltered := sessionState{EntityFilter: false, AddedEntities: []string{"mem4j"}}
	esUnfiltered := unfiltered.entityState()
	if esUnfiltered.enabled || len(esUnfiltered.active) != 0 {
		t.Fatalf("unfiltered with addedEntities must stay disabled: %+v", esUnfiltered)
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

	restricted := sessionState{EntityFilter: true, DefaultEntities: []string{"other-domain"}, AddedEntities: []string{"mem4j", "other-domain"}}
	esRestricted := restricted.entityState()
	if !esRestricted.enabled || !slices.Equal(esRestricted.active, []string{"mem4j", "other-domain"}) {
		t.Fatalf("restricted union = %+v", esRestricted)
	}
	if shouldQuery, filter := resolveEntityRecallQuery(esRestricted); !shouldQuery || !slices.Equal(filter, []string{"mem4j", "other-domain"}) {
		t.Fatalf("restricted recall query = (%v, %v), want (true, [mem4j other-domain])", shouldQuery, filter)
	}
}

func TestBuildSessionEntityContextFiltersMissingNames(t *testing.T) {
	ctx := buildSessionEntityContext(
		sessionEntityState{
			enabled:  true,
			defaults: []string{" other-domain ", "오타", "오타"},
			active:   []string{"other-domain", "오타", "mem4j"},
		},
		[]Entity{{Name: "mem4j"}, {Name: "other-domain"}, {Name: "mem4j"}},
	)
	if !slices.Equal(ctx.allNames, []string{"mem4j", "other-domain"}) {
		t.Fatalf("allNames = %v", ctx.allNames)
	}
	if !slices.Equal(ctx.missing, []string{"오타"}) {
		t.Fatalf("missing = %v", ctx.missing)
	}
	if !slices.Equal(ctx.defaults, []string{"other-domain"}) || !slices.Equal(ctx.active, []string{"mem4j", "other-domain"}) {
		t.Fatalf("valid defaults/active must exclude missing names: defaults=%v active=%v", ctx.defaults, ctx.active)
	}

	allMissing := buildSessionEntityContext(
		sessionEntityState{enabled: true, defaults: []string{"없는이름"}, active: []string{"없는이름"}},
		[]Entity{{Name: "mem4j"}},
	)
	if len(allMissing.defaults) != 0 || len(allMissing.active) != 0 || !slices.Equal(allMissing.missing, []string{"없는이름"}) {
		t.Fatalf("all-missing context = %+v", allMissing)
	}
}

func TestFormatSessionContextEntitySection(t *testing.T) {
	t.Run("disabled omits entity section", func(t *testing.T) {
		text := formatSessionContext(
			[]string{"박광석"},
			"C:/tmp/state.json",
			[]Instruction{{Key: "k1", Title: "규칙", Scopes: []string{"박광석"}, Body: "본문"}},
			[]Scope{{Name: "박광석", Description: "사용자"}},
			sessionEntityContext{},
			claudeSessionSoftLimit,
		)
		if strings.Contains(text, "Entity") {
			t.Fatalf("unfiltered session must omit entity section: %s", text)
		}
	})

	t.Run("enabled shows meaning, typo warning only in warning line, guide, linking rule, and names", func(t *testing.T) {
		entityCtx := buildSessionEntityContext(
			sessionEntityState{
				enabled:  true,
				defaults: []string{"MemTopic 안드로이드 앱", "박광석", "오타대상"},
				active:   []string{"MemTopic 안드로이드 앱", "박광석", "오타대상"},
			},
			[]Entity{{Name: "Google Cloud TTS"}, {Name: "MemTopic 안드로이드 앱"}, {Name: "박광석"}},
		)
		text := formatSessionContext(
			[]string{"박광석"},
			`C:\tmp\state.json`,
			[]Instruction{{Key: "k1", Title: "규칙", Scopes: []string{"박광석"}, Body: "본문"}},
			[]Scope{{Name: "박광석", Description: "사용자"}},
			entityCtx,
			claudeSessionSoftLimit,
		)
		if !strings.Contains(text, "</scope>\n\n### 활성 Entity 필터") {
			t.Fatalf("expected single blank line before entity section:\n%s", text)
		}
		wants := []string{
			"이 세션에는 다음 Entity에 연결된 Statement와 Event만 자동으로 주입한다: MemTopic 안드로이드 앱, 박광석",
			"설정된 기본 Entity 중 그래프에 없는 이름: 오타대상 (오타 여부를 확인한다)",
			`작업이 아래 Entity와 관련되면 사용자에게 묻지 말고 먼저 추가한다: ` + "`mem4j entity use -state \"C:/tmp/state.json\" -name \"<Entity>\"`",
			"새 기억(Statement, Event)이 이 디렉터리의 작업에 관한 것이면, 다른 Entity에 연결하더라도 해당하는 기본 Entity(MemTopic 안드로이드 앱, 박광석) 하나 이상에 함께 연결한다.",
			"등록된 전체 Entity: Google Cloud TTS, MemTopic 안드로이드 앱, 박광석",
		}
		for _, w := range wants {
			if !strings.Contains(text, w) {
				t.Errorf("missing %q in:\n%s", w, text)
			}
		}
		if strings.Count(text, "오타대상") != 1 {
			t.Errorf("missing entity must appear only in warning line, got:\n%s", text)
		}
	})

	t.Run("explicit empty defaults omit linking rule and show none", func(t *testing.T) {
		text := formatSessionContext(
			[]string{"박광석"},
			"",
			nil,
			[]Scope{{Name: "박광석", Description: "사용자"}},
			sessionEntityContext{sessionEntityState: sessionEntityState{enabled: true}, allNames: []string{"mem4j"}},
			0,
		)
		if !strings.Contains(text, "이 세션에는 자동으로 주입할 Statement와 Event가 없다.") {
			t.Fatalf("expected empty active filter line: %s", text)
		}
		if strings.Contains(text, "새 기억(Statement, Event)") {
			t.Fatalf("empty defaults must omit linking rule: %s", text)
		}
		if !strings.Contains(text, "mem4j statement recall -entity") {
			t.Fatalf("expected fallback recall hint without statePath: %s", text)
		}
	})

	t.Run("omits inline entity names only when still over maxRunes after omitting instructions", func(t *testing.T) {
		manyNames := make([]string, 0, 120)
		for range 120 {
			manyNames = append(manyNames, strings.Repeat("가", 80))
		}
		text := formatSessionContext(
			[]string{"박광석"},
			"C:/tmp/state.json",
			[]Instruction{{Key: "k1", Title: "긴 지침", Scopes: []string{"박광석"}, Body: strings.Repeat("나", 5000)}},
			[]Scope{{Name: "박광석", Description: "사용자"}},
			sessionEntityContext{
				sessionEntityState: sessionEntityState{enabled: true, defaults: []string{"other-domain"}, active: []string{"other-domain"}},
				allNames:           manyNames,
			},
			claudeSessionSoftLimit,
		)
		if strings.Contains(text, "<instruction") {
			t.Fatalf("expected instructions omitted first")
		}
		if strings.Contains(text, "등록된 전체 Entity:") {
			t.Fatalf("expected inline entity names omitted when still over maxRunes")
		}
		if !strings.Contains(text, "작업이 다른 Entity와 관련되면") || !strings.Contains(text, "mem4j entity list") {
			t.Fatalf("expected omitted-names hint: %s", text)
		}
	})

	t.Run("keeps inline entity names when omitting instructions brings size under maxRunes", func(t *testing.T) {
		text := formatSessionContext(
			[]string{"박광석"},
			"C:/tmp/state.json",
			[]Instruction{{Key: "k1", Title: "긴 지침", Scopes: []string{"박광석"}, Body: strings.Repeat("나", 9500)}},
			[]Scope{{Name: "박광석", Description: "사용자"}},
			sessionEntityContext{
				sessionEntityState: sessionEntityState{enabled: true, defaults: []string{"other-domain"}, active: []string{"other-domain"}},
				allNames:           []string{"other-domain", "mem4j"},
			},
			claudeSessionSoftLimit,
		)
		if strings.Contains(text, "<instruction") {
			t.Fatalf("expected instructions omitted")
		}
		if !strings.Contains(text, "등록된 전체 Entity: other-domain, mem4j") {
			t.Fatalf("expected inline entity names retained under maxRunes: %s", text)
		}
	})
}

func TestPromptHooksReplaceDefaultEntitiesAndPreserveAddedEntities(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfgBody := `{"default":{"scopes":["박광석","kwang@NilPark-A520M-K"]},"C:/Git/legal":{"scopes":["-박광석"],"entities":["other-domain"]}}`
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, "scratch")
	statePath, _ := resolveSessionStatePath(false, scratchDir, "s-ent", "")
	if err := saveSessionState(statePath, sessionState{
		Scopes:        []string{"박광석", "kwang@NilPark-A520M-K"},
		AddedEntities: []string{"Codex CLI"},
	}); err != nil {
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

	// Configured directory restricts and keeps AddedEntities.
	e1 := runPrompt("C:/Git/legal")
	if !e1.EntityFilter || !slices.Equal(e1.ActiveEntities, []string{"Codex CLI", "other-domain"}) {
		t.Fatalf("legal log = %+v", e1)
	}
	// Removing directory entities from config clears restriction without dropping AddedEntities.
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석","kwang@NilPark-A520M-K"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e2 := runPrompt("C:/Git/legal")
	if e2.EntityFilter || len(e2.ActiveEntities) != 0 {
		t.Fatalf("cleared config log = %+v", e2)
	}
	st, _ := loadSessionState(statePath)
	if st.EntityFilter || len(st.DefaultEntities) != 0 || !slices.Equal(st.AddedEntities, []string{"Codex CLI"}) {
		t.Fatalf("cleared config state = %+v", st)
	}
	// Updating config replaces defaults cleanly without leaking other-domain.
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석","kwang@NilPark-A520M-K"]},"C:/Git/legal":{"entities":["MemTopic 리포지토리","박광석"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e3 := runPrompt("C:/Git/legal")
	if !e3.EntityFilter || !slices.Equal(e3.ActiveEntities, []string{"Codex CLI", "MemTopic 리포지토리", "박광석"}) {
		t.Fatalf("updated config log = %+v", e3)
	}

	// Empty state path still resolves entity filter from config.
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyLog := filepath.Join(dir, "empty.log")
	var stdout, stderr bytes.Buffer
	if err := run([]string{"hook", "claude-user-prompt", "-config", cfgPath, "-log", emptyLog}, strings.NewReader(`{"cwd":"C:/Git/legal","prompt":"응"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	eEmpty := readLastJSONLog(t, emptyLog)
	if !eEmpty.EntityFilter || !slices.Equal(eEmpty.ActiveEntities, []string{"other-domain"}) {
		t.Fatalf("empty state path log = %+v", eEmpty)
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

	// Claude bad config preserves existing entity filter.
	scratchDir := filepath.Join(dir, "scratch")
	claudeState, _ := resolveSessionStatePath(false, scratchDir, "s-ebad", "")
	if err := saveSessionState(claudeState, sessionState{Scopes: []string{"박광석"}, EntityFilter: true, DefaultEntities: []string{"other-domain"}}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"hook", "claude-user-prompt", "-config", badCfg, "-log", logPath}, strings.NewReader(`{"session_id":"s-ebad","scratchpad_dir":`+mustJSON(t, scratchDir)+`,"prompt":"응"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	stC, _ := loadSessionState(claudeState)
	if !stC.EntityFilter || !slices.Equal(stC.DefaultEntities, []string{"other-domain"}) {
		t.Fatalf("claude bad config lost entity filter: %+v", stC)
	}

	// agy bad config preserves existing entity filter.
	brainDir := filepath.Join(dir, "brain", "c-ebad")
	agyState, _ := resolveSessionStatePath(true, brainDir, "c-ebad", "")
	if err := saveSessionState(agyState, sessionState{Scopes: []string{"박광석"}, EntityFilter: true, DefaultEntities: []string{"other-domain"}}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"hook", "agy-pre-invocation", "-config", badCfg, "-log", logPath}, strings.NewReader(`{"conversationId":"c-ebad","artifactDirectoryPath":`+mustJSON(t, brainDir)+`,"lastUserInput":"응"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	stA, _ := loadSessionState(agyState)
	if !stA.EntityFilter || !slices.Equal(stA.DefaultEntities, []string{"other-domain"}) {
		t.Fatalf("agy bad config lost entity filter: %+v", stA)
	}

	// agy valid config updates entity filter even on short prompt (use distinct prompt to avoid duplicate_turn).
	goodCfg := filepath.Join(dir, "good.json")
	if err := os.WriteFile(goodCfg, []byte(`{"default":{"scopes":["박광석"]},"C:/Git/legal":{"entities":["other-domain"]}}`), 0o600); err != nil {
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

	// Lock fallback on Claude prompt applies configured entity filter.
	origWait := stateLockMaxWait
	stateLockMaxWait = 40 * time.Millisecond
	t.Cleanup(func() { stateLockMaxWait = origWait })
	lockState, _ := resolveSessionStatePath(false, scratchDir, "s-elock", "")
	if err := saveSessionState(lockState, sessionState{Scopes: []string{"박광석"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockState+".lock", []byte("99999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"hook", "claude-user-prompt", "-config", goodCfg, "-log", logPath}, strings.NewReader(`{"session_id":"s-elock","scratchpad_dir":`+mustJSON(t, scratchDir)+`,"cwd":"C:/Git/legal","prompt":"응"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	lockEntry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-elock.jsonl"))
	if !lockEntry.EntityFilter || !slices.Equal(lockEntry.ActiveEntities, []string{"other-domain"}) {
		t.Fatalf("lock fallback log = %+v", lockEntry)
	}
}

func TestSessionStartPersistsEntityFilterAndAugmentJobFields(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"scopes":["박광석"]},"C:/Git/legal":{"scopes":["-박광석"],"entities":["other-domain"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	brainDir := filepath.Join(dir, "brain", "c-ent-empty")
	statePath, _ := resolveSessionStatePath(true, brainDir, "c-ent-empty", "")
	var stdout, stderr bytes.Buffer
	if err := run([]string{"hook", "agy-session-start", "-config", cfgPath, "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(`{"conversationId":"c-ent-empty","artifactDirectoryPath":`+mustJSON(t, brainDir)+`,"workspacePaths":["C:/Git/legal"]}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	st, _ := loadSessionState(statePath)
	if !st.EntityFilter || !slices.Equal(st.DefaultEntities, []string{"other-domain"}) {
		t.Fatalf("agy-session-start no_scopes lost entity filter: %+v", st)
	}

	// Verify codex-session-start persists entity filter even on no_scopes and logs it when scopes are active.
	stateDir := filepath.Join(dir, "state")
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"hook", "codex-session-start", "-config", cfgPath, "-state-dir", stateDir, "-credentials", filepath.Join(dir, "no-neo4j.txt"), "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(`{"session_id":"x-ent","cwd":"C:/Git/legal","source":"startup"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	xStatePath, _ := resolveSessionStatePath(false, "", "x-ent", stateDir)
	xSt, _ := loadSessionState(xStatePath)
	if !xSt.EntityFilter || !slices.Equal(xSt.DefaultEntities, []string{"other-domain"}) {
		t.Fatalf("codex no_scopes state lost entity filter: %+v", xSt)
	}
	cfgPath2 := filepath.Join(dir, "config2.json")
	if err := os.WriteFile(cfgPath2, []byte(`{"default":{"scopes":["박광석"]},"C:/Git/legal":{"entities":["other-domain"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"hook", "codex-session-start", "-config", cfgPath2, "-state-dir", stateDir, "-credentials", filepath.Join(dir, "no-neo4j.txt"), "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(`{"session_id":"x-ent2","cwd":"C:/Git/legal","source":"startup"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	xEntry := readLastJSONLog(t, filepath.Join(dir, "logs", "x-ent2.jsonl"))
	if !xEntry.EntityFilter || !slices.Equal(xEntry.ActiveEntities, []string{"other-domain"}) {
		t.Fatalf("codex-session-start log = %+v", xEntry)
	}
	// Unregistered directory omits entityFilter and activeEntities from log.
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"hook", "codex-session-start", "-config", cfgPath2, "-state-dir", stateDir, "-credentials", filepath.Join(dir, "no-neo4j.txt"), "-log", filepath.Join(dir, "hook.log")}, strings.NewReader(`{"session_id":"x-unreg","cwd":"C:/Git/mem4j","source":"startup"}`), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	xUnreg := readLastJSONLog(t, filepath.Join(dir, "logs", "x-unreg.jsonl"))
	if xUnreg.EntityFilter || len(xUnreg.ActiveEntities) != 0 {
		t.Fatalf("unregistered codex-session-start log = %+v", xUnreg)
	}

	// Verify buildAugmentJob propagates entity filter state and JSON omits it when disabled.
	jobPath := filepath.Join(dir, "job.json")
	opts := hookOptions{configPath: cfgPath, credPath: "c", gcpCredPath: "g", logPath: "l", stateDir: "sd", threshold: 0.75, limit: 5}
	in := promptHookInput{sessionID: "s1", transcriptPath: "t.jsonl", workDirs: []string{"C:/Git/legal"}, prompt: "질문"}
	wantJob := buildAugmentJob(opts, in, "st.json", 3, []string{"박광석"}, sessionEntityState{enabled: true, active: []string{"other-domain"}})
	if err := saveAugmentJob(jobPath, wantJob); err != nil {
		t.Fatal(err)
	}
	gotJob, err := loadAugmentJob(jobPath)
	if err != nil || !gotJob.EntityFilter || !slices.Equal(gotJob.ActiveEntities, []string{"other-domain"}) || !slices.Equal(gotJob.WorkDirs, []string{"C:/Git/legal"}) || gotJob.TurnIndex != 3 {
		t.Fatalf("augmentJob round-trip = (%+v, %v)", gotJob, err)
	}
	unfilteredJob := buildAugmentJob(opts, in, "st.json", 3, []string{"박광석"}, sessionEntityState{})
	raw, _ := json.Marshal(unfilteredJob)
	if strings.Contains(string(raw), "entityFilter") || strings.Contains(string(raw), "activeEntities") {
		t.Fatalf("unfiltered augmentJob should omit entity fields: %s", string(raw))
	}
}

func TestParseEntityUseValidation(t *testing.T) {
	if _, err := parseEntityUse([]string{"-name", "mem4j"}); err == nil {
		t.Fatal("expected error without -state")
	}
	if _, err := parseEntityUse([]string{"-state", "s.json"}); err == nil {
		t.Fatal("expected error without -name")
	}
	if _, err := parseEntityUse([]string{"-state", "s.json", "-name", "   "}); err == nil {
		t.Fatal("expected error for whitespace-only -name")
	}
	if _, err := parseEntityUse([]string{"-state", "s.json", "-name", "mem4j", "-name", "Codex CLI"}); err != nil {
		t.Fatalf("valid entity use failed to parse: %v", err)
	}
}
