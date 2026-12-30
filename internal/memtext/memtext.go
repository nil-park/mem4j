// Package memtext formats memories for agents and normalizes their text.
package memtext

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/nil-park/mem4j/internal/graph"
	"golang.org/x/text/unicode/norm"
)

// NormalizeText unifies line endings and Hangul composition so that text read
// on any OS compares equal.
func NormalizeText(text string) string {
	return norm.NFC.String(strings.ReplaceAll(text, "\r\n", "\n"))
}

// NormalizeOccurredAt keeps a date as it is and converts a timestamp to UTC.
func NormalizeOccurredAt(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if _, err := time.Parse(time.DateOnly, v); err == nil {
		return v, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	return "", fmt.Errorf("%q (expected YYYY-MM-DD or RFC3339 timestamp)", raw)
}

// WriteMerged tags each instruction with its scopes, so the agent can weigh
// conflicting instructions by where they come from.
func WriteMerged(w io.Writer, instructions []graph.Instruction) {
	for _, inst := range instructions {
		fmt.Fprintf(w, "<instruction key=%q title=%q scopes=%q>\n%s\n</instruction>\n\n",
			inst.Key, inst.Title, strings.Join(inst.Scopes, ", "), strings.TrimRight(inst.Body, "\n"))
	}
}

func WriteEmptyMergeNotice(w io.Writer, missing []string) {
	if len(missing) == 0 {
		fmt.Fprintln(w, "mem4j: no instructions apply to the requested scopes")
		return
	}
	fmt.Fprintf(w, "mem4j: no instructions apply (unknown scopes: %s)\n", strings.Join(missing, ", "))
}

func WriteScopes(w io.Writer, scopes []graph.Scope) {
	for _, s := range scopes {
		fmt.Fprintf(w, "<scope name=%q disableModelInvocation=%t>\n%s\n</scope>\n\n",
			s.Name, s.DisableModelInvocation, strings.TrimRight(s.Description, "\n"))
	}
}

// Extras selects the attributes that only some outputs show.
type Extras struct{ Description, Score bool }

func (x Extras) attributes(description string, score float64) string {
	var b strings.Builder
	if x.Description {
		fmt.Fprintf(&b, " description=%q", description)
	}
	if x.Score {
		fmt.Fprintf(&b, " score=\"%.3f\"", score)
	}
	return b.String()
}

func WriteReminders(w io.Writer, reminders []graph.Reminder, extras Extras) {
	for _, r := range reminders {
		fmt.Fprintf(w, "<reminder key=%q title=%q scopes=%q%s>\n%s\n</reminder>\n\n",
			r.Key, r.Title, strings.Join(r.Scopes, ", "), extras.attributes(r.Description, r.Score), strings.TrimRight(r.Body, "\n"))
	}
}

func WriteEmptyReminderNotice(w io.Writer, missing []string) {
	if len(missing) == 0 {
		fmt.Fprintln(w, "mem4j: no reminders match the query in the requested scopes")
		return
	}
	fmt.Fprintf(w, "mem4j: no reminders match (unknown scopes: %s)\n", strings.Join(missing, ", "))
}

func WriteEntities(w io.Writer, entities []graph.Entity, withScore bool) {
	for _, e := range entities {
		if withScore {
			fmt.Fprintf(w, "<entity name=%q isScope=%t score=\"%.3f\">\n%s\n</entity>\n\n",
				e.Name, e.IsScope, e.Score, strings.TrimRight(e.Description, "\n"))
			continue
		}
		fmt.Fprintf(w, "<entity name=%q isScope=%t>\n%s\n</entity>\n\n",
			e.Name, e.IsScope, strings.TrimRight(e.Description, "\n"))
	}
}

func WriteStatements(w io.Writer, stmts []graph.Statement, extras Extras) {
	for _, s := range stmts {
		fmt.Fprintf(w, "<statement key=%q title=%q entities=%q%s>\n%s\n</statement>\n\n",
			s.Key, s.Title, strings.Join(s.Entities, ", "), extras.attributes(s.Description, s.Score), strings.TrimRight(s.Body, "\n"))
	}
}

func WriteEvents(w io.Writer, events []graph.Event, extras Extras) {
	for _, e := range events {
		fmt.Fprintf(w, "<event key=%q title=%q occurredAt=%q entities=%q%s>\n%s\n</event>\n\n",
			e.Key, e.Title, e.OccurredAt, strings.Join(e.Entities, ", "), extras.attributes(e.Description, e.Score), strings.TrimRight(e.Body, "\n"))
	}
}

func WriteNeighbors(w io.Writer, view graph.NeighborView) {
	for _, edge := range view.Edges {
		fmt.Fprintf(w, "<link from=%q type=%q to=%q />\n", edge.From, edge.Type, edge.To)
	}
	if len(view.Edges) > 0 && (len(view.Statements) > 0 || len(view.Events) > 0) {
		fmt.Fprintln(w)
	}
	WriteStatements(w, view.Statements, Extras{Description: true})
	WriteEvents(w, view.Events, Extras{Description: true})
}

func WriteJSONLines(w io.Writer, rows []map[string]any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, row := range rows {
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	return nil
}
