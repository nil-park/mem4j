package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"github.com/nil-park/mem4j/internal/cloudlog"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/vertex"
)

// TestLiveMemoryTools runs every tool against the live graph under a unique
// prefix and deletes the nodes it created.
func TestLiveMemoryTools(t *testing.T) {
	if os.Getenv("MEM4J_LIVE") == "" {
		t.Skip("set MEM4J_LIVE=1 to run against the live graph")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cred, err := graph.ReadCredentials(filepath.Join(home, ".config", "mem4j", ".secrets", "neo4j.txt"))
	if err != nil {
		t.Fatal(err)
	}
	driver, err := neo4j.NewDriverWithContext(cred.URI, neo4j.BasicAuth(cred.Username, cred.Password, ""))
	if err != nil {
		t.Fatal(err)
	}
	prefix := fmt.Sprintf("_livetest-mcp-%d-", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := neo4j.ExecuteQuery(ctx, driver, "MATCH (n) WHERE n.key STARTS WITH $p OR n.name STARTS WITH $p DETACH DELETE n",
			map[string]any{"p": prefix}, neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(cred.Database)); err != nil {
			t.Errorf("clean up %s: %v", prefix, err)
		}
		_ = driver.Close(ctx)
	})

	// One axis per text keeps test memories away from real ones.
	embed := func(_ context.Context, text, _ string) ([]float64, error) {
		vec := make([]float64, vertex.Dimensions)
		vec[len(text)%2] = 1
		return vec, nil
	}
	srv := &server{apiKey: testKey, memory: &memoryTools{store: graph.NewStore(driver, cred.Database), embed: embed}, logger: cloudlog.New(os.Stderr)}
	session := connectMCP(t, srv)
	called := map[string]bool{}
	ok := func(tool string, args map[string]any, want string) {
		t.Helper()
		called[tool] = true
		text, res := callTool(t, session, tool, args)
		if res.IsError || !strings.Contains(text, want) {
			t.Fatalf("%s: isError = %v, text = %q, want %q", tool, res.IsError, text, want)
		}
	}
	notice := func(tool string, args map[string]any) {
		t.Helper()
		text, res := callTool(t, session, tool, args)
		if res.IsError || res.Meta[remote.NoticeMetaKey] != true || !strings.HasPrefix(text, "mem4j: no ") {
			t.Fatalf("%s: isError = %v, meta = %v, text = %q, want a notice", tool, res.IsError, res.Meta, text)
		}
	}
	type a = map[string]any
	s1, s2, e1, e2 := prefix+"s1", prefix+"s2", prefix+"e1", prefix+"e2"
	inst, rem, stmt, event := prefix+"inst", prefix+"rem", prefix+"stmt", prefix+"event"

	ok("scope_create", a{"name": s1, "description": "d"}, s1)
	ok("scope_create", a{"name": s2, "description": "d"}, s2)
	ok("scope_edit", a{"name": s1, "description": "edited scope"}, s1)
	ok("scope_list", a{}, "edited scope")
	ok("scope_link", a{"from": s1, "to": s2, "type": "USES"}, "linked")
	ok("scope_neighbors", a{"name": s2}, s1)
	ok("scope_unlink", a{"from": s1, "to": s2, "type": "USES"}, "unlinked")

	notice("instruction_recall", a{"scopes": []string{s1}})
	ok("instruction_create", a{"key": inst, "title": "t", "body": "b", "scopes": []string{s1}}, inst)
	ok("instruction_edit", a{"key": inst, "body": "edited instruction"}, inst)
	ok("instruction_recall", a{"scopes": []string{s1}}, "edited instruction")
	ok("instruction_get", a{"key": inst}, "edited instruction")
	ok("instruction_link", a{"key": inst, "scope": s2}, "linked")
	notice("instruction_recall", a{"scopes": []string{s1}})
	ok("instruction_unlink", a{"key": inst, "scope": s2}, "unlinked")

	ok("reminder_create", a{"key": rem, "title": "t", "description": "dd", "body": "b", "scopes": []string{s1}}, rem)
	ok("reminder_edit", a{"key": rem, "body": "edited reminder"}, rem)
	ok("reminder_recall", a{"query": "qq", "scopes": []string{s1}}, "edited reminder")
	notice("reminder_recall", a{"query": "q", "scopes": []string{s1}})
	ok("reminder_get", a{"key": rem}, `description="dd"`)
	ok("reminder_link", a{"key": rem, "scope": s2}, "linked")
	ok("reminder_unlink", a{"key": rem, "scope": s2}, "unlinked")

	ok("entity_create", a{"name": e1, "description": "dd"}, e1)
	ok("entity_create", a{"name": e2, "description": "dd"}, e2)
	ok("entity_edit", a{"name": e1, "description": "edited entity"}, e1)
	ok("entity_list", a{}, "edited entity")
	ok("entity_recall", a{"query": "q", "threshold": 0.99}, e1)
	ok("entity_link", a{"from": e1, "to": e2, "type": "USES"}, "linked")
	ok("entity_unlink", a{"from": e1, "to": e2, "type": "USES"}, "unlinked")

	ok("instruction_link", a{"key": inst, "scope": s2}, "linked")
	client := connect(t, srv, testKey)
	for _, tt := range []struct {
		scopes []string
		want   int
	}{{[]string{s1}, 0}, {[]string{s1, s2}, 1}} {
		got, err := client.SessionContext(t.Context(), tt.scopes)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Instructions) != tt.want ||
			!slices.ContainsFunc(got.AllScopes, func(s graph.Scope) bool { return s.Name == s1 && s.Description == "edited scope" }) ||
			!slices.ContainsFunc(got.Entities, func(e graph.Entity) bool { return e.Name == e1 }) {
			t.Fatalf("session context for %v: %d instructions, %d scopes, %d entities", tt.scopes, len(got.Instructions), len(got.AllScopes), len(got.Entities))
		}
	}
	ok("instruction_unlink", a{"key": inst, "scope": s2}, "unlinked")

	ok("statement_create", a{"key": stmt, "title": "t", "body": "bb", "entities": []string{e1}}, stmt)
	ok("statement_edit", a{"key": stmt, "body": "edited statement"}, stmt)
	ok("statement_list", a{"entity": e1}, "edited statement")
	ok("statement_recall", a{"query": "qq", "entities": []string{e1}}, "edited statement")
	notice("statement_recall", a{"query": "q", "entities": []string{e1}})
	ok("statement_get", a{"key": stmt}, `description="bb"`)
	if text, res := callTool(t, session, "statement_get", a{"key": stmt, "bodyOnly": true}); res.IsError || text != "edited statement" {
		t.Errorf("statement body = %q", text)
	}
	if text, res := callTool(t, session, "statement_get", a{"key": prefix + "missing"}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("missing statement: isError = %v, text = %q", res.IsError, text)
	}
	ok("statement_link", a{"key": stmt, "entity": e2}, "linked")
	ok("statement_unlink", a{"key": stmt, "entity": e2}, "unlinked")

	ok("event_create", a{"key": event, "title": "t", "body": "bb", "entities": []string{e1}, "occurredAt": "2026-12-29T09:00:00+09:00"}, event)
	ok("event_list", a{"entity": e1}, `occurredAt="2026-12-29T00:00:00Z" entities="`+e1+`" description="bb"`)
	ok("event_edit", a{"key": event, "occurredAt": "2026-12-28"}, event)
	ok("event_recall", a{"query": "qq", "entities": []string{e1}}, `occurredAt="2026-12-28"`)
	notice("event_recall", a{"query": "q", "entities": []string{e1}})
	ok("event_get", a{"key": event}, `occurredAt="2026-12-28"`)
	ok("event_link", a{"key": event, "entity": e2}, "linked")
	ok("event_unlink", a{"key": event, "entity": e2}, "unlinked")
	ok("entity_neighbors", a{"name": e1}, "edited statement")

	ok("graph_query", a{"cypher": fmt.Sprintf("MATCH (e:Entity {name: %q}) RETURN e.name AS name", e1)}, e1)
	if text, res := callTool(t, session, "graph_query", a{"cypher": fmt.Sprintf("CREATE (:Entity {name: %q})", prefix+"write")}); !res.IsError {
		t.Fatalf("graph_query accepted a write: %q", text)
	}
	ok("graph_query", a{"cypher": fmt.Sprintf("MATCH (e:Entity {name: %q}) RETURN count(e) AS c", prefix+"write")}, `{"c":0}`)
	if text, res := callTool(t, session, "entity_delete", a{"name": e1}); !res.IsError || !strings.Contains(text, "still has 2 linked") {
		t.Fatalf("entity_delete of a used entity: isError = %v, text = %q", res.IsError, text)
	}

	ok("event_delete", a{"key": event}, "deleted")
	ok("statement_delete", a{"key": stmt}, "deleted")
	ok("reminder_delete", a{"key": rem}, "deleted")
	ok("instruction_delete", a{"key": inst}, "deleted")
	ok("entity_delete", a{"name": e1}, "deleted")
	ok("scope_delete", a{"name": s1}, "deleted")

	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if !called[tool.Name] {
			t.Errorf("%s was not exercised", tool.Name)
		}
	}
}
