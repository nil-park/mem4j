package siwc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type ReasoningConfig struct {
	Effort string `json:"effort"`
}

type TextFormat struct {
	Type   string          `json:"type"`
	Name   string          `json:"name"`
	Strict bool            `json:"strict"`
	Schema json.RawMessage `json:"schema"`
}

type TextConfig struct {
	Format TextFormat `json:"format"`
}

type ResponsesRequest struct {
	// Requests with the same SessionID reuse the prompt cache. OpenAI does not
	// document the header, but Codex sends it and caching rarely works without it.
	SessionID    string           `json:"-"`
	Model        string           `json:"model"`
	Instructions string           `json:"instructions,omitempty"`
	Input        []InputItem      `json:"input"`
	Tools        []ToolNamespace  `json:"tools,omitempty"`
	Reasoning    *ReasoningConfig `json:"reasoning,omitempty"`
	Text         *TextConfig      `json:"text,omitempty"`
}

// ResponsesUsage counts cache reads and writes as part of InputTokens.
type ResponsesUsage struct {
	InputTokens      int
	CachedTokens     int
	CacheWriteTokens int
	OutputTokens     int
}

type ResponsesResult struct {
	Text   string
	Output []OutputItem
	Model  string
	Usage  ResponsesUsage
}

type responsesError struct {
	status    int
	eventType string
	code      string
	param     string
	requestID string
}

func (e *responsesError) Error() string {
	var parts []string
	if e.eventType != "" {
		parts = append(parts, fmt.Sprintf("responses stream %s", e.eventType))
	} else {
		parts = append(parts, fmt.Sprintf("responses API returned HTTP %d", e.status))
	}
	if e.code != "" {
		parts = append(parts, e.code)
	}
	if e.param != "" {
		parts = append(parts, "param="+e.param)
	}
	if e.requestID != "" {
		parts = append(parts, "request_id="+e.requestID)
	}
	return strings.Join(parts, ": ")
}

// IsTemporary reports whether the same request can succeed later. A used-up
// plan limit is not temporary, because it lasts much longer than a retry, and
// neither is a request that ran out of time.
func IsTemporary(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var apiErr *responsesError
	if !errors.As(err, &apiErr) {
		var netErr net.Error // *url.Error also implements it.
		return errors.As(err, &netErr) || errors.Is(err, io.ErrUnexpectedEOF)
	}
	switch apiErr.code {
	case "subscription_sharing_usage_limit_exceeded":
		return false
	case "missing_response_completed", "server_error", "rate_limit_exceeded":
		return true
	}
	return apiErr.status == http.StatusTooManyRequests || apiErr.status >= http.StatusInternalServerError
}

type PingResult struct {
	Model           string
	Elapsed         time.Duration
	Refreshed       bool
	RefreshDuration time.Duration
}

func (c *Client) Ping(ctx context.Context) (PingResult, error) {
	tok, err := c.EnsureAccessToken(ctx)
	res := PingResult{
		Refreshed:       tok.Refreshed,
		RefreshDuration: tok.RefreshDuration,
	}
	if err != nil {
		return res, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	start := time.Now()
	resp, err := c.StreamResponses(pingCtx, tok.AccessToken, ResponsesRequest{
		Model: pingModel,
		Input: []InputItem{InputMessage{Role: "user", Content: "Reply with ok."}},
	})
	res.Elapsed = time.Since(start)
	if err != nil {
		return res, err
	}
	res.Model = resp.Model
	if res.Model == "" {
		res.Model = pingModel
	}
	return res, nil
}

func (c *Client) StreamResponses(ctx context.Context, accessToken string, reqBody ResponsesRequest) (ResponsesResult, error) {
	wire := struct {
		ResponsesRequest
		Store  bool `json:"store"`
		Stream bool `json:"stream"`
	}{
		ResponsesRequest: reqBody,
		Store:            false,
		Stream:           true,
	}

	payload, err := json.Marshal(wire)
	if err != nil {
		return ResponsesResult{}, fmt.Errorf("marshal responses request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ResponsesURL, bytes.NewReader(payload))
	if err != nil {
		return ResponsesResult{}, errors.New("build responses request failed")
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if reqBody.SessionID != "" {
		req.Header.Set("session-id", reqBody.SessionID)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return ResponsesResult{}, fmt.Errorf("responses request failed: %w", err)
	}
	defer resp.Body.Close()

	requestID := sanitizeErrorCode(resp.Header.Get("x-request-id"))
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		code, param := parseResponsesHTTPError(body)
		return ResponsesResult{}, &responsesError{
			status:    resp.StatusCode,
			code:      code,
			param:     param,
			requestID: requestID,
		}
	}
	return parseResponsesSSE(resp.Body, requestID)
}

func parseResponsesHTTPError(body []byte) (code, param string) {
	var doc struct {
		Error struct {
			Code  string `json:"code"`
			Param string `json:"param"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", ""
	}
	return sanitizeErrorCode(doc.Error.Code), sanitizeErrorCode(doc.Error.Param)
}
