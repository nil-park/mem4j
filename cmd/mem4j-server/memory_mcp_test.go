package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"github.com/neo4j/neo4j-go-driver/v5/neo4j/config"
	"github.com/nil-park/mem4j/internal/cloudlog"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/vertex"
)

type withAPIKey struct{}

func (withAPIKey) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+testKey)
	return http.DefaultTransport.RoundTrip(r)
}

func connectMCP(t *testing.T, s *server) *mcp.ClientSession {
	t.Helper()
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: ts.URL + remote.MCPPath, HTTPClient: &http.Client{Transport: withAPIKey{}}, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) (string, *mcp.CallToolResult) {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s returned %d content blocks, want 1", name, len(res.Content))
	}
	return res.Content[0].(*mcp.TextContent).Text, res
}

// The nil store panics if a rejected call reaches the graph.
func TestMemoryToolsRejectBadInput(t *testing.T) {
	session := connectMCP(t, &server{apiKey: testKey, memory: &memoryTools{}, logger: cloudlog.New(&bytes.Buffer{})})
	cases := map[string]struct {
		tool string
		args map[string]any
		want string
	}{
		"missing field":            {"statement_create", map[string]any{"title": "t", "body": "b"}, "entities"},
		"unknown field":            {"scope_delete", map[string]any{"name": "a", "file": "x"}, "file"},
		"blank name":               {"scope_delete", map[string]any{"name": " "}, "name cannot be empty"},
		"blank get key":            {"statement_get", map[string]any{"key": " "}, "key cannot be empty"},
		"no scopes":                {"instruction_recall", map[string]any{"scopes": []string{}}, "scopes needs at least one"},
		"excluded scope":           {"instruction_recall", map[string]any{"scopes": []string{"-a"}}, "must not start with '-'"},
		"excluded scope creation":  {"scope_create", map[string]any{"name": "-a", "description": "d"}, "must not start with '-'"},
		"threshold out of range":   {"entity_recall", map[string]any{"query": "q", "threshold": 1.5}, "threshold must be"},
		"limit zero":               {"event_recall", map[string]any{"query": "q", "limit": 0}, "limit must be"},
		"depth zero":               {"entity_neighbors", map[string]any{"name": "a", "depth": 0}, "depth must be"},
		"nothing to edit":          {"event_edit", map[string]any{"key": "k"}, "at least one of"},
		"empty edit":               {"reminder_edit", map[string]any{"key": "k", "body": ""}, "body cannot be empty"},
		"empty create description": {"statement_create", map[string]any{"title": "t", "body": "b", "description": "", "entities": []string{"e"}}, "description cannot be empty"},
		"blank key":                {"reminder_create", map[string]any{"key": " ", "title": "t", "description": "d", "body": "b", "scopes": []string{"s"}}, "key cannot be empty"},
		"bad event time":           {"event_create", map[string]any{"title": "t", "body": "b", "entities": []string{"e"}, "occurredAt": "2026/12/29"}, "invalid occurredAt"},
		"reserved relation":        {"scope_link", map[string]any{"from": "a", "to": "b", "type": "ABOUT"}, "reserved"},
		"rename to itself":         {"entity_edit", map[string]any{"name": "a", "newName": "a"}, "must differ"},
		"empty query":              {"graph_query", map[string]any{"cypher": " \n"}, "cypher cannot be empty"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			text, res := callTool(t, session, tc.tool, tc.args)
			if !res.IsError || !strings.Contains(text, tc.want) {
				t.Fatalf("isError = %v, text = %q, want an error with %q", res.IsError, text, tc.want)
			}
		})
	}
}

func TestMemoryToolList(t *testing.T) {
	session := connectMCP(t, &server{apiKey: testKey, memory: &memoryTools{}, logger: cloudlog.New(&bytes.Buffer{})})
	res, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 46 {
		t.Errorf("got %d tools, want 46", len(res.Tools))
	}
	for _, tool := range res.Tools {
		action := tool.Name[strings.LastIndex(tool.Name, "_")+1:]
		reads := action == "list" || action == "get" || action == "recall" || action == "neighbors" || action == "query"
		if tool.Annotations.ReadOnlyHint != reads {
			t.Errorf("%s: readOnlyHint = %v, want %v", tool.Name, tool.Annotations.ReadOnlyHint, reads)
		}
		if action == "delete" && !*tool.Annotations.DestructiveHint {
			t.Errorf("%s is not marked destructive", tool.Name)
		}
	}
}

func TestRecallOptionsKeepExplicitZero(t *testing.T) {
	zero, limit := 0.0, 7
	var c inputCheck
	if p := c.recall(remote.RecallOptions{Query: "q", Threshold: &zero, Limit: &limit}); p.threshold != 0 || p.limit != 7 {
		t.Errorf("explicit values = %+v", p)
	}
	if p := c.recall(remote.RecallOptions{Query: "q"}); p.threshold != graph.DefaultThreshold || p.limit != graph.DefaultLimit {
		t.Errorf("defaults = %+v", p)
	}
	if c.err != nil {
		t.Error(c.err)
	}
}

func TestMCPRequiresAPIKeyAndLimitsBody(t *testing.T) {
	h := (&server{apiKey: testKey, memory: &memoryTools{}, logger: cloudlog.New(&bytes.Buffer{})}).handler()
	send := func(key, body string) int {
		req := httptest.NewRequest(http.MethodPost, remote.MCPPath, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if got := send("wrong", list); got != http.StatusUnauthorized {
		t.Errorf("wrong key: HTTP %d", got)
	}
	if got := send(testKey, list); got != http.StatusOK {
		t.Errorf("right key: HTTP %d", got)
	}
	tooLarge := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"graph_query","arguments":{"cypher":"` + strings.Repeat("x", remote.MaxRequestBytes) + `"}}}`
	if got := send(testKey, tooLarge); got != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: HTTP %d", got)
	}
}

// A change may have been saved when Neo4j fails, but not when embedding fails.
func TestUnknownOutcomeIsReported(t *testing.T) {
	driver, err := neo4j.NewDriverWithContext("bolt://127.0.0.1:1", neo4j.NoAuth(), func(c *config.Config) { c.MaxTransactionRetryTime = time.Millisecond })
	if err != nil {
		t.Fatal(err)
	}
	defer driver.Close(t.Context())
	var embedErr error
	s := newTestServer(t, &fakeSecretManager{}, new(int))
	s.memory = &memoryTools{store: graph.NewStore(driver, "neo4j"), embed: func(context.Context, string, string) ([]float64, error) { return []float64{1}, embedErr }}
	client := connect(t, s, testKey)
	in := remote.EntityCreateInput{Name: "n", Description: "d"}
	if _, err := client.CallMemoryTool(t.Context(), "entity_create", in); !errors.Is(err, remote.ErrOutcomeUnknown) {
		t.Errorf("Neo4j failure: err = %v", err)
	}
	if _, err := client.CallMemoryTool(t.Context(), "entity_list", struct{}{}); err == nil || errors.Is(err, remote.ErrOutcomeUnknown) {
		t.Errorf("failed lookup: err = %v", err)
	}
	embedErr = &vertex.StatusError{Code: http.StatusServiceUnavailable}
	for _, in := range []remote.EntityCreateInput{in, {Name: "n"}} {
		if _, err := client.CallMemoryTool(t.Context(), "entity_create", in); err == nil || errors.Is(err, remote.ErrOutcomeUnknown) {
			t.Errorf("%+v: err = %v", in, err)
		}
	}
}

func TestToolLogOmitsMemoryText(t *testing.T) {
	var log bytes.Buffer
	embed := func(_ context.Context, text, _ string) ([]float64, error) {
		return nil, &vertex.StatusError{Code: http.StatusBadRequest, Body: "bad input: " + text}
	}
	session := connectMCP(t, &server{apiKey: testKey, memory: &memoryTools{embed: embed}, logger: cloudlog.New(&log)})
	callTool(t, session, "event_create", map[string]any{"title": "private-title", "body": "private-body", "entities": []string{"e"}, "occurredAt": "private-time"})
	callTool(t, session, "entity_recall", map[string]any{"query": "private-query"})
	if _, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "private-tool"}); err == nil {
		t.Error("an unknown tool was accepted")
	}
	got := log.String()
	for _, want := range []string{`"tool":"event_create"`, `"tool":"entity_recall"`, "Vertex AI returned HTTP 400", `"tool":"unknown"`} {
		if !strings.Contains(got, want) {
			t.Errorf("log has no %s: %s", want, got)
		}
	}
	if strings.Contains(got, "private") {
		t.Errorf("log contains memory text: %s", got)
	}
}
