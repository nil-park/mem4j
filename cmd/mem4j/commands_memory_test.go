package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nil-park/mem4j/internal/remote"
)

// These mistakes have to surface without the server, which has no settings here.
func TestUsageErrorsBeforeContactingServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cases := map[string]struct {
		args []string
		want string
	}{
		"no command":             {nil, "usage:"},
		"unknown resource":       {[]string{"drop"}, "unknown resource"},
		"missing action":         {[]string{"scope"}, "usage:"},
		"unknown action":         {[]string{"reminder", "drop"}, "unknown reminder action"},
		"extra argument":         {[]string{"scope", "list", "extra"}, "unexpected arguments"},
		"removed credentials":    {[]string{"scope", "list", "-credentials", "x"}, "not defined: -credentials"},
		"body and file":          {[]string{"instruction", "edit", "-key", "k", "-body", "b", "-file", "-"}, "only one of -body or -file"},
		"query and file":         {[]string{"event", "recall", "-query", "q", "-file", "-"}, "only one of -query or -file"},
		"cypher and file":        {[]string{"graph", "query", "-cypher", "RETURN 1", "-file", "-"}, "only one of -cypher or -file"},
		"no body":                {[]string{"reminder", "create", "-title", "t"}, "requires -body or -file"},
		"empty output file":      {[]string{"statement", "get", "-key", "k", "-file", ""}, "-file cannot be empty"},
		"file not UTF-8":         {[]string{"statement", "create", "-file", "-"}, "not UTF-8"},
		"recall without scope":   {[]string{"instruction", "recall"}, "at least one -scope or -state"},
		"recall blank scope":     {[]string{"instruction", "recall", "-state", "s.json", "-scope", " "}, "-scope cannot be empty"},
		"valid without settings": {[]string{"scope", "list"}, "config.json"},
	}
	for name, tc := range cases {
		err := run(tc.args, strings.NewReader("\xb0\xa1"), io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, tc.want)
		}
	}
}

func TestMemoryCommandsBecomeToolCalls(t *testing.T) {
	bodyPath := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(bodyPath, []byte("line1\n가"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ command, tool, input string }{
		{"scope list", "scope_list", `{}`},
		{"scope create -name n -description d", "scope_create", `{"name":"n","description":"d"}`},
		{"scope create -name n -description d -disable-model-invocation", "scope_create", `{"name":"n","description":"d","disableModelInvocation":true}`},
		{"scope edit -name n -description d", "scope_edit", `{"name":"n","description":"d"}`},
		{"scope link -from a -to b -type USES", "scope_link", `{"from":"a","to":"b","type":"USES"}`},
		{"scope unlink -from a -to b -type USES", "scope_unlink", `{"from":"a","to":"b","type":"USES"}`},
		{"scope neighbors -name n", "scope_neighbors", `{"name":"n","depth":1}`},
		{"scope delete -name n", "scope_delete", `{"name":"n"}`},

		{"instruction recall -scope a -scope b", "instruction_recall", `{"scopes":["a","b"]}`},
		{"instruction get -key k", "instruction_get", `{"key":"k"}`},
		{"instruction create -key k -title t -scope a -scope b -body x", "instruction_create", `{"key":"k","title":"t","body":"x","scopes":["a","b"]}`},
		{"instruction edit -key k -title t", "instruction_edit", `{"key":"k","title":"t"}`},
		{"instruction edit -key k -file " + bodyPath, "instruction_edit", `{"key":"k","body":"line1\n가"}`},
		{"instruction link -key k -scope s", "instruction_link", `{"key":"k","scope":"s"}`},
		{"instruction unlink -key k -scope s", "instruction_unlink", `{"key":"k","scope":"s"}`},
		{"instruction delete -key k", "instruction_delete", `{"key":"k"}`},

		{"reminder recall -scope a -query q -threshold 0", "reminder_recall", `{"query":"q","threshold":0,"limit":5,"scopes":["a"]}`},
		{"reminder get -key k", "reminder_get", `{"key":"k"}`},
		{"reminder create -title t -description d -scope a -body x", "reminder_create", `{"title":"t","description":"d","body":"x","scopes":["a"]}`},
		{"reminder create -key k -title t -description d -scope a -file -", "reminder_create", `{"key":"k","title":"t","description":"d","body":"stdin","scopes":["a"]}`},
		{"reminder edit -key k -title t -description d -body x", "reminder_edit", `{"key":"k","title":"t","description":"d","body":"x"}`},
		{"reminder edit -key k -description=", "reminder_edit", `{"key":"k","description":""}`},
		{"reminder link -key k -scope s", "reminder_link", `{"key":"k","scope":"s"}`},
		{"reminder unlink -key k -scope s", "reminder_unlink", `{"key":"k","scope":"s"}`},
		{"reminder delete -key k", "reminder_delete", `{"key":"k"}`},

		{"entity list", "entity_list", `{}`},
		{"entity recall -file -", "entity_recall", `{"query":"stdin","threshold":0.75,"limit":5}`},
		{"entity create -name n -description d", "entity_create", `{"name":"n","description":"d"}`},
		{"entity edit -name n -new-name m", "entity_edit", `{"name":"n","newName":"m"}`},
		{"entity edit -name n -description d", "entity_edit", `{"name":"n","description":"d"}`},
		{"entity link -from a -to b -type USES", "entity_link", `{"from":"a","to":"b","type":"USES"}`},
		{"entity unlink -from a -to b -type USES", "entity_unlink", `{"from":"a","to":"b","type":"USES"}`},
		{"entity neighbors -name n -depth 3", "entity_neighbors", `{"name":"n","depth":3}`},
		{"entity delete -name n", "entity_delete", `{"name":"n"}`},

		{"statement list -entity e", "statement_list", `{"entity":"e"}`},
		{"statement get -key k", "statement_get", `{"key":"k"}`},
		{"statement get -key k -file -", "statement_get", `{"key":"k","bodyOnly":true}`},
		{"statement recall -query q -entity a -entity b -limit 9", "statement_recall", `{"query":"q","threshold":0.75,"limit":9,"entities":["a","b"]}`},
		{"statement create -title t -entity a -body x", "statement_create", `{"title":"t","body":"x","entities":["a"]}`},
		{"statement create -key k -title t -description d -entity a -body x", "statement_create", `{"key":"k","title":"t","description":"d","body":"x","entities":["a"]}`},
		{"statement edit -key k -title t -description d -body x", "statement_edit", `{"key":"k","title":"t","description":"d","body":"x"}`},
		{"statement link -key k -entity e", "statement_link", `{"key":"k","entity":"e"}`},
		{"statement unlink -key k -entity e", "statement_unlink", `{"key":"k","entity":"e"}`},
		{"statement delete -key k", "statement_delete", `{"key":"k"}`},

		{"event list -entity e", "event_list", `{"entity":"e"}`},
		{"event get -key k -file out.md", "event_get", `{"key":"k","bodyOnly":true}`},
		{"event recall -query q", "event_recall", `{"query":"q","threshold":0.75,"limit":5}`},
		{"event create -title t -occurred-at 2026-12-29 -entity a -body x", "event_create", `{"title":"t","body":"x","entities":["a"],"occurredAt":"2026-12-29"}`},
		{"event edit -key k -occurred-at 2026-12-29", "event_edit", `{"key":"k","occurredAt":"2026-12-29"}`},
		{"event link -key k -entity e", "event_link", `{"key":"k","entity":"e"}`},
		{"event unlink -key k -entity e", "event_unlink", `{"key":"k","entity":"e"}`},
		{"event delete -key k", "event_delete", `{"key":"k"}`},

		{"graph query -cypher RETURN", "graph_query", `{"cypher":"RETURN"}`},
	}
	for _, tc := range cases {
		cmd, err := parseCommand(strings.Split(tc.command, " "), strings.NewReader("stdin"))
		if err != nil {
			t.Errorf("%s: %v", tc.command, err)
			continue
		}
		got, err := json.Marshal(cmd.call.input)
		if err != nil {
			t.Fatal(err)
		}
		if cmd.call.tool != tc.tool || !sameJSON(t, string(got), tc.input) {
			t.Errorf("%s: %s %s, want %s %s", tc.command, cmd.call.tool, got, tc.tool, tc.input)
		}
	}
}

func TestGetWritesExactBodyToFile(t *testing.T) {
	const body = "- 첫 줄\n\n끝\n"
	tools := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	tools.AddTool(&mcp.Tool{Name: "statement_get", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if !strings.Contains(string(req.Params.Arguments), `"bodyOnly":true`) {
			return nil, errors.New("the whole memory was requested")
		}
		if strings.Contains(string(req.Params.Arguments), "missing") {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "not found"}}}, nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: body}}}, nil
	})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return tools }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	defer ts.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	configPath, err := defaultConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	keyPath, err := remote.DefaultAPIKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	writeViewFixture(t, configPath, `{"default":{"serverUrl":"`+ts.URL+`"}}`)
	writeViewFixture(t, keyPath, "key")

	path := filepath.Join(home, "body.md")
	var stdout bytes.Buffer
	if err := run([]string{"statement", "get", "-key", "k", "-file", path}, nil, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != body {
		t.Errorf("file = %q, err = %v", got, err)
	}
	if strings.Contains(stdout.String(), "첫 줄") {
		t.Errorf("stdout repeats the body: %q", stdout.String())
	}
	if err := run([]string{"statement", "get", "-key", "missing", "-file", path}, nil, io.Discard, io.Discard); err == nil {
		t.Error("a missing key succeeded")
	}
	if got, _ := os.ReadFile(path); string(got) != body {
		t.Errorf("a failed get changed the file to %q", got)
	}
	stdout.Reset()
	if err := run([]string{"statement", "get", "-key", "k", "-file", "-"}, nil, &stdout, io.Discard); err != nil || stdout.String() != body {
		t.Errorf("stdout = %q, err = %v", stdout.String(), err)
	}
}

func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	normalize := func(s string) string {
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatal(err)
		}
		out, _ := json.Marshal(v)
		return string(out)
	}
	return normalize(a) == normalize(b)
}

func TestInstructionRecallSendsAndSavesActiveScopes(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := saveSessionState(statePath, sessionState{Scopes: []string{"a"}, ExcludedScopes: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	cmd, err := parseCommand([]string{"instruction", "recall", "-state", statePath, "-scope", "b", "-scope", "x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if err := cmd.call.prepare(&stderr); err != nil {
		t.Fatal(err)
	}
	want := []string{"a", "b"}
	if got := cmd.call.input.(*remote.InstructionRecallInput).Scopes; !slices.Equal(got, want) {
		t.Errorf("sent scopes = %v, want %v", got, want)
	}
	if st, err := loadSessionState(statePath); err != nil || !slices.Equal(st.Scopes, want) {
		t.Errorf("saved scopes = %v, want %v (err = %v)", st.Scopes, want, err)
	}
	if !strings.Contains(stderr.String(), "excluded scopes skipped: x") {
		t.Errorf("stderr = %q", stderr.String())
	}
}
