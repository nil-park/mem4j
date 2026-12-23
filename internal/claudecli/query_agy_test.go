package claudecli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAgyQueryAgentFileArgsAndStdin(t *testing.T) {
	dir := filepath.Join("tmp", "agent dir")
	wantArgs := []string{
		"--no-server",
		"--add-dir", dir,
		"--agent", "mem4j-query",
		"--model", "gemini-helium-low",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
	}
	gotArgs := agyQueryArgs(dir)
	if !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("agyQueryArgs() =\n%v\nwant\n%v", gotArgs, wantArgs)
	}
	if slices.Contains(gotArgs, "--json-schema") {
		t.Fatal("agyQueryArgs must not include --json-schema")
	}

	agent := buildAgyQueryAgentFile()
	for _, want := range []string{
		"name: mem4j-query",
		"description:",
		"mainAgent: true",
		"subagent: false",
		"tools: []",
		"excludeDefaultComponents: true",
		"inheritCustomizations: false",
		strings.TrimSpace(querySystemPrompt),
	} {
		if !strings.Contains(agent, want) {
			t.Fatalf("agent file missing %q:\n%s", want, agent)
		}
	}

	rawStdin, err := buildAgyQueryStdin(QueryInput{
		Entities: []string{"repo-a"},
		Prompt:   "a < b & c > d",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(rawStdin, "\n") != 1 || !strings.HasSuffix(rawStdin, "\n") {
		t.Fatalf("expected single NDJSON line, got %q", rawStdin)
	}
	if strings.Contains(rawStdin, `\u003c`) || strings.Contains(rawStdin, `\u003e`) || strings.Contains(rawStdin, `\u0026`) {
		t.Fatalf("stdin must not HTML-escape characters: %s", rawStdin)
	}
	var env struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(rawStdin), &env); err != nil {
		t.Fatalf("unmarshal stdin: %v", err)
	}
	if env.Event != "user" || !strings.Contains(env.Message.Content, "<current_user_prompt>a < b & c > d</current_user_prompt>") {
		t.Fatalf("unexpected stdin envelope: %+v", env)
	}
}

func TestIsUUID(t *testing.T) {
	for _, valid := range []string{
		"123e4567-e89b-12d3-a456-426614174000",
		"ABCDEF01-2345-6789-abcd-ef0123456789",
	} {
		if !isUUID(valid) {
			t.Errorf("isUUID(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{
		"",
		"not-a-uuid",
		"../123e4567-e89b-12d3-a456-426614174000",
		"123e4567-e89b-12d3-a456-42661417400g",
		"123e4567e89b12d3a456426614174000",
		"123e4567-e89b-12d3-a456-426614174000 ",
	} {
		if isUUID(invalid) {
			t.Errorf("isUUID(%q) = true, want false", invalid)
		}
	}
}

func TestReadAgyQueryResult(t *testing.T) {
	const convID = "123e4567-e89b-12d3-a456-426614174000"
	stream := strings.Join([]string{
		`{"event":"init","conversation_id":"` + convID + `"}`,
		`{not valid json`,
		`{"event":"result"}`,
		`{"event":"result","result":{"status":"SUCCESS","response":"{\"entities\":[\"repo-a\"],\"queries\":[\"hook timeout\"]}","usage":{"input_tokens":1200,"cache_read_tokens":3400,"output_tokens":56,"thinking_tokens":20}}}`,
	}, "\n") + "\n"
	var seenID string
	got, metrics, terminal, err := readAgyQueryResult(strings.NewReader(stream), func(id string) { seenID = id })
	if err != nil || !terminal || seenID != convID {
		t.Fatalf("got=%+v terminal=%v seenID=%q err=%v", got, terminal, seenID, err)
	}
	if !slices.Equal(got.Entities, []string{"repo-a"}) || !slices.Equal(got.Queries, []string{"hook timeout"}) {
		t.Fatalf("unexpected result: %+v", got)
	}
	if u := metrics.Tokens; u.InputTokens != 1200 || u.CacheReadInputTokens != 3400 || u.OutputTokens != 56 || u.CacheCreation5m() != 0 || u.CacheCreation1h() != 0 || metrics.CostUSD != 0 {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}

	for _, tc := range []struct {
		name     string
		stream   string
		terminal bool
		wantErr  string
	}{
		{
			name:     "error status with message",
			stream:   `{"event":"result","result":{"status":"ERROR","error":"quota exceeded"}}`,
			terminal: true,
			wantErr:  "quota exceeded",
		},
		{
			name:     "error status without message",
			stream:   `{"event":"result","result":{"status":"CANCELLED"}}`,
			terminal: true,
			wantErr:  "CANCELLED",
		},
		{
			name:     "missing result",
			stream:   `{"event":"init","conversation_id":"` + convID + `"}`,
			terminal: false,
			wantErr:  "exited without result event",
		},
		{
			name:     "malformed response payload",
			stream:   `{"event":"result","result":{"status":"SUCCESS","response":"{bad"}}`,
			terminal: true,
			wantErr:  "parse agy query payload",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, terminal, err := readAgyQueryResult(strings.NewReader(tc.stream), nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || terminal != tc.terminal {
				t.Fatalf("terminal=%v err=%v, want terminal=%v containing %q", terminal, err, tc.terminal, tc.wantErr)
			}
		})
	}
}

func buildFakeAgyCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	exeName := "fake-agy"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	bin := filepath.Join(dir, exeName)
	code := `package main
import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)
func main() {
	if len(os.Args) >= 4 && os.Args[1] == "conversations" && os.Args[2] == "clean" {
		if logPath := os.Getenv("FAKE_AGY_CLEAN_LOG"); logPath != "" {
			f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
				_ = f.Close()
			}
		}
		if os.Getenv("FAKE_AGY_CLEAN_FAIL") == "1" {
			os.Exit(1)
		}
		return
	}
	var addDir, agent, model, inFmt, outFmt string
	for i := 1; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--add-dir":
			addDir = os.Args[i+1]; i++
		case "--agent":
			agent = os.Args[i+1]; i++
		case "--model":
			model = os.Args[i+1]; i++
		case "--input-format":
			inFmt = os.Args[i+1]; i++
		case "--output-format":
			outFmt = os.Args[i+1]; i++
		case "--json-schema":
			panic("unexpected --json-schema")
		}
	}
	if agent != "mem4j-query" || model != "gemini-helium-low" || inFmt != "stream-json" || outFmt != "stream-json" {
		panic("unexpected args: " + strings.Join(os.Args, " "))
	}
	agentBytes, err := os.ReadFile(filepath.Join(addDir, ".agents", "agents", "mem4j-query.md"))
	if err != nil || !strings.Contains(string(agentBytes), "inheritCustomizations: false") || !strings.Contains(string(agentBytes), "You choose what to look up") {
		panic("missing or invalid agent file")
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		panic(err)
	}
	var env struct {
		Event   string ` + "`json:\"event\"`" + `
		Message struct {
			Content string ` + "`json:\"content\"`" + `
		} ` + "`json:\"message\"`" + `
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Event != "user" {
		panic("invalid stdin event: " + string(raw))
	}
	convID := os.Getenv("FAKE_AGY_CONV_ID")
	fmt.Printf("{\"event\":\"init\",\"conversation_id\":%q}\n", convID)
	switch {
	case strings.Contains(env.Message.Content, "<current_user_prompt>hang"):
		time.Sleep(10 * time.Second)
		return
	case strings.Contains(env.Message.Content, "<current_user_prompt>error"):
		fmt.Println("{\"event\":\"result\",\"result\":{\"status\":\"ERROR\",\"error\":\"rate limited\"}}")
		return
	case strings.Contains(env.Message.Content, "<current_user_prompt>exit"):
		return
	}
	fmt.Println("malformed line")
	fmt.Println("{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"{\\\"entities\\\":[\\\"repo-a\\\"],\\\"queries\\\":[\\\"timeout\\\"]}\",\"usage\":{\"input_tokens\":1000,\"cache_read_tokens\":2000,\"output_tokens\":300}}}")
	time.Sleep(5 * time.Second)
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake agy cli failed: %v\n%s", err, out)
	}
	return bin
}

func TestRunAgyQueryCommandLifecycleAndCleanup(t *testing.T) {
	bin := buildFakeAgyCLI(t)
	const validID = "123e4567-e89b-12d3-a456-426614174000"

	newEnv := func(t *testing.T, convID string) (tmpDir, brainDir, cleanLog string) {
		t.Helper()
		tmpDir = t.TempDir()
		brainDir = t.TempDir()
		cleanLog = filepath.Join(t.TempDir(), "clean.log")
		t.Setenv("TMP", tmpDir)
		t.Setenv("TEMP", tmpDir)
		t.Setenv("TMPDIR", tmpDir)
		t.Setenv("FAKE_AGY_CONV_ID", convID)
		t.Setenv("FAKE_AGY_CLEAN_LOG", cleanLog)
		t.Setenv("FAKE_AGY_CLEAN_FAIL", "")
		if err := os.MkdirAll(filepath.Join(brainDir, validID), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(brainDir, "keep-me"), 0o700); err != nil {
			t.Fatal(err)
		}
		return tmpDir, brainDir, cleanLog
	}

	assertDirEmpty := func(t *testing.T, dir string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Fatalf("temp dir %s not empty: %v, err=%v", dir, entries, err)
		}
	}

	t.Run("success returns early and cleans up in background", func(t *testing.T) {
		tmpDir, brainDir, cleanLog := newEnv(t, validID)
		start := time.Now()
		got, metrics, cleanup, err := runAgyQueryCommand(t.Context(), bin, brainDir, QueryInput{Prompt: "linger"}, 5*time.Second)
		elapsed := time.Since(start)
		if err != nil || elapsed >= 2*time.Second {
			t.Fatalf("query did not return early: elapsed=%s err=%v", elapsed, err)
		}
		if !slices.Equal(got.Entities, []string{"repo-a"}) || !slices.Equal(got.Queries, []string{"timeout"}) || metrics.Tokens.InputTokens != 1000 || metrics.Tokens.CacheReadInputTokens != 2000 || metrics.Tokens.OutputTokens != 300 {
			t.Fatalf("result=%+v metrics=%+v", got, metrics)
		}
		cleanup()
		assertDirEmpty(t, tmpDir)
		logBytes, err := os.ReadFile(cleanLog)
		if err != nil || strings.TrimSpace(string(logBytes)) != "conversations clean -y "+validID {
			t.Fatalf("clean log = %q, err=%v", string(logBytes), err)
		}
		if _, err := os.Stat(filepath.Join(brainDir, validID)); !os.IsNotExist(err) {
			t.Fatalf("expected brain/%s removed, err=%v", validID, err)
		}
		if _, err := os.Stat(filepath.Join(brainDir, "keep-me")); err != nil {
			t.Fatalf("unrelated brain dir deleted: %v", err)
		}
	})

	t.Run("cleanup failure does not fail successful query", func(t *testing.T) {
		tmpDir, brainDir, cleanLog := newEnv(t, validID)
		t.Setenv("FAKE_AGY_CLEAN_FAIL", "1")
		got, _, cleanup, err := runAgyQueryCommand(t.Context(), bin, brainDir, QueryInput{Prompt: "linger"}, 5*time.Second)
		cleanup()
		if err != nil || !slices.Equal(got.Entities, []string{"repo-a"}) {
			t.Fatalf("cleanup failure affected result: got=%+v err=%v", got, err)
		}
		assertDirEmpty(t, tmpDir)
		if _, err := os.Stat(cleanLog); err != nil {
			t.Fatalf("expected clean attempted: %v", err)
		}
		if _, err := os.Stat(filepath.Join(brainDir, validID)); !os.IsNotExist(err) {
			t.Fatalf("expected brain/%s removed even after clean failure", validID)
		}
	})

	t.Run("non-uuid conversation id skips clean and brain delete", func(t *testing.T) {
		tmpDir, brainDir, cleanLog := newEnv(t, "../keep-me")
		_, _, cleanup, err := runAgyQueryCommand(t.Context(), bin, brainDir, QueryInput{Prompt: "badid"}, 5*time.Second)
		cleanup()
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		assertDirEmpty(t, tmpDir)
		if _, err := os.Stat(cleanLog); !os.IsNotExist(err) {
			t.Fatalf("clean must not run for non-UUID id")
		}
		if _, err := os.Stat(filepath.Join(brainDir, "keep-me")); err != nil {
			t.Fatalf("keep-me dir deleted: %v", err)
		}
		if _, err := os.Stat(filepath.Join(brainDir, validID)); err != nil {
			t.Fatalf("validID dir deleted: %v", err)
		}
	})

	for _, tc := range []struct {
		prompt    string
		timeout   time.Duration
		cancelCtx bool
		wantErr   string
	}{
		{"error", 5 * time.Second, false, "rate limited"},
		{"exit", 5 * time.Second, false, "exited without result event"},
		{"hang", 150 * time.Millisecond, false, "timed out"},
		{"hang", 5 * time.Second, true, context.Canceled.Error()},
	} {
		t.Run(tc.prompt+"/cancel="+boolStr(tc.cancelCtx), func(t *testing.T) {
			tmpDir, brainDir, cleanLog := newEnv(t, validID)
			ctx := t.Context()
			if tc.cancelCtx {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				go func() {
					time.Sleep(150 * time.Millisecond)
					cancel()
				}()
			}
			_, _, cleanup, err := runAgyQueryCommand(ctx, bin, brainDir, QueryInput{Prompt: tc.prompt}, tc.timeout)
			cleanup()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q, got %v", tc.wantErr, err)
			}
			assertDirEmpty(t, tmpDir)
			logBytes, err := os.ReadFile(cleanLog)
			if err != nil || strings.TrimSpace(string(logBytes)) != "conversations clean -y "+validID {
				t.Fatalf("clean log = %q, err=%v", string(logBytes), err)
			}
			if _, err := os.Stat(filepath.Join(brainDir, validID)); !os.IsNotExist(err) {
				t.Fatalf("expected brain/%s removed on error", validID)
			}
		})
	}
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
