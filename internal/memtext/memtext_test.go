package memtext

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/graph"
)

func TestNormalizeTextComposesHangul(t *testing.T) {
	if got := NormalizeText("가\r\n"); got != "가\n" {
		t.Errorf("got %q, want %q", got, "가\n")
	}
}

func TestWriteScopes(t *testing.T) {
	var buf bytes.Buffer
	WriteScopes(&buf, []graph.Scope{{Name: "듀오 세션", Description: "2인 작업", DisableModelInvocation: true}})
	got := buf.String()
	if !strings.Contains(got, `name="듀오 세션"`) || !strings.Contains(got, "disableModelInvocation=true") || !strings.Contains(got, "2인 작업") {
		t.Errorf("writeScopes output = %q", got)
	}
}

func TestWriteRemindersAndEmptyNotice(t *testing.T) {
	var buf bytes.Buffer
	WriteReminders(&buf, []graph.Reminder{{
		Key:    "abc2345678",
		Title:  "English commits",
		Body:   "Write commit messages in English.",
		Scopes: []string{"git", "user"},
		Score:  0.875,
	}}, Extras{Score: true})
	got := buf.String()
	if !strings.Contains(got, `key="abc2345678"`) || !strings.Contains(got, `score="0.875"`) || !strings.Contains(got, "Write commit messages in English.") {
		t.Errorf("writeReminders output = %q", got)
	}
	buf.Reset()
	WriteEmptyReminderNotice(&buf, []string{"no-such-scope"})
	if !strings.Contains(buf.String(), "unknown scopes: no-such-scope") {
		t.Errorf("writeEmptyReminderNotice output = %q", buf.String())
	}
}

func TestWriteEmptyMergeNotice(t *testing.T) {
	var buf bytes.Buffer
	WriteEmptyMergeNotice(&buf, nil)
	if got := buf.String(); !strings.Contains(got, "no instructions apply") || strings.Contains(got, "unknown scopes") {
		t.Errorf("existing scopes notice = %q", got)
	}
	buf.Reset()
	WriteEmptyMergeNotice(&buf, []string{"missing-a", "missing-b"})
	if got := buf.String(); !strings.Contains(got, "missing-a") || !strings.Contains(got, "missing-b") {
		t.Errorf("unknown scopes notice = %q, want both scope names", got)
	}
}

func TestWriteBackDataFormats(t *testing.T) {
	var buf bytes.Buffer
	WriteEntities(&buf, []graph.Entity{{Name: "mem4j", Description: "CLI", IsScope: false, Score: 0.912}}, true)
	WriteStatements(&buf, []graph.Statement{{Key: "k1", Title: "T1", Body: "B1", Entities: []string{"mem4j"}}}, Extras{})
	WriteEvents(&buf, []graph.Event{{Key: "e1", Title: "ET1", OccurredAt: "2026-11-23", Body: "EB1", Entities: []string{"mem4j"}}}, Extras{})
	WriteNeighbors(&buf, graph.NeighborView{
		Root:  "mem4j",
		Edges: []graph.HubEdge{{From: "mem4j", Type: "USES", To: "Neo4j AuraDB"}},
	})
	got := buf.String()
	for _, want := range []string{`name="mem4j"`, `score="0.912"`, `title="T1"`, `occurredAt="2026-11-23"`, `type="USES"`} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
}

func TestExtrasSelectAttributes(t *testing.T) {
	stmts := []graph.Statement{{Key: "k", Title: "t", Description: "a \"b\"", Body: "x", Entities: []string{"e"}, Score: 0.5}}
	cases := map[string]struct {
		extras Extras
		want   string
	}{
		"neither":     {Extras{}, `<statement key="k" title="t" entities="e">`},
		"description": {Extras{Description: true}, `<statement key="k" title="t" entities="e" description="a \"b\"">`},
		"both":        {Extras{Description: true, Score: true}, `<statement key="k" title="t" entities="e" description="a \"b\"" score="0.500">`},
	}
	for name, tc := range cases {
		var buf bytes.Buffer
		WriteStatements(&buf, stmts, tc.extras)
		if want := tc.want + "\nx\n</statement>\n\n"; buf.String() != want {
			t.Errorf("%s: got %q, want %q", name, buf.String(), want)
		}
	}
}

func TestNormalizeOccurredAt(t *testing.T) {
	got, err := NormalizeOccurredAt("2026-11-17")
	if err != nil || got != "2026-11-17" {
		t.Fatalf("date only: got (%q, %v)", got, err)
	}
	got, err = NormalizeOccurredAt("2026-11-23T23:30:00+09:00")
	if err != nil || got != "2026-11-23T14:30:00Z" {
		t.Fatalf("kst to utc: got (%q, %v)", got, err)
	}
	if _, err := NormalizeOccurredAt("2026/11/17"); err == nil {
		t.Error("expected error for invalid date format")
	}
}
