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
	"strings"
	"sync"
	"time"
)

const (
	QueryTimeout     = 10 * time.Second
	QueryModel       = "sonnet"
	QueryEffort      = "low"
	MaxQueryEntities = 3
	MaxQueryTerms    = 4
)

type QueryTurn struct {
	User      string
	Assistant string
}

type QueryInput struct {
	Entities        []string
	DefaultEntities []string
	ActiveScopes    []string
	WorkingDir      string
	Turns           []QueryTurn
	Prompt          string
}

type QueryResult struct {
	Entities []string
	Queries  []string
}

func QueryArgs() []string {
	return []string{
		"-p",
		"--model", QueryModel,
		"--effort", QueryEffort,
		"--no-session-persistence",
		"--strict-mcp-config",
		"--settings", DisableAllHooksSettings,
		"--setting-sources", "",
		"--tools", "",
		"--system-prompt", strings.TrimSpace(querySystemPrompt),
		"--output-format", "stream-json",
		"--verbose",
	}
}

func ParseQueryOutput(raw string) (QueryResult, error) {
	return parseQueryOutput(raw, "claude")
}

func parseQueryOutput(raw, cli string) (QueryResult, error) {
	trimmed := strings.TrimSpace(raw)
	if a, z := strings.IndexByte(trimmed, '{'), strings.LastIndexByte(trimmed, '}'); a >= 0 && z > a {
		trimmed = trimmed[a : z+1]
	}
	var parsed struct {
		Entities []string `json:"entities"`
		Queries  []string `json:"queries"`
	}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return QueryResult{}, fmt.Errorf("parse %s query payload: %w", cli, err)
	}
	if parsed.Entities == nil || parsed.Queries == nil {
		return QueryResult{}, fmt.Errorf("%s query output missing required fields", cli)
	}
	return QueryResult{
		Entities: parsed.Entities,
		Queries:  parsed.Queries,
	}, nil
}

func readQueryResult(r io.Reader) (QueryResult, CallMetrics, bool, error) {
	reader := bufio.NewReader(r)
	for {
		line, readErr := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var env cliEnvelope
			if json.Unmarshal(trimmed, &env) == nil && env.Type == "result" {
				metrics := env.metrics()
				if env.IsError {
					return QueryResult{}, metrics, true, fmt.Errorf("claude query returned error: %s", strings.TrimSpace(env.Result))
				}
				res, err := ParseQueryOutput(env.Result)
				return res, metrics, true, err
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return QueryResult{}, CallMetrics{}, false, errors.New("claude query exited without result event")
			}
			return QueryResult{}, CallMetrics{}, false, fmt.Errorf("read claude query output: %w", readErr)
		}
	}
}

type queryOutcome struct {
	res     QueryResult
	metrics CallMetrics
	gotRes  bool
	err     error
}

// RunQuery invokes claude -p with stream-json and returns as soon as the
// result event arrives. Callers must invoke the returned cleanup function so
// the child process never outlives the hook.
func RunQuery(ctx context.Context, in QueryInput) (QueryResult, CallMetrics, func(), error) {
	return runQueryCommand(ctx, "claude", QueryArgs(), BuildQueryInput(in), QueryTimeout, readQueryResult)
}

func runQueryCommand(ctx context.Context, bin string, args []string, stdin string, timeout time.Duration, readResult func(io.Reader) (QueryResult, CallMetrics, bool, error)) (QueryResult, CallMetrics, func(), error) {
	procCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(procCtx, bin, args...)
	cmd.Dir = os.TempDir()
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return QueryResult{}, CallMetrics{}, func() {}, fmt.Errorf("open %s query stdout: %w", bin, err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		cancel()
		return QueryResult{}, CallMetrics{}, func() {}, fmt.Errorf("start %s query: %w", bin, err)
	}

	outCh := make(chan queryOutcome, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		res, metrics, gotRes, readErr := readResult(stdout)
		outCh <- queryOutcome{res: res, metrics: metrics, gotRes: gotRes, err: readErr}
		if gotRes {
			_, _ = io.Copy(io.Discard, stdout)
		}
		_ = cmd.Wait()
	}()

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case out := <-outCh:
		if out.err != nil && !out.gotRes {
			cleanup()
			if errMsg := strings.TrimSpace(stderr.String()); errMsg != "" {
				return QueryResult{}, out.metrics, func() {}, fmt.Errorf("%w: %s", out.err, errMsg)
			}
			return QueryResult{}, out.metrics, func() {}, out.err
		}
		return out.res, out.metrics, cleanup, out.err
	case <-timer.C:
		cleanup()
		return QueryResult{}, CallMetrics{}, func() {}, fmt.Errorf("%s query timed out after %s", bin, timeout)
	case <-ctx.Done():
		cleanup()
		return QueryResult{}, CallMetrics{}, func() {}, ctx.Err()
	}
}
