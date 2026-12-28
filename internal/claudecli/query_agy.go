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
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nil-park/mem4j/internal/query"
)

const (
	AgyQueryModel     = "gemini-helium-low"
	agyQueryAgentName = "mem4j-query"
	agyCleanupTimeout = 5 * time.Second
)

// inheritCustomizations: false is the recursion guard: without it the nested
// agy process runs the mem4j hook again.
const agyQueryAgentFrontmatter = `---
name: mem4j-query
description: Choose memory entities and search queries for a coding assistant prompt.
mainAgent: true
subagent: false
tools: []
excludeDefaultComponents: true
inheritCustomizations: false
---`

func agyQueryArgs(dir string) []string {
	return []string{
		"--no-server",
		"--add-dir", dir,
		"--agent", agyQueryAgentName,
		"--model", AgyQueryModel,
		"--input-format", "stream-json",
		"--output-format", "stream-json",
	}
}

func buildAgyQueryAgentFile() string {
	return agyQueryAgentFrontmatter + "\n\n" + strings.TrimSpace(querySystemPrompt) + "\n"
}

func buildAgyQueryStdin(in QueryInput) (string, error) {
	msg := struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}{Event: "user"}
	msg.Message.Content = query.BuildInput(in)

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(msg); err != nil {
		return "", fmt.Errorf("encode agy query input: %w", err)
	}
	return buf.String(), nil
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func readAgyQueryResult(r io.Reader, onInit func(string)) (QueryResult, CallMetrics, bool, error) {
	reader := bufio.NewReader(r)
	for {
		line, readErr := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var ev struct {
				Event          string `json:"event"`
				ConversationID string `json:"conversation_id"`
				Result         *struct {
					Status   string `json:"status"`
					Response string `json:"response"`
					Error    string `json:"error"`
					Usage    struct {
						InputTokens     int `json:"input_tokens"`
						CacheReadTokens int `json:"cache_read_tokens"`
						OutputTokens    int `json:"output_tokens"`
					} `json:"usage"`
				} `json:"result"`
			}
			if json.Unmarshal(trimmed, &ev) == nil {
				switch ev.Event {
				case "init":
					if onInit != nil {
						onInit(ev.ConversationID)
					}
				case "result":
					if ev.Result == nil {
						break
					}
					u := ev.Result.Usage
					metrics := CallMetrics{Tokens: TokenUsage{
						InputTokens:          max(u.InputTokens, 0),
						CacheReadInputTokens: max(u.CacheReadTokens, 0),
						OutputTokens:         max(u.OutputTokens, 0),
					}}
					if ev.Result.Status != "SUCCESS" {
						msg := strings.TrimSpace(ev.Result.Error)
						if msg != "" {
							return QueryResult{}, metrics, true, fmt.Errorf("agy query returned status %s: %s", ev.Result.Status, msg)
						}
						return QueryResult{}, metrics, true, fmt.Errorf("agy query returned status %s", ev.Result.Status)
					}
					res, err := query.ParseOutput(ev.Result.Response, "agy")
					return res, metrics, true, err
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return QueryResult{}, CallMetrics{}, false, errors.New("agy query exited without result event")
			}
			return QueryResult{}, CallMetrics{}, false, fmt.Errorf("read agy query output: %w", readErr)
		}
	}
}

func cleanAgyQueryArtifacts(bin, brainDir, convID, tempDir string) {
	if convID != "" {
		cleanCtx, cancel := context.WithTimeout(context.Background(), agyCleanupTimeout)
		defer cancel()
		cmd := exec.CommandContext(cleanCtx, bin, "conversations", "clean", "-y", convID)
		cmd.Dir = os.TempDir()
		cmd.WaitDelay = time.Second
		_ = cmd.Run()
		if brainDir != "" {
			_ = os.RemoveAll(filepath.Join(brainDir, convID))
		}
	}
	_ = os.RemoveAll(tempDir)
}

// RunAgyQuery returns on the result event and starts cleaning up the created
// conversation and temporary agent directory in the background. Callers must
// invoke cleanup to wait for that cleanup to finish.
func RunAgyQuery(ctx context.Context, in QueryInput) (QueryResult, CallMetrics, func(), error) {
	var brainDir string
	if home, err := os.UserHomeDir(); err == nil {
		brainDir = filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	}
	return runAgyQueryCommand(ctx, "agy", brainDir, in, QueryTimeout)
}

func runAgyQueryCommand(ctx context.Context, bin, brainDir string, in QueryInput, timeout time.Duration) (QueryResult, CallMetrics, func(), error) {
	dir, err := os.MkdirTemp("", "mem4j-agy-query-")
	if err != nil {
		return QueryResult{}, CallMetrics{}, func() {}, fmt.Errorf("create agy query directory: %w", err)
	}
	removeDir := func() { _ = os.RemoveAll(dir) }

	agentDir := filepath.Join(dir, ".agents", "agents")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		removeDir()
		return QueryResult{}, CallMetrics{}, func() {}, fmt.Errorf("create agy agent directory: %w", err)
	}
	agentPath := filepath.Join(agentDir, agyQueryAgentName+".md")
	if err := os.WriteFile(agentPath, []byte(buildAgyQueryAgentFile()), 0o600); err != nil {
		removeDir()
		return QueryResult{}, CallMetrics{}, func() {}, fmt.Errorf("write agy query agent: %w", err)
	}
	stdin, err := buildAgyQueryStdin(in)
	if err != nil {
		removeDir()
		return QueryResult{}, CallMetrics{}, func() {}, err
	}

	var convMu sync.Mutex
	var convID string
	setConvID := func(id string) {
		if !isUUID(id) {
			return
		}
		convMu.Lock()
		if convID == "" {
			convID = id
		}
		convMu.Unlock()
	}
	getConvID := func() string {
		convMu.Lock()
		defer convMu.Unlock()
		return convID
	}

	readResult := func(r io.Reader) (QueryResult, CallMetrics, bool, error) {
		return readAgyQueryResult(r, setConvID)
	}
	res, metrics, procCleanup, err := runQueryCommand(ctx, bin, agyQueryArgs(dir), stdin, timeout, readResult)
	if err != nil {
		procCleanup()
		cleanAgyQueryArtifacts(bin, brainDir, getConvID(), dir)
		return res, metrics, func() {}, err
	}

	cleanDone := make(chan struct{})
	go func() {
		defer close(cleanDone)
		procCleanup()
		cleanAgyQueryArtifacts(bin, brainDir, getConvID(), dir)
	}()
	var waitOnce sync.Once
	return res, metrics, func() {
		waitOnce.Do(func() {
			<-cleanDone
		})
	}, nil
}
