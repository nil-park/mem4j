package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseHookConfigValidSchema(t *testing.T) {
	raw := `{
		"default": {"scopes": ["user-a"], "entities": ["shared"], "autoMemory": false},
		"C:/Git/repo-a": {"scopes": ["repo-a"], "autoMemory": true},
		"C:\\Git\\repo-b": {"scopes": ["-user-a"], "entities": ["other-domain"]},
		"C:/Git/empty-ent": {"entities": []},
		"C:/Git/null-ent": {"entities": null},
		"C:/Git/empty-obj": {},
		"C:/": {"scopes": ["drive-root"]},
		"/home/dev/repo-c": {"scopes": ["linux-repo"], "entities": ["linux-entity"]}
	}`
	cfg, err := parseHookConfig([]byte(raw), "config.json")
	if err != nil {
		t.Fatalf("parseHookConfig failed: %v", err)
	}
	if cfg.autoMemoryEnabledFor(nil) {
		t.Fatal("expected autoMemoryEnabledFor(nil)=false")
	}
	if !cfg.autoMemoryEnabledFor([]string{"C:/Git/repo-a"}) {
		t.Fatal("expected repo-a autoMemory=true to override default=false")
	}
	if cfg.autoMemoryEnabledFor([]string{"C:/Git/empty-obj"}) {
		t.Fatal("expected empty-obj to inherit default autoMemory=false")
	}
	if !slices.Equal(cfg.Default.Scopes, []string{"user-a"}) || !slices.Equal(cfg.Default.Entities, []string{"shared"}) {
		t.Fatalf("unexpected default: %+v", cfg.Default)
	}
	if got := cfg.Dirs["C:/Git/repo-a"]; !slices.Equal(got.Scopes, []string{"repo-a"}) || got.Entities != nil || got.AutoMemory == nil || !*got.AutoMemory {
		t.Fatalf("repo-a = %+v, want Entities==nil AutoMemory==true", got)
	}
	if got := cfg.Dirs[`C:\Git\repo-b`]; !slices.Equal(got.Scopes, []string{"-user-a"}) || !slices.Equal(got.Entities, []string{"other-domain"}) {
		t.Fatalf("repo-b = %+v", got)
	}
	if got := cfg.Dirs["C:/Git/empty-ent"]; got.Entities == nil || len(got.Entities) != 0 {
		t.Fatalf("empty-ent Entities = %#v, want non-nil empty slice", got.Entities)
	}
	if got := cfg.Dirs["C:/Git/null-ent"]; got.Entities != nil {
		t.Fatalf("null-ent Entities = %#v, want nil", got.Entities)
	}
	if _, ok := cfg.Dirs["C:/Git/empty-obj"]; !ok {
		t.Fatal("expected empty-obj in cfg.Dirs")
	}
	if got := cfg.Dirs["C:/Git/empty-obj"]; got.Scopes != nil || got.Entities != nil {
		t.Fatalf("empty-obj = %+v", got)
	}
	if _, ok := cfg.Dirs["C:/"]; !ok {
		t.Fatal("expected C:/ in cfg.Dirs")
	}
	if got := cfg.Dirs["/home/dev/repo-c"]; !slices.Equal(got.Scopes, []string{"linux-repo"}) || !slices.Equal(got.Entities, []string{"linux-entity"}) {
		t.Fatalf("repo-c = %+v", got)
	}
}

func TestParseHookConfigRejectsLegacyAndUnknownKeys(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantSubstr string
	}{
		{"legacy scopes", `{"scopes":["user-a"]}`, "scopes"},
		{"legacy workspaces", `{"workspaces":{"C:/Git/repo-a":["repo-a"]}}`, "workspaces"},
		{"legacy workspaceEntities", `{"workspaceEntities":{"C:/Git/repo-a":["repo-a"]}}`, "workspaceEntities"},
		{"top-level memory", `{"memory":false}`, "memory"},
		{"legacy memory inside default", `{"default":{"memory":false}}`, `unknown key "memory" in "default"`},
		{"legacy memory inside path", `{"C:/Git/repo-a":{"memory":false}}`, `unknown key "memory" in "C:/Git/repo-a"`},
		{"top-level autoMemory", `{"autoMemory":false}`, "autoMemory"},
		{"invalid path autoMemory type", `{"C:/Git/repo-a":{"autoMemory":"false"}}`, "autoMemory"},
		{"relative path", `{"git/repo-a":{"scopes":["repo-a"]}}`, "git/repo-a"},
		{"dot relative path", `{"./repo-a":{}}`, "./repo-a"},
		{"parent relative path", `{"../repo-a":{}}`, "../repo-a"},
		{"tilde path", `{"~/repo-a":{}}`, "~/repo-a"},
		{"bare windows drive", `{"C:":{}}`, "C:"},
		{"drive relative windows path", `{"C:repo-a":{}}`, "C:repo-a"},
		{"unknown top-level key", `{"extra":{}}`, "extra"},
		{"wrong-case default", `{"Default":{}}`, "Default"},
		{"wrong-case autoMemory top-level", `{"AUTOMEMORY":false}`, "AUTOMEMORY"},
		{"wrong-case autoMemory inside default", `{"default":{"AUTOMEMORY":false}}`, "AUTOMEMORY"},
		{"typo inside default", `{"default":{"entites":["shared"]}}`, "entites"},
		{"typo inside path", `{"C:/Git/repo-a":{"scope":["repo-a"]}}`, "scope"},
		{"wrong-case scopes inside path", `{"C:/Git/repo-a":{"Scopes":["repo-a"]}}`, "Scopes"},
		{"wrong-case entities inside default", `{"default":{"Entities":["shared"]}}`, "Entities"},
		{"non-object path value", `{"C:/Git/repo-a":["repo-a"]}`, "C:/Git/repo-a"},
		{"non-object default value", `{"default":["user-a"]}`, "default"},
		{"invalid autoMemory type", `{"default":{"autoMemory":"false"}}`, "autoMemory"},
		{"invalid entities type", `{"default":{"entities":"shared"}}`, "entities"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseHookConfig([]byte(tc.body), "config.json")
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.body)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error %q must contain %q", err.Error(), tc.wantSubstr)
			}
		})
	}
}

func TestEntityFilterDefaultEntitiesAndScopesOnlyPaths(t *testing.T) {
	t.Run("scopes-only and null entities are treated as unmatched when default.entities is unset", func(t *testing.T) {
		cfg, err := parseHookConfig([]byte(`{
			"default": {"scopes": ["user-a"]},
			"C:/Git/repo-a": {"scopes": ["repo-a"]},
			"C:/Git/repo-b": {"scopes": ["repo-b"], "entities": null},
			"C:/Git/repo-c": {"entities": ["entity-c"]},
			"C:/Git/repo-d": {"entities": []}
		}`), "config.json")
		if err != nil {
			t.Fatal(err)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-a"}); r || len(d) != 0 {
			t.Fatalf("scopes-only = (%v, %v), want (false, nil)", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-b"}); r || len(d) != 0 {
			t.Fatalf("null entities = (%v, %v), want (false, nil)", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-c", "C:/Git/repo-a"}); r || len(d) != 0 {
			t.Fatalf("multi-root with scopes-only = (%v, %v), want (false, nil)", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-c", "C:/Git/repo-d"}); !r || !slices.Equal(d, []string{"entity-c"}) {
			t.Fatalf("multi-root entity-c + [] = (%v, %v), want (true, [entity-c])", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-d"}); !r || len(d) != 0 {
			t.Fatalf("explicit [] = (%v, %v), want (true, nil)", r, d)
		}
		add, excl := resolveConfiguredScopeSets(cfg, []string{"C:/Git/repo-a"})
		if !slices.Equal(add, []string{"repo-a", "user-a"}) || len(excl) != 0 {
			t.Fatalf("scopes-only scope resolution = (%v, %v)", add, excl)
		}
	})

	t.Run("default.entities applies everywhere and unions path entities", func(t *testing.T) {
		cfg, err := parseHookConfig([]byte(`{
			"default": {"entities": ["shared"]},
			"C:/Git/repo-a": {"scopes": ["repo-a"]},
			"C:/Git/repo-b": {"entities": ["entity-b"]},
			"C:/Git/repo-c": {"entities": []}
		}`), "config.json")
		if err != nil {
			t.Fatal(err)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, nil); !r || !slices.Equal(d, []string{"shared"}) {
			t.Fatalf("empty workDirs = (%v, %v), want (true, [shared])", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"   "}); !r || !slices.Equal(d, []string{"shared"}) {
			t.Fatalf("whitespace workDir = (%v, %v), want (true, [shared])", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Unregistered"}); !r || !slices.Equal(d, []string{"shared"}) {
			t.Fatalf("unregistered = (%v, %v), want (true, [shared])", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-a"}); !r || !slices.Equal(d, []string{"shared"}) {
			t.Fatalf("scopes-only with default.entities = (%v, %v), want (true, [shared])", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-b"}); !r || !slices.Equal(d, []string{"entity-b", "shared"}) {
			t.Fatalf("union with default.entities = (%v, %v), want (true, [entity-b shared])", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-c"}); !r || !slices.Equal(d, []string{"shared"}) {
			t.Fatalf("empty path entities with default.entities = (%v, %v), want (true, [shared])", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-b", "C:/Unregistered"}); !r || !slices.Equal(d, []string{"entity-b", "shared"}) {
			t.Fatalf("multi-root partial match with default.entities = (%v, %v), want (true, [entity-b shared])", r, d)
		}
	})

	t.Run("default.entities empty array restricts unregistered dirs to zero items", func(t *testing.T) {
		cfg, err := parseHookConfig([]byte(`{
			"default": {"entities": []},
			"C:/Git/repo-a": {"entities": ["entity-a"]}
		}`), "config.json")
		if err != nil {
			t.Fatal(err)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, nil); !r || len(d) != 0 {
			t.Fatalf("empty workDirs = (%v, %v), want (true, nil)", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Unregistered"}); !r || len(d) != 0 {
			t.Fatalf("unregistered = (%v, %v), want (true, nil)", r, d)
		}
		if r, d := resolveConfiguredEntityFilter(cfg, []string{"C:/Git/repo-a"}); !r || !slices.Equal(d, []string{"entity-a"}) {
			t.Fatalf("repo-a = (%v, %v), want (true, [entity-a])", r, d)
		}
	})
}

func TestParseHookConfigRejectsDuplicateNormalizedDirKeys(t *testing.T) {
	cases := []struct {
		name string
		body string
		keyA string
		keyB string
	}{
		{
			name: "slash vs backslash",
			body: `{"C:/Git/repo-a":{"scopes":["a"]},"C:\\Git\\repo-a":{"scopes":["b"]}}`,
			keyA: "C:/Git/repo-a",
			keyB: `C:\Git\repo-a`,
		},
		{
			name: "trailing slash",
			body: `{"/home/dev/repo-a":{"scopes":["a"]},"/home/dev/repo-a/":{"scopes":["b"]}}`,
			keyA: "/home/dev/repo-a",
			keyB: "/home/dev/repo-a/",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseHookConfig([]byte(tc.body), "config.json")
			if err == nil {
				t.Fatalf("expected duplicate error for %s, got nil", tc.body)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("%q", tc.keyA)) || !strings.Contains(err.Error(), fmt.Sprintf("%q", tc.keyB)) {
				t.Fatalf("error %q must contain both %q and %q", err.Error(), tc.keyA, tc.keyB)
			}
		})
	}
}

func TestHookProjectDirSelection(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfgBody := `{"default":{"scopes":["user-a"]},"C:/Git/repo-a":{"scopes":["repo-a"],"entities":["entity-a"]}}`
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "hook.log")
	stateDir := filepath.Join(dir, "state")
	noCred := filepath.Join(dir, "no-neo4j.txt")

	runHook := func(action, sessionID, stdin string) hookLogEntry {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if err := run([]string{"hook", action, "-config", cfgPath, "-state-dir", stateDir, "-credentials", noCred, "-log", logPath}, strings.NewReader(stdin), &stdout, &stderr); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return readLastJSONLog(t, filepath.Join(dir, "logs", sessionID+".jsonl"))
	}

	t.Run("claude uses CLAUDE_PROJECT_DIR over subdir cwd", func(t *testing.T) {
		t.Setenv("CLAUDE_PROJECT_DIR", "C:/Git/repo-a")
		eStart := runHook("claude-session-start", "c-env-start", `{"session_id":"c-env-start","cwd":"C:/Git/repo-a/sub","source":"startup"}`)
		if !slices.Equal(eStart.ActiveScopes, []string{"repo-a", "user-a"}) || !eStart.EntityFilter || !slices.Equal(eStart.ActiveEntities, []string{"entity-a"}) {
			t.Fatalf("claude-session-start log = %+v", eStart)
		}
		ePrompt := runHook("claude-user-prompt", "c-env-prompt", `{"session_id":"c-env-prompt","cwd":"C:/Git/repo-a/sub","prompt":"응"}`)
		if !slices.Equal(ePrompt.ActiveScopes, []string{"repo-a", "user-a"}) || !ePrompt.EntityFilter || !slices.Equal(ePrompt.ActiveEntities, []string{"entity-a"}) {
			t.Fatalf("claude-user-prompt log = %+v", ePrompt)
		}
	})

	t.Run("claude falls back to cwd when CLAUDE_PROJECT_DIR is unset", func(t *testing.T) {
		t.Setenv("CLAUDE_PROJECT_DIR", "")
		eExact := runHook("claude-user-prompt", "c-cwd-exact", `{"session_id":"c-cwd-exact","cwd":"C:/Git/repo-a","prompt":"응"}`)
		if !slices.Equal(eExact.ActiveScopes, []string{"repo-a", "user-a"}) || !eExact.EntityFilter || !slices.Equal(eExact.ActiveEntities, []string{"entity-a"}) {
			t.Fatalf("exact cwd log = %+v", eExact)
		}
		eSub := runHook("claude-user-prompt", "c-cwd-sub", `{"session_id":"c-cwd-sub","cwd":"C:/Git/repo-a/sub","prompt":"응"}`)
		if !slices.Equal(eSub.ActiveScopes, []string{"user-a"}) || eSub.EntityFilter || len(eSub.ActiveEntities) != 0 {
			t.Fatalf("subdir cwd log = %+v", eSub)
		}
	})

	t.Run("agy and codex ignore CLAUDE_PROJECT_DIR", func(t *testing.T) {
		t.Setenv("CLAUDE_PROJECT_DIR", "C:/Git/repo-a")
		eAgyStart := runHook("agy-session-start", "a-env-start", `{"conversationId":"a-env-start","workspacePaths":["C:/Git/repo-a/sub"]}`)
		if !slices.Equal(eAgyStart.ActiveScopes, []string{"user-a"}) || eAgyStart.EntityFilter {
			t.Fatalf("agy-session-start log = %+v", eAgyStart)
		}
		eAgyPrompt := runHook("agy-pre-invocation", "a-env-prompt", `{"conversationId":"a-env-prompt","workspacePaths":["C:/Git/repo-a/sub"],"lastUserInput":"응"}`)
		if !slices.Equal(eAgyPrompt.ActiveScopes, []string{"user-a"}) || eAgyPrompt.EntityFilter {
			t.Fatalf("agy-pre-invocation log = %+v", eAgyPrompt)
		}
		eCodex := runHook("codex-session-start", "x-env-start", `{"session_id":"x-env-start","cwd":"C:/Git/repo-a/sub","source":"startup"}`)
		if !slices.Equal(eCodex.ActiveScopes, []string{"user-a"}) || eCodex.EntityFilter {
			t.Fatalf("codex-session-start log = %+v", eCodex)
		}
	})
}

func TestPromptHookRejectsInvalidSchemaAndKeepsState(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"default":{"entites":["shared"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	scratchDir := filepath.Join(dir, "scratch")
	statePath, _ := resolveSessionStatePath(false, scratchDir, "s-schema", "")
	if err := saveSessionState(statePath, sessionState{
		Scopes:          []string{"user-a", "host-a"},
		ExcludedScopes:  []string{"user-a"},
		EntityFilter:    true,
		DefaultEntities: []string{"other-domain"},
	}); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "hook.log")
	var stdout, stderr bytes.Buffer
	in := `{"session_id":"s-schema","scratchpad_dir":` + mustJSON(t, scratchDir) + `,"prompt":"응"}`
	if err := run([]string{"hook", "claude-user-prompt", "-config", cfgPath, "-log", logPath}, strings.NewReader(in), &stdout, &stderr); err != nil {
		t.Fatalf("hook must fail open: %v", err)
	}
	if !strings.Contains(stderr.String(), "parse hook config") || !strings.Contains(stderr.String(), "entites") {
		t.Fatalf("stderr = %q, want parse hook config and entites", stderr.String())
	}
	entry := readLastJSONLog(t, filepath.Join(dir, "logs", "s-schema.jsonl"))
	if entry.Status != "error" || !strings.Contains(entry.Error, "entites") {
		t.Fatalf("log = %+v, want error containing entites", entry)
	}
	st, err := loadSessionState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.ExcludedScopes, []string{"user-a"}) || !st.EntityFilter || !slices.Equal(st.DefaultEntities, []string{"other-domain"}) {
		t.Fatalf("invalid schema must keep previous state, got %+v", st)
	}
}
