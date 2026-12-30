package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/query"
	"github.com/nil-park/mem4j/internal/siwc"
)

// TestLiveFunctionCalls needs two rounds of calls before the model can answer.
// Its tools return fixed text, so no memory is read or changed.
func TestLiveFunctionCalls(t *testing.T) {
	if os.Getenv("MEM4J_LIVE") == "" {
		t.Skip("set MEM4J_LIVE=1 to call ChatGPT with the signed-in plan")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	serverURL, err := configuredServerURL()
	if err != nil {
		t.Fatal(err)
	}
	server, err := openServer(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	token, err := server.AccessToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("token expires in %s", time.Until(token.ExpiresAt).Round(time.Second))

	var stream bytes.Buffer
	client := siwc.NewClientWithStore(nil)
	client.HTTPClient = &http.Client{Transport: streamRecorder{&stream}}

	facts := map[string]string{
		"get_project alpha": `{"owner":"kim"}`, "get_project beta": `{"owner":"lee"}`,
		"get_contact kim": `{"email":"kim@example.com"}`, "get_contact lee": `{"email":"lee@example.com"}`,
	}
	parameters := func(name string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{%q:{"type":"string"},"note":{"type":"string"}},"required":[%q],"additionalProperties":false}`, name, name))
	}
	// Caching needs at least 1,024 tokens, and the first line keeps earlier runs out.
	runID := fmt.Sprintf("mem4j-live-%d", time.Now().UnixNano())
	rules := "Run " + runID + ".\nLook facts up with the tools and never guess them.\n" +
		strings.Repeat("Reference note: every project has exactly one owner, and every owner has exactly one contact.\n", 150)
	req := siwc.ResponsesRequest{
		SessionID: runID,
		Model:     query.SIWCModel,
		Reasoning: &siwc.ReasoningConfig{Effort: "low"},
		Input: []siwc.InputItem{
			siwc.InputMessage{Role: "developer", Content: rules},
			siwc.InputMessage{Role: "user", Content: "What are the email addresses of the owners of projects alpha and beta?"},
		},
		Tools: []siwc.ToolNamespace{{Name: "directory", Description: "Projects and people.", Functions: []siwc.FunctionTool{
			{Name: "get_project", Description: "Returns the owner of a project.", Parameters: parameters("name")},
			{Name: "get_contact", Description: "Returns the email address of a person.", Parameters: parameters("name")},
		}}},
	}

	const maxRequests = 6
	rounds := 0
	for range maxRequests {
		stream.Reset()
		start := time.Now()
		res, err := client.StreamResponses(ctx, token.AccessToken, req)
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, item := range res.Output {
			kinds = append(kinds, item.Type)
			req.Input = append(req.Input, item)
		}
		t.Logf("%s, items %v, raw usage %s", time.Since(start).Round(time.Millisecond), kinds, rawUsage(stream.String()))
		if rounds > 0 && res.Usage.CachedTokens == 0 {
			t.Errorf("request %d did not read the prompt cache", rounds+1)
		}
		calls, err := res.FunctionCalls()
		if err != nil {
			t.Fatal(err)
		}
		if len(calls) == 0 {
			t.Logf("answer after %d rounds: %s", rounds, res.Text)
			if rounds < 2 || !strings.Contains(res.Text, "kim@example.com") || !strings.Contains(res.Text, "lee@example.com") {
				t.Error("the answer does not come from two rounds of calls")
			}
			return
		}
		rounds++
		for _, call := range calls {
			t.Logf("call %s.%s %s", call.Namespace, call.Name, call.Arguments)
			var in struct{ Name string }
			output := "error: arguments are not valid JSON"
			if json.Unmarshal([]byte(call.Arguments), &in) == nil {
				output = "error: not found"
				if fact, ok := facts[call.Name+" "+strings.ToLower(in.Name)]; ok {
					output = fact
				}
			}
			req.Input = append(req.Input, siwc.FunctionCallOutput{CallID: call.CallID, Output: output})
		}
	}
	t.Errorf("no answer after %d requests", maxRequests)
}

// streamRecorder copies response bodies to show fields that siwc does not read.
type streamRecorder struct{ to io.Writer }

func (r streamRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err == nil {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.TeeReader(resp.Body, r.to), resp.Body}
	}
	return resp, err
}

func rawUsage(stream string) string {
	for line := range strings.Lines(stream) {
		data, ok := strings.CutPrefix(line, "data: ")
		var event struct {
			Type     string
			Response struct{ Usage json.RawMessage }
		}
		if ok && json.Unmarshal([]byte(data), &event) == nil && event.Type == "response.completed" {
			return string(event.Response.Usage)
		}
	}
	return "missing"
}
