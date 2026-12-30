package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"time"
)

const (
	cloudRunBaseURL     = "https://run.googleapis.com/v2/"
	cloudRunScope       = "https://www.googleapis.com/auth/cloud-platform"
	cloudRunTimeout     = 30 * time.Second
	maxCloudRunResponse = 4 << 20

	pollInterval = 10 * time.Second
	// maxPollFailures in a row are about five minutes.
	maxPollFailures = 30
)

// cloudRun runs jobs. Jobs and executions are given by their full resource
// names.
type cloudRun struct {
	client  *http.Client
	baseURL string
}

type execution struct {
	Name           string
	CompletionTime string
	SucceededCount int
}

// isRunning ignores the execution whose short name is except.
func (c cloudRun) isRunning(ctx context.Context, job, except string) (bool, error) {
	query := url.Values{"fields": {"executions(name,completionTime),nextPageToken"}, "pageSize": {"100"}}
	for {
		var page struct {
			Executions    []execution
			NextPageToken string
		}
		if err := c.call(ctx, http.MethodGet, job+"/executions?"+query.Encode(), nil, &page); err != nil {
			return false, fmt.Errorf("list the executions of %s: %w", path.Base(job), err)
		}
		for _, e := range page.Executions {
			if e.CompletionTime == "" && path.Base(e.Name) != except {
				return true, nil
			}
		}
		if page.NextPageToken == "" {
			return false, nil
		}
		query.Set("pageToken", page.NextPageToken)
	}
}

// start is never repeated, because a lost answer may hide a started execution.
func (c cloudRun) start(ctx context.Context, job string, args []string) (string, error) {
	type container struct {
		Args []string `json:"args"`
	}
	var body struct {
		Overrides struct {
			ContainerOverrides []container `json:"containerOverrides"`
		} `json:"overrides"`
	}
	body.Overrides.ContainerOverrides = []container{{args}}
	var operation struct{ Metadata execution }
	if err := c.call(ctx, http.MethodPost, job+":run", body, &operation); err != nil {
		return "", fmt.Errorf("run %s: %w", path.Base(job), err)
	}
	if operation.Metadata.Name == "" {
		return "", fmt.Errorf("run %s: Cloud Run did not name the execution", path.Base(job))
	}
	return operation.Metadata.Name, nil
}

// wait returns whether the execution succeeded.
func (c cloudRun) wait(ctx context.Context, name string) (bool, error) {
	for failures := 0; ; {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(pollInterval):
		}
		var e execution
		if err := c.call(ctx, http.MethodGet, name+"?fields=completionTime,succeededCount", nil, &e); err != nil {
			if failures++; failures == maxPollFailures {
				return false, fmt.Errorf("check the execution %s: %w", path.Base(name), err)
			}
			continue
		}
		failures = 0
		if e.CompletionTime != "" {
			return e.SucceededCount > 0, nil
		}
	}
}

func (c cloudRun) call(ctx context.Context, method, target string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, cloudRunTimeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode Cloud Run request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+target, body)
	if err != nil {
		return fmt.Errorf("build Cloud Run request: %w", err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("call Cloud Run: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudRunResponse))
	if err != nil {
		return fmt.Errorf("read Cloud Run response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error struct{ Message string }
		}
		_ = json.Unmarshal(raw, &failure) // The HTTP status alone is enough when the body is not JSON.
		return fmt.Errorf("Cloud Run returned HTTP %d %s", resp.StatusCode, failure.Error.Message)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errors.New("Cloud Run response is not valid JSON")
	}
	return nil
}
