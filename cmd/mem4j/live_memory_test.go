package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveMemoryCommands runs the commands against the configured server,
// which embeds real text, and deletes the memories it created.
func TestLiveMemoryCommands(t *testing.T) {
	if os.Getenv("MEM4J_LIVE") == "" {
		t.Skip("set MEM4J_LIVE=1 to run against the live server")
	}
	command := func(args ...string) (string, string, error) {
		var stdout, stderr bytes.Buffer
		err := run(args, strings.NewReader("Edited through stdin."), &stdout, &stderr)
		return stdout.String(), stderr.String(), err
	}
	ok := func(want string, args ...string) {
		t.Helper()
		stdout, stderr, err := command(args...)
		if err != nil || stderr != "" || !strings.Contains(stdout, want) {
			t.Fatalf("%v: err = %v, stderr = %q, stdout = %q, want %q", args, err, stderr, stdout, want)
		}
	}
	prefix := fmt.Sprintf("_livetest-cli-%d-", time.Now().UnixNano())
	scope, e1, e2, written := prefix+"scope", prefix+"tool", prefix+"db", prefix+"write"
	inst, rem, stmt, event := prefix+"inst", prefix+"rem", prefix+"stmt", prefix+"event"
	cleanup := [][]string{
		{"instruction", "delete", "-key", inst}, {"reminder", "delete", "-key", rem},
		{"statement", "delete", "-key", stmt}, {"event", "delete", "-key", event},
		{"entity", "delete", "-name", e1}, {"entity", "delete", "-name", e2}, {"entity", "delete", "-name", written}, {"scope", "delete", "-name", scope},
	}
	t.Cleanup(func() {
		for _, args := range cleanup {
			if _, _, err := command(args...); err != nil && !strings.Contains(err.Error(), "not found") {
				t.Errorf("clean up %v: %v", args, err)
			}
		}
	})

	ok("created", "scope", "create", "-name", scope, "-description", "d")
	ok("created", "instruction", "create", "-key", inst, "-title", "t", "-scope", scope, "-body", "b")
	ok("updated", "instruction", "edit", "-key", inst, "-file", "-")
	ok("Edited through stdin.", "instruction", "recall", "-scope", scope)
	ok("created", "reminder", "create", "-key", rem, "-title", "t", "-description", "when brewing jasmine tea", "-scope", scope, "-body", "Use a glass pot.")
	ok("Use a glass pot.", "reminder", "recall", "-scope", scope, "-query", "brew jasmine tea", "-threshold", "0.5")

	ok("created", "entity", "create", "-name", e1, "-description", "Go CLI tool for shared agent memory")
	ok("created", "entity", "create", "-name", e2, "-description", "Neo4j AuraDB cloud graph database")
	ok("linked", "entity", "link", "-from", e1, "-to", e2, "-type", "USES")
	ok("created", "statement", "create", "-key", stmt, "-title", "query mode", "-entity", e1, "-body", "The CLI runs read-only Cypher queries.")
	bodyFile := filepath.Join(t.TempDir(), "body.md")
	ok("wrote", "statement", "get", "-key", stmt, "-file", bodyFile)
	if body, err := os.ReadFile(bodyFile); err != nil || string(body) != "The CLI runs read-only Cypher queries." {
		t.Errorf("body file = %q, err = %v", body, err)
	}
	ok("updated", "statement", "edit", "-key", stmt, "-file", bodyFile)
	ok("created", "event", "create", "-key", event, "-title", "Initial launch", "-occurred-at", "2026-11-23", "-entity", e1, "-body", "Launched back-data support.")
	ok(e1, "entity", "recall", "-query", "shared agent memory CLI", "-threshold", "0", "-limit", "50")
	ok(stmt, "statement", "recall", "-entity", e1, "-query", "read-only Cypher queries", "-threshold", "0.5")
	ok(event, "event", "recall", "-entity", e1, "-query", "back-data support launch", "-threshold", "0.5")
	ok("query mode", "entity", "neighbors", "-name", e1)
	ok(`{"c":1}`, "graph", "query", "-cypher", fmt.Sprintf("MATCH (e:Entity {name: %q}) RETURN count(e) AS c", e1))

	if stdout, stderr, err := command("statement", "recall", "-entity", e2, "-query", "anything"); err != nil || stdout != "" || !strings.HasPrefix(stderr, "mem4j: no statements") {
		t.Errorf("empty recall: err = %v, stdout = %q, stderr = %q", err, stdout, stderr)
	}
	if _, _, err := command("scope", "delete", "-name", scope); err == nil || !strings.Contains(err.Error(), "linked") {
		t.Errorf("deleting a used scope: err = %v", err)
	}
	if _, _, err := command("graph", "query", "-cypher", fmt.Sprintf("CREATE (:Entity {name: %q})", written)); err == nil {
		t.Error("graph query accepted a write")
	}
	ok(`{"c":0}`, "graph", "query", "-cypher", fmt.Sprintf("MATCH (e:Entity {name: %q}) RETURN count(e) AS c", written))
}
