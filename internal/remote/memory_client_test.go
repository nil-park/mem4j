package remote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A lost answer and a refused call need different advice after a change.
func TestCallMemoryToolFailures(t *testing.T) {
	tools := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	tools.AddTool(&mcp.Tool{Name: "scope_list", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return tools }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	var toolCalls atomic.Int32
	var onToolCall atomic.Value
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"tools/call"`) {
			toolCalls.Add(1)
			onToolCall.Load().(func(http.ResponseWriter))(w)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		handler.ServeHTTP(w, r)
	}))
	defer ts.Close()
	var redirected atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Add(1) }))
	defer other.Close()
	dir := t.TempDir()
	connect := func(key string) *Client {
		path := filepath.Join(dir, key+".txt")
		if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := NewClient(ts.URL, path)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	const advice = "may have been saved"
	drop := func(w http.ResponseWriter) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	}
	status := func(code int) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { w.WriteHeader(code) }
	}
	redirect := func(w http.ResponseWriter) {
		w.Header().Set("Location", other.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}
	for name, tc := range map[string]struct {
		tool   string
		answer func(http.ResponseWriter)
		advice bool
	}{
		"lost answer to a change": {"scope_create", drop, true},
		"lost answer to a lookup": {"scope_list", drop, false},
		"lost answer to a get":    {"scope_get", drop, false},
		"server failure":          {"scope_create", status(http.StatusBadGateway), true},
		"too large":               {"scope_create", status(http.StatusRequestEntityTooLarge), false},
		"key rejected later":      {"scope_create", status(http.StatusUnauthorized), false},
		"redirect":                {"scope_create", redirect, true},
	} {
		toolCalls.Store(0)
		onToolCall.Store(tc.answer)
		_, err := connect("key").CallMemoryTool(context.Background(), tc.tool, struct{}{})
		if err == nil || strings.Contains(err.Error(), advice) != tc.advice {
			t.Errorf("%s: err = %v, want advice = %v", name, err, tc.advice)
		}
		if n := toolCalls.Load(); n != 1 {
			t.Errorf("%s: sent %d times, want 1", name, n)
		}
	}
	if n := redirected.Load(); n != 0 {
		t.Errorf("followed a redirect to another server %d times", n)
	}
	if _, err := connect("wrong").CallMemoryTool(context.Background(), "scope_create", struct{}{}); !errors.Is(err, ErrSetup) || strings.Contains(err.Error(), advice) {
		t.Errorf("wrong key: err = %v", err)
	}
}
