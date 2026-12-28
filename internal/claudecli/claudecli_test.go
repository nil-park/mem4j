package claudecli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/query"
)

func TestQueryArgs(t *testing.T) {
	want := []string{
		"-p",
		"--model", "sonnet",
		"--effort", "low",
		"--no-session-persistence",
		"--strict-mcp-config",
		"--settings", DisableAllHooksSettings,
		"--setting-sources", "",
		"--tools", "",
		"--system-prompt", strings.TrimSpace(querySystemPrompt),
		"--output-format", "stream-json",
		"--verbose",
	}
	got := QueryArgs()
	if !slices.Equal(got, want) {
		t.Fatalf("QueryArgs() =\n  %v\nwant:\n  %v", got, want)
	}
	if !strings.Contains(querySystemPrompt, "mem4j") || !strings.Contains(querySystemPrompt, "overlapping") {
		t.Fatalf("querySystemPrompt missing overlapping-entity rule:\n%s", querySystemPrompt)
	}
}

func TestParseQueryOutput(t *testing.T) {
	valid := []struct {
		name string
		raw  string
		want QueryResult
	}{
		{
			name: "plain json",
			raw:  `{"entities":["mem4j","mem4j 리포지토리"],"queries":["hook timeout"]}`,
			want: QueryResult{Entities: []string{"mem4j", "mem4j 리포지토리"}, Queries: []string{"hook timeout"}},
		},
		{
			name: "empty arrays",
			raw:  `{"entities":[],"queries":[]}`,
			want: QueryResult{Entities: []string{}, Queries: []string{}},
		},
		{
			name: "fenced json",
			raw:  "```json\n{\"entities\":[\"mem4j\"],\"queries\":[]}\n```",
			want: QueryResult{Entities: []string{"mem4j"}, Queries: []string{}},
		},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseQueryOutput(tc.raw)
			if err != nil {
				t.Fatalf("ParseQueryOutput failed: %v", err)
			}
			if !slices.Equal(got.Entities, tc.want.Entities) || !slices.Equal(got.Queries, tc.want.Queries) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"malformed", "{bad"},
		{"missing queries", `{"entities":[]}`},
		{"missing entities", `{"queries":[]}`},
		{"null entities", `{"entities":null,"queries":[]}`},
		{"wrong element type", `{"entities":[1],"queries":[]}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseQueryOutput(tc.raw); err == nil {
				t.Fatalf("expected error for %s, got %+v", tc.name, got)
			}
		})
	}
}

func TestReadQueryResultStreamJSON(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"system","subtype":"init"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"{\"entities\":[\"a\"],\"queries\":[]}"}]}}`,
		`{"type":"result","is_error":false,"result":"{\"entities\":[\"a\"],\"queries\":[\"q1\"]}","usage":{"input_tokens":12,"cache_creation_input_tokens":34,"cache_read_input_tokens":56,"output_tokens":7},"total_cost_usd":0.0031}`,
	}, "\n") + "\n"
	got, metrics, gotRes, err := readQueryResult(strings.NewReader(stream))
	if err != nil || !gotRes {
		t.Fatalf("unexpected err=%v gotRes=%v", err, gotRes)
	}
	if !slices.Equal(got.Entities, []string{"a"}) || !slices.Equal(got.Queries, []string{"q1"}) {
		t.Fatalf("got %+v", got)
	}
	if metrics.Tokens.InputTokens != 12 || metrics.Tokens.CacheCreation1h() != 34 || metrics.Tokens.CacheReadInputTokens != 56 || metrics.Tokens.OutputTokens != 7 || metrics.CostUSD != 0.0031 {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}

	errStream := `{"type":"result","is_error":true,"result":"rate limited","usage":{"input_tokens":5,"output_tokens":1},"total_cost_usd":0.001}` + "\n"
	_, errMetrics, gotRes, err := readQueryResult(strings.NewReader(errStream))
	if err == nil || !gotRes || errMetrics.CostUSD != 0.001 || errMetrics.Tokens.InputTokens != 5 {
		t.Fatalf("error stream: err=%v gotRes=%v metrics=%+v", err, gotRes, errMetrics)
	}

	if _, _, gotRes, err := readQueryResult(strings.NewReader(`{"type":"system"}` + "\n")); err == nil || gotRes {
		t.Fatalf("expected missing result error, got gotRes=%v err=%v", gotRes, err)
	}
}

func TestRunQueryCommandReturnsOnResultAndCleansUp(t *testing.T) {
	bin := buildFakeQueryCLI(t)
	start := time.Now()
	got, metrics, cleanup, err := runQueryCommand(t.Context(), bin, []string{"linger"}, "", 5*time.Second, readQueryResult)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("runQueryCommand failed: %v", err)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("expected early return on result event, took %s", elapsed)
	}
	if !slices.Equal(got.Entities, []string{"mem4j"}) || !slices.Equal(got.Queries, []string{"timeout"}) {
		t.Fatalf("got %+v", got)
	}
	if metrics.CostUSD != 0.0025 {
		t.Fatalf("cost = %v, want 0.0025", metrics.CostUSD)
	}
	cleanup()

	if _, _, _, err := runQueryCommand(t.Context(), bin, []string{"hang"}, "", 150*time.Millisecond, readQueryResult); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func buildFakeQueryCLI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	exeName := "fake-query"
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
	if len(os.Args) > 1 && os.Args[1] == "exec" {
		var schemaPath string
		for i, arg := range os.Args {
			if arg == "--output-schema" {
				schemaPath = os.Args[i+1]
			}
		}
		schema, err := os.ReadFile(schemaPath)
		if err != nil || !json.Valid(schema) {
			panic("missing query schema")
		}
		prompt, err := os.ReadFile(filepath.Join(filepath.Dir(schemaPath), "prompt.md"))
		if err != nil || !strings.Contains(string(prompt), "You choose what to look up") {
			panic("missing system prompt")
		}
		input, err := io.ReadAll(os.Stdin)
		if err != nil {
			panic(err)
		}
		switch {
		case strings.Contains(string(input), "<current_user_prompt>hang"):
			time.Sleep(10 * time.Second)
			return
		case strings.Contains(string(input), "<current_user_prompt>fail"):
			fmt.Println("{\"type\":\"turn.failed\",\"error\":{\"message\":\"rate limited\"}}")
			return
		case strings.Contains(string(input), "<current_user_prompt>exit"):
			return
		}
		fmt.Println("{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"{\\\"entities\\\":[\\\"mem4j\\\"],\\\"queries\\\":[\\\"timeout\\\"]}\"}}")
		fmt.Println("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":8110,\"cached_input_tokens\":5120,\"output_tokens\":33}}")
		time.Sleep(5 * time.Second)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "hang" {
		time.Sleep(10 * time.Second)
		return
	}
	fmt.Println("{\"type\":\"result\",\"is_error\":false,\"result\":\"{\\\"entities\\\":[\\\"mem4j\\\"],\\\"queries\\\":[\\\"timeout\\\"]}\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5},\"total_cost_usd\":0.0025}")
	time.Sleep(5 * time.Second)
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake query cli failed: %v\n%s", err, out)
	}
	return fmt.Sprintf("%s", bin)
}

func TestBuildQueryInput(t *testing.T) {
	input := query.BuildInput(QueryInput{
		Entities:        []string{"mem4j", "mem4j 리포지토리"},
		DefaultEntities: []string{"mem4j"},
		ActiveScopes:    []string{"코드 작성"},
		WorkingDir:      "C:/Git/mem4j",
		Turns: []QueryTurn{
			{User: "상태 파일 잠금 확인해줘", Assistant: "hook_state_lock.go를 확인했습니다."},
		},
		Prompt: "이거 왜 안됨?",
	})
	for _, want := range []string{
		"<entities>\nmem4j\nmem4j 리포지토리\n</entities>",
		"<default_entities>\nmem4j\n</default_entities>",
		"<active_scopes>\n코드 작성\n</active_scopes>",
		"<working_directory>C:/Git/mem4j</working_directory>",
		"<user>상태 파일 잠금 확인해줘</user>",
		"<assistant>hook_state_lock.go를 확인했습니다.</assistant>",
		"<current_user_prompt>이거 왜 안됨?</current_user_prompt>",
	} {
		if !strings.Contains(input, want) {
			t.Fatalf("BuildQueryInput missing %q:\n%s", want, input)
		}
	}
}
