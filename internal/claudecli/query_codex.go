package claudecli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const CodexQueryModel = "gpt-6.2-sol"

const codexQuerySchema = `{
  "type": "object",
  "properties": {
    "entities": {"type": "array", "items": {"type": "string"}},
    "queries": {"type": "array", "items": {"type": "string"}}
  },
  "required": ["entities", "queries"],
  "additionalProperties": false
}`

func codexQueryArgs(promptPath, schemaPath string) []string {
	// Both recursion guards are required: otherwise codex exec can run the
	// mem4j hook again and recursively invoke itself.
	return []string{
		"exec", "-m", CodexQueryModel, "--effort", QueryEffort,
		"--ephemeral", "--ignore-user-config", "--ignore-rules",
		"--skip-git-repo-check", "-s", "read-only", "--web-search", "disabled",
		"--no-subagents", "--json",
		"--disable", "hooks",
		"--disable", "shell_tool",
		"--disable", "plugins",
		"--disable", "remote_plugin",
		"--disable", "browser_use",
		"--disable", "browser_use_external",
		"--disable", "computer_use",
		"--disable", "in_app_browser",
		"--disable", "image_generation",
		"--disable", "view_image",
		"--disable", "shell_snapshot",
		"--disable", "multi_agent",
		"-c", "project_doc_max_bytes=0",
		"-c", "skills.include_instructions=false",
		"-c", "include_permissions_instructions=false",
		"-c", "include_environment_context=false",
		"-c", "model_instructions_file=" + strconv.Quote(promptPath),
		"--output-schema", schemaPath,
		"-",
	}
}

// RunCodexQuery returns on turn.completed. Callers must invoke cleanup
// to wait for the child process and remove its temporary input files.
func RunCodexQuery(ctx context.Context, in QueryInput) (QueryResult, CallMetrics, func(), error) {
	return runCodexQueryCommand(ctx, "codex", in, QueryTimeout)
}

func runCodexQueryCommand(ctx context.Context, bin string, in QueryInput, timeout time.Duration) (QueryResult, CallMetrics, func(), error) {
	dir, err := os.MkdirTemp("", "mem4j-codex-query-")
	if err != nil {
		return QueryResult{}, CallMetrics{}, func() {}, fmt.Errorf("create codex query directory: %w", err)
	}
	remove := func() { _ = os.RemoveAll(dir) }
	promptPath := filepath.Join(dir, "prompt.md")
	schemaPath := filepath.Join(dir, "schema.json")
	if err := os.WriteFile(promptPath, []byte(strings.TrimSpace(querySystemPrompt)), 0o600); err != nil {
		remove()
		return QueryResult{}, CallMetrics{}, func() {}, fmt.Errorf("write codex query system prompt: %w", err)
	}
	if err := os.WriteFile(schemaPath, []byte(codexQuerySchema), 0o600); err != nil {
		remove()
		return QueryResult{}, CallMetrics{}, func() {}, fmt.Errorf("write codex query schema: %w", err)
	}

	res, metrics, cleanup, err := runQueryCommand(ctx, bin, codexQueryArgs(promptPath, schemaPath), BuildQueryInput(in), timeout, readCodexQueryResult)
	if err != nil {
		cleanup()
		remove()
		return res, metrics, func() {}, err
	}
	return res, metrics, func() {
		cleanup()
		remove()
	}, nil
}

func readCodexQueryResult(r io.Reader) (QueryResult, CallMetrics, bool, error) {
	reader := bufio.NewReader(r)
	var lastMessage string
	for {
		line, readErr := reader.ReadBytes('\n')
		var event struct {
			Type string `json:"type"`
			Item struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Usage struct {
				InputTokens           int `json:"input_tokens"`
				CachedInputTokens     int `json:"cached_input_tokens"`
				CacheWriteInputTokens int `json:"cache_write_input_tokens"`
				OutputTokens          int `json:"output_tokens"`
			} `json:"usage"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(bytes.TrimSpace(line), &event) == nil {
			switch event.Type {
			case "item.completed":
				if event.Item.Type == "agent_message" {
					lastMessage = event.Item.Text
				}
			case "turn.completed":
				u := event.Usage
				metrics := CallMetrics{Tokens: openAITokenUsage(u.InputTokens, u.CachedInputTokens, u.CacheWriteInputTokens, u.OutputTokens)}
				res, err := parseQueryOutput(lastMessage, "codex")
				return res, metrics, true, err
			case "turn.failed":
				return QueryResult{}, CallMetrics{}, true, fmt.Errorf("codex query failed: %s", event.Error.Message)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return QueryResult{}, CallMetrics{}, false, errors.New("codex query exited without turn.completed or turn.failed event")
			}
			return QueryResult{}, CallMetrics{}, false, fmt.Errorf("read codex query output: %w", readErr)
		}
	}
}

func openAITokenUsage(inputTokens, cachedInputTokens, cacheWriteInputTokens, outputTokens int) TokenUsage {
	cacheRead := max(cachedInputTokens, 0)
	cacheWrite := max(cacheWriteInputTokens, 0)
	return TokenUsage{
		InputTokens:          max(inputTokens-cacheRead-cacheWrite, 0),
		CacheReadInputTokens: cacheRead,
		CacheCreation:        &CacheCreationUsage{Ephemeral5mInputTokens: cacheWrite},
		OutputTokens:         max(outputTokens, 0),
	}
}
