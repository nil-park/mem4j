package distill

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// testGraph answers the two lookups of trialGraph from fixed rows.
func testGraph(t *testing.T) *trialGraph {
	rows := map[string]string{
		"Statement {key: 's1'}": `{"title":"T","description":"D","occurredAt":"","body":"B","hubs":["app","tool"]}`,
		"Reminder {key: 'r1'}":  `{"title":"T","description":"D","occurredAt":"","body":"B","hubs":["user"]}`,
		"{name: 'app'}":         `{"labels":["Entity"],"description":"app","disabled":false,"edges":[{"from":"app","type":"USES","to":"tool"}],"leaves":[{"label":"Statement","key":"s1"}]}`,
		"{name: 'tool'}":        `{"labels":["Entity"],"description":"tool","disabled":false,"edges":[{"from":"app","type":"USES","to":"tool"}],"leaves":[{"label":"Statement","key":"s1"}]}`,
		"{name: 'user'}":        `{"labels":["Entity","Scope"],"description":"user","disabled":true,"edges":[],"leaves":[{"label":"Reminder","key":"r1"},{"label":"Instruction","key":"i1"}]}`,
		"{name: 'idle'}":        `{"labels":["Entity","Scope"],"description":"idle","disabled":true,"edges":[],"leaves":[]}`,
	}
	return newTrialGraph(func(_ context.Context, cypher string) (string, error) {
		for part, row := range rows {
			if strings.Contains(cypher, part) {
				return row + "\n", nil
			}
		}
		return "", nil
	})
}

func mustApply(t *testing.T, g *trialGraph, tool, arguments string) trialChange {
	t.Helper()
	change, err := g.apply(t.Context(), tool, json.RawMessage(arguments))
	if err != nil {
		t.Fatalf("%s %s: %v", tool, arguments, err)
	}
	return change
}

func mustRefuse(t *testing.T, g *trialGraph, tool, arguments, want string) {
	t.Helper()
	if _, err := g.apply(t.Context(), tool, json.RawMessage(arguments)); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s %s: err = %v, want %q", tool, arguments, err, want)
	}
}

func TestTrialKeepsChangesForLaterCalls(t *testing.T) {
	g := testGraph(t)
	created := mustApply(t, g, "statement_create", `{"title":"New","body":"본문","entities":["app"]}`)
	want := &Snapshot{Labels: []string{"Statement"}, Key: "trial-1", Title: "New", Description: "본문", Body: "본문", Links: []string{"-[:ABOUT]->(app)"}}
	if created.before != nil || !reflect.DeepEqual(created.after, want) {
		t.Errorf("created = %+v", created.after)
	}
	edited := mustApply(t, g, "statement_edit", `{"key":"trial-1","title":"Newer"}`)
	if edited.before.Title != "New" || edited.after.Title != "Newer" || edited.after.Body != "본문" {
		t.Errorf("edited = %+v -> %+v", edited.before, edited.after)
	}

	renamed := mustApply(t, g, "entity_edit", `{"name":"app","newName":"app2"}`)
	if !reflect.DeepEqual(renamed.after.Links, []string{"(app2)-[:USES]->(tool)"}) {
		t.Errorf("links after renaming = %v", renamed.after.Links)
	}
	// s1 is loaded only now, and the server still knows the old name.
	unlinked := mustApply(t, g, "statement_unlink", `{"key":"s1","entity":"tool"}`)
	if !reflect.DeepEqual(unlinked.after.Links, []string{"-[:ABOUT]->(app2)"}) {
		t.Errorf("links of s1 = %v", unlinked.after.Links)
	}
	mustRefuse(t, g, "statement_link", `{"key":"s1","entity":"app"}`, `entity "app" not found`)

	// tool has no statements any more, but app2 does.
	deleted := mustApply(t, g, "entity_delete", `{"name":"tool"}`)
	if deleted.before == nil || deleted.after != nil {
		t.Errorf("deleted = %+v", deleted)
	}
	mustRefuse(t, g, "entity_delete", `{"name":"app2"}`, "still has 2 linked")
	mustApply(t, g, "statement_delete", `{"key":"s1"}`)
	mustApply(t, g, "statement_delete", `{"key":"trial-1"}`)
	mustRefuse(t, g, "statement_edit", `{"key":"s1","title":"x"}`, "not found")
	if change := mustApply(t, g, "entity_delete", `{"name":"app2"}`); len(change.before.Links) != 0 {
		t.Errorf("app2 is still linked: %v", change.before.Links)
	}
}

func TestTrialSkipsKeysThatTheModelTook(t *testing.T) {
	g := testGraph(t)
	mustApply(t, g, "statement_create", `{"key":"trial-1","title":"a","body":"b","entities":["app"]}`)
	if change := mustApply(t, g, "statement_create", `{"title":"c","body":"d","entities":["app"]}`); change.after.Key != "trial-2" {
		t.Errorf("key = %q", change.after.Key)
	}
}

// Deleting a leaf before its hub is loaded must still free the hub.
func TestTrialDeletesLeafBeforeHub(t *testing.T) {
	g := testGraph(t)
	mustApply(t, g, "statement_delete", `{"key":"s1"}`)
	mustApply(t, g, "entity_delete", `{"name":"app"}`)
}

func TestTrialScopeAndEntityShareANode(t *testing.T) {
	g := testGraph(t)
	promoted := mustApply(t, g, "scope_create", `{"name":"app","description":"now a scope","disableModelInvocation":true}`)
	if !reflect.DeepEqual(promoted.after.Labels, []string{"Entity", "Scope"}) || promoted.before.Description != "app" ||
		promoted.after.Description != "now a scope" || !promoted.after.DisableModelInvocation || len(promoted.after.Links) != 1 {
		t.Errorf("promoted = %+v", promoted.after)
	}
	mustRefuse(t, g, "entity_edit", `{"name":"app","newName":"b"}`, "Scope label")

	rest := mustApply(t, g, "scope_delete", `{"name":"idle"}`)
	if rest.after == nil || !reflect.DeepEqual(rest.after.Labels, []string{"Entity"}) || rest.after.DisableModelInvocation {
		t.Errorf("after deleting the scope = %+v", rest.after)
	}
	mustRefuse(t, g, "scope_delete", `{"name":"idle"}`, "not found")
	// Instructions count too, although the model cannot change them.
	mustRefuse(t, g, "scope_delete", `{"name":"user"}`, "still has 2 linked")
}

func TestTrialRefusesWhatTheServerRefuses(t *testing.T) {
	g := testGraph(t)
	for _, c := range [][3]string{
		{"statement_create", `{"title":"a","body":"b","entities":[]}`, "at least one"},
		{"statement_create", `{"title":"a","body":"b","entities":["none"]}`, "not found"},
		{"statement_create", `{"key":"s1","title":"a","body":"b","entities":["app"]}`, "already exists"},
		{"statement_create", `{"title":" ","body":"b","entities":["app"]}`, "title cannot be empty"},
		{"statement_create", `{"title":"a","body":"b","entities":["app"],"occurredAt":"2026-01-01"}`, "unknown field"},
		{"event_create", `{"title":"a","body":"b","entities":["app"],"occurredAt":"yesterday"}`, "occurredAt"},
		{"reminder_create", `{"title":"a","description":"d","body":"b","scopes":["app"]}`, `scope "app" not found`},
		{"statement_edit", `{"key":"s1"}`, "at least one"},
		{"reminder_unlink", `{"key":"r1","scope":"user"}`, "last link"},
		{"reminder_unlink", `{"key":"r1","scope":"idle"}`, "not linked"},
		{"scope_create", `{"name":"-x","description":"d"}`, "must not start"},
		{"scope_create", `{"name":"user","description":"d"}`, "already exists"},
		{"entity_edit", `{"name":"app","newName":"app"}`, "must differ"},
		{"entity_edit", `{"name":"app","newName":"tool"}`, "already exists"},
		{"entity_link", `{"from":"app","to":"app","type":"USES"}`, "itself"},
		{"entity_link", `{"from":"app","to":"tool","type":"ABOUT"}`, "reserved"},
		{"entity_link", `{"from":"app","to":"tool","type":"uses"}`, "UPPER_SNAKE_CASE"},
		{"entity_unlink", `{"from":"tool","to":"app","type":"USES"}`, "not found"},
		{"scope_link", `{"from":"user","to":"app","type":"USES"}`, `scope "app" not found`},
		{"memory_merge", `{}`, "does not know"},
	} {
		mustRefuse(t, g, c[0], c[1], c[2])
	}
	if g.created != 0 {
		t.Errorf("refused calls used %d keys", g.created)
	}

	failing := newTrialGraph(func(context.Context, string) (string, error) { return "", errors.New("server is down") })
	mustRefuse(t, failing, "statement_delete", `{"key":"s1"}`, "server is down")
}
