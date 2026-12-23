package claudecli

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCodexQueryArgs(t *testing.T) {
	promptPath := filepath.Join("some dir", "prompt.md")
	schemaPath := filepath.Join("some dir", "schema.json")
	want := []string{
		"exec", "-m", "gpt-6.2-sol", "--effort", "low",
		"--ephemeral", "--ignore-user-config", "--ignore-rules",
		"--skip-git-repo-check", "-s", "read-only", "--web-search", "disabled",
		"--no-subagents", "--json",
		"--disable", "hooks", "--disable", "shell_tool", "--disable", "plugins",
		"--disable", "remote_plugin", "--disable", "browser_use",
		"--disable", "browser_use_external", "--disable", "computer_use",
		"--disable", "in_app_browser", "--disable", "image_generation",
		"--disable", "view_image", "--disable", "shell_snapshot", "--disable", "multi_agent",
		"-c", "project_doc_max_bytes=0", "-c", "skills.include_instructions=false",
		"-c", "include_permissions_instructions=false", "-c", "include_environment_context=false",
		"-c", "model_instructions_file=" + strconv.Quote(promptPath),
		"--output-schema", schemaPath, "-",
	}
	if got := codexQueryArgs(promptPath, schemaPath); !slices.Equal(got, want) {
		t.Fatalf("codexQueryArgs() =\n%v\nwant\n%v", got, want)
	}
}

func TestReadCodexQueryResult(t *testing.T) {
	const (
		first = `{"type":"item.completed","item":{"type":"agent_message","text":"{\"entities\":[\"old\"],\"queries\":[]}"}}`
		last  = `{"type":"item.completed","item":{"type":"agent_message","text":"{\"entities\":[\"a\"],\"queries\":[\"q1\"]}"}}`
		retry = `{"type":"error","message":"retrying"}`
		done  = `{"type":"turn.completed","usage":{"input_tokens":8110,"cached_input_tokens":5120,"cache_write_input_tokens":100,"output_tokens":33,"reasoning_output_tokens":7}}`
	)
	got, metrics, terminal, err := readCodexQueryResult(strings.NewReader(strings.Join([]string{first, retry, last, done}, "\n")))
	if err != nil || !terminal || !slices.Equal(got.Entities, []string{"a"}) || !slices.Equal(got.Queries, []string{"q1"}) {
		t.Fatalf("got %+v, terminal=%v err=%v", got, terminal, err)
	}
	if u := metrics.Tokens; u.InputTokens != 2890 || u.CacheReadInputTokens != 5120 || u.CacheCreation5m() != 100 || u.CacheCreation1h() != 0 || u.OutputTokens != 33 || metrics.CostUSD != 0 {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}

	for _, tc := range []struct {
		name     string
		stream   string
		terminal bool
		wantErr  string
	}{
		{"failed", first + "\n" + retry + "\n" + `{"type":"turn.failed","error":{"message":"rate limited"}}`, true, "rate limited"},
		{"no terminal event", first + "\n" + retry, false, "exited without"},
		{"missing message", done, true, "parse codex query payload"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, terminal, err := readCodexQueryResult(strings.NewReader(tc.stream))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || terminal != tc.terminal {
				t.Fatalf("terminal=%v err=%v", terminal, err)
			}
		})
	}
}

func TestRunCodexQueryCommandReturnsOnTurnCompletedAndCleansUp(t *testing.T) {
	bin := buildFakeQueryCLI(t)
	dir := t.TempDir()
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	t.Setenv("TMPDIR", dir)

	assertClean := func(t *testing.T) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Fatalf("temporary query directories = %v, err=%v", entries, err)
		}
	}
	start := time.Now()
	got, metrics, cleanup, err := runCodexQueryCommand(t.Context(), bin, QueryInput{Prompt: "linger"}, 5*time.Second)
	t.Cleanup(cleanup)
	if err != nil || time.Since(start) >= 2*time.Second {
		t.Fatalf("query did not return early: elapsed=%s err=%v", time.Since(start), err)
	}
	if !slices.Equal(got.Entities, []string{"mem4j"}) || !slices.Equal(got.Queries, []string{"timeout"}) || metrics.Tokens.InputTokens != 2990 {
		t.Fatalf("result=%+v metrics=%+v", got, metrics)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "mem4j-codex-query-") {
		t.Fatalf("query directory missing before cleanup: %v, err=%v", entries, err)
	}
	cleanup()
	assertClean(t)

	for _, tc := range []struct {
		prompt  string
		bin     string
		timeout time.Duration
		wantErr string
	}{
		{"fail", bin, 5 * time.Second, "rate limited"},
		{"exit", bin, 5 * time.Second, "exited without"},
		{"hang", bin, 150 * time.Millisecond, "timed out"},
		{"start", filepath.Join(dir, "missing-cli"), 5 * time.Second, "start"},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			_, _, cleanup, err := runCodexQueryCommand(t.Context(), tc.bin, QueryInput{Prompt: tc.prompt}, tc.timeout)
			defer cleanup()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q error, got %v", tc.wantErr, err)
			}
			assertClean(t)
		})
	}
}
