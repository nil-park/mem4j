package siwc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

const (
	reasoningItem = `{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"gAAA","unknown":{"a":1}}`
	callItem      = `{"type":"function_call","id":"fc_1","call_id":"call_1","namespace":"memory","name":"get","arguments":"{\"key\":\"k1\"}"}`
)

func itemDone(index, item string) string {
	return "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":" + index + ",\"item\":" + item + "}\n\n"
}

func TestFunctionCallRoundTrip(t *testing.T) {
	var sent map[string]any
	var sessionIDs [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = nil
		sessionIDs = append(sessionIDs, r.Header.Values("session-id"))
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		// Items can finish out of order.
		_, _ = io.WriteString(w, itemDone("1", callItem)+itemDone("0", reasoningItem)+
			`data: {"type":"response.completed","response":{"model":"m","output":[],"usage":{"input_tokens":3000,"input_tokens_details":{"cached_tokens":1000,"cache_write_tokens":1500},"output_tokens":7}}}`+"\n\n")
	}))
	defer srv.Close()
	c := NewClientWithStore(nil)
	c.ResponsesURL = srv.URL

	schema := json.RawMessage(`{"type":"object"}`)
	req := ResponsesRequest{
		Model: "m",
		Input: []InputItem{InputMessage{Role: "developer", Content: "rules"}},
		Tools: []ToolNamespace{{Name: "memory", Description: "d", Functions: []FunctionTool{
			{Name: "get", Description: "loose", Parameters: schema},
			{Name: "put", Description: "exact", Parameters: schema, Strict: true},
		}}},
	}
	res, err := c.StreamResponses(context.Background(), "token", req)
	if err != nil {
		t.Fatal(err)
	}
	assertJSON(t, sent["tools"], `[{"type":"namespace","name":"memory","description":"d","tools":[
		{"type":"function","name":"get","description":"loose","parameters":{"type":"object"},"strict":false},
		{"type":"function","name":"put","description":"exact","parameters":{"type":"object"},"strict":true}]}]`)
	if want := (ResponsesUsage{InputTokens: 3000, CachedTokens: 1000, CacheWriteTokens: 1500, OutputTokens: 7}); res.Usage != want {
		t.Errorf("usage = %+v, want %+v", res.Usage, want)
	}
	calls, err := res.FunctionCalls()
	if err != nil {
		t.Fatal(err)
	}
	if want := []FunctionCall{{CallID: "call_1", Namespace: "memory", Name: "get", Arguments: `{"key":"k1"}`}}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %+v, want %+v", calls, want)
	}

	for _, item := range res.Output {
		req.Input = append(req.Input, item)
	}
	req.Input = append(req.Input, FunctionCallOutput{CallID: calls[0].CallID, Output: "found"})
	req.SessionID = "run-1"
	if _, err := c.StreamResponses(context.Background(), "token", req); err != nil {
		t.Fatal(err)
	}
	assertJSON(t, sent["input"], `[{"role":"developer","content":"rules"},`+reasoningItem+`,`+callItem+`,
		{"type":"function_call_output","call_id":"call_1","output":"found"}]`)
	if want := [][]string{nil, {"run-1"}}; !reflect.DeepEqual(sessionIDs, want) {
		t.Errorf("session-id headers = %q, want %q", sessionIDs, want)
	}
	if _, ok := sent["SessionID"]; ok {
		t.Error("the request body contains SessionID")
	}
}

func assertJSON(t *testing.T, got any, want string) {
	t.Helper()
	var wantValue any
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, wantValue) {
		t.Errorf("got  %v\nwant %v", got, wantValue)
	}
}

func TestOutputItemsFromCompletedEvent(t *testing.T) {
	stream := itemDone("1", `{"type":"message","content":[]}`) + // The event of the first item is missing.
		`data: {"type":"response.completed","response":{"output":[` + callItem + `,{"type":"message","content":[{"type":"output_text","text":"hi"}]}]}}` + "\n\n"
	res, err := parseResponsesSSE(strings.NewReader(stream), "")
	if err != nil {
		t.Fatal(err)
	}
	if calls, err := res.FunctionCalls(); err != nil || len(calls) != 1 || res.Text != "hi" {
		t.Errorf("calls = %+v, err = %v, text = %q", calls, err, res.Text)
	}
}

func TestInvalidOutputItems(t *testing.T) {
	completed := "data: {\"type\":\"response.completed\",\"response\":{}}\n\n"
	for name, stream := range map[string]string{
		"broken JSON":   "event: response.output_item.done\ndata: {\"type\":\n\n",
		"no event line": `data: {"type":"response.output_item.done","item":"bad"}` + "\n\n",
		"no type":       itemDone("0", `{"id":"x"}`),
		"null item":     itemDone("0", "null"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseResponsesSSE(strings.NewReader(stream+completed), "")
			if err == nil || !strings.Contains(err.Error(), "invalid_item") {
				t.Errorf("err = %v, want invalid_item", err)
			}
		})
	}
	res, err := parseResponsesSSE(strings.NewReader(itemDone("0", `{"type":"function_call","name":"get"}`)+completed), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := res.FunctionCalls(); err == nil {
		t.Error("a call without call_id was accepted")
	}
}

func TestIsTemporary(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&responsesError{status: 429, code: "rate_limit_exceeded"}, true},
		{&responsesError{status: 429, code: "subscription_sharing_usage_limit_exceeded"}, false},
		{&responsesError{status: 503}, true},
		{&responsesError{status: 400, code: "invalid_request"}, false},
		{&responsesError{eventType: "response.failed", code: "server_error"}, true},
		{&responsesError{eventType: "response.incomplete", code: "max_output_tokens"}, false},
		{fmt.Errorf("send: %w", &url.Error{Op: "Post", Err: errors.New("connection reset")}), true},
		{&url.Error{Op: "Post", Err: context.DeadlineExceeded}, false},
		{ErrSignedOut, false},
	} {
		if got := IsTemporary(c.err); got != c.want {
			t.Errorf("IsTemporary(%v) = %v", c.err, got)
		}
	}
}
