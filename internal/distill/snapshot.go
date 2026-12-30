package distill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Snapshot is one memory with everything a change can touch. Statements,
// events, and reminders have a key, and scopes and entities have a name.
type Snapshot struct {
	Labels                 []string `json:"labels"`
	Key                    string   `json:"key,omitempty"`
	Name                   string   `json:"name,omitempty"`
	Title                  string   `json:"title,omitempty"`
	Description            string   `json:"description"`
	OccurredAt             string   `json:"occurredAt,omitempty"`
	Body                   string   `json:"body,omitempty"`
	DisableModelInvocation bool     `json:"disableModelInvocation,omitempty"`
	Links                  []string `json:"links"`
}

type leafRef struct{ Label, Key string }

type leaf struct {
	ref                                  leafRef
	title, description, occurredAt, body string
	hubs                                 []string
}

type edge struct{ From, Type, To string }

func (e edge) String() string { return fmt.Sprintf("(%s)-[:%s]->(%s)", e.From, e.Type, e.To) }

type hub struct {
	name        string
	description string
	isScope     bool
	isEntity    bool
	disabled    bool
	edges       []edge
}

// leafLabels maps the first part of a tool name to the label it changes.
var leafLabels = map[string]string{"statement": "Statement", "event": "Event", "reminder": "Reminder"}

func hubLabel(leafLabel string) (hub, relation string) {
	if leafLabel == "Reminder" || leafLabel == "Instruction" {
		return "Scope", "APPLIES_IN"
	}
	return "Entity", "ABOUT"
}

// graphReader runs a read-only query on the server and returns its text.
type graphReader func(ctx context.Context, cypher string) (string, error)

// leaf returns nil when the memory does not exist.
func (q graphReader) leaf(ctx context.Context, ref leafRef) (*leaf, error) {
	hubLabel, relation := hubLabel(ref.Label)
	var rows []struct {
		Title, Description, OccurredAt, Body string
		Hubs                                 []string
	}
	err := q.load(ctx, fmt.Sprintf(`MATCH (n:%s {key: %s})
RETURN coalesce(n.title, '') AS title, coalesce(n.description, '') AS description, coalesce(n.occurredAt, '') AS occurredAt,
       coalesce(n.body, '') AS body, [(n)-[:%s]->(h:%s) | h.name] AS hubs`, ref.Label, cypherString(ref.Key), relation, hubLabel), &rows)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	r := rows[0]
	return &leaf{ref: ref, title: r.Title, description: r.Description, occurredAt: r.OccurredAt, body: r.Body, hubs: r.Hubs}, nil
}

// hub returns nil when neither a scope nor an entity has the name.
func (q graphReader) hub(ctx context.Context, name string) (*hub, error) {
	var rows []struct {
		Labels      []string
		Description string
		Disabled    bool
		Edges       []edge
	}
	err := q.load(ctx, fmt.Sprintf(`MATCH (n:Scope|Entity {name: %s})
RETURN labels(n) AS labels, coalesce(n.description, '') AS description, coalesce(n.disableModelInvocation, false) AS disabled,
       [(n)-[r]-(m:Scope|Entity) | {from: startNode(r).name, type: type(r), to: endNode(r).name}] AS edges`, cypherString(name)), &rows)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	r := rows[0]
	return &hub{name: name, description: r.Description, disabled: r.Disabled, edges: r.Edges,
		isScope: slices.Contains(r.Labels, "Scope"), isEntity: slices.Contains(r.Labels, "Entity")}, nil
}

func (q graphReader) load(ctx context.Context, cypher string, rows any) error {
	text, err := q(ctx, cypher)
	if err != nil {
		return fmt.Errorf("look up the current memory: %w", err)
	}
	// graph_query returns one JSON object per line.
	var lines []json.RawMessage
	for dec := json.NewDecoder(strings.NewReader(text)); ; {
		var line json.RawMessage
		err := dec.Decode(&line)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("parse the current memory: %w", err)
		}
		lines = append(lines, line)
	}
	raw, err := json.Marshal(lines)
	if err != nil {
		return fmt.Errorf("parse the current memory: %w", err)
	}
	if err := json.Unmarshal(raw, rows); err != nil {
		return fmt.Errorf("parse the current memory: %w", err)
	}
	return nil
}

func (l *leaf) snapshot() *Snapshot {
	if l == nil {
		return nil
	}
	_, relation := hubLabel(l.ref.Label)
	links := make([]string, len(l.hubs))
	for i, name := range l.hubs {
		links[i] = fmt.Sprintf("-[:%s]->(%s)", relation, name)
	}
	slices.Sort(links)
	return &Snapshot{Labels: []string{l.ref.Label}, Key: l.ref.Key, Title: l.title, Description: l.description,
		OccurredAt: l.occurredAt, Body: l.body, Links: links}
}

// snapshot leaves out the linked statements, events, and reminders, because
// their own snapshots show those links.
func (h *hub) snapshot() *Snapshot {
	if h == nil {
		return nil
	}
	labels := []string{}
	if h.isEntity {
		labels = append(labels, "Entity")
	}
	if h.isScope {
		labels = append(labels, "Scope")
	}
	links := make([]string, len(h.edges))
	for i, e := range h.edges {
		links[i] = e.String()
	}
	slices.Sort(links)
	return &Snapshot{Labels: labels, Name: h.name, Description: h.description, DisableModelInvocation: h.disabled, Links: links}
}

// cypherString quotes text, because graph_query takes no parameters.
func cypherString(text string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(text) + "'"
}
