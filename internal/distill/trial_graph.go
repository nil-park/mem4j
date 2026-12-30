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
	name, serverName string // serverName is empty for a hub that only exists here.
	description      string
	isScope          bool
	isEntity         bool
	disabled         bool
	edges            []edge
	leaves           []leafRef
}

// trialGraph applies changes to copies of the server's memories. Each memory
// is loaded when a change first needs it.
type trialGraph struct {
	query func(ctx context.Context, cypher string) (string, error)
	// A nil value means that the memory does not exist or was deleted here.
	leaves  map[leafRef]*leaf
	hubs    map[string]*hub
	renamed map[string]string // server names of renamed entities
	created int
}

func newTrialGraph(query func(ctx context.Context, cypher string) (string, error)) *trialGraph {
	return &trialGraph{query: query, leaves: map[leafRef]*leaf{}, hubs: map[string]*hub{}, renamed: map[string]string{}}
}

func hubLabel(leafLabel string) (hub, relation string) {
	if leafLabel == "Reminder" || leafLabel == "Instruction" {
		return "Scope", "APPLIES_IN"
	}
	return "Entity", "ABOUT"
}

func (g *trialGraph) leaf(ctx context.Context, ref leafRef) (*leaf, error) {
	if l, ok := g.leaves[ref]; ok {
		return l, nil
	}
	hubLabel, relation := hubLabel(ref.Label)
	var rows []struct {
		Title, Description, OccurredAt, Body string
		Hubs                                 []string
	}
	err := g.load(ctx, fmt.Sprintf(`MATCH (n:%s {key: %s})
RETURN coalesce(n.title, '') AS title, coalesce(n.description, '') AS description, coalesce(n.occurredAt, '') AS occurredAt,
       coalesce(n.body, '') AS body, [(n)-[:%s]->(h:%s) | h.name] AS hubs`, ref.Label, cypherString(ref.Key), relation, hubLabel), &rows)
	if err != nil {
		return nil, err
	}
	var l *leaf
	if len(rows) > 0 {
		r := rows[0]
		l = &leaf{ref: ref, title: r.Title, description: r.Description, occurredAt: r.OccurredAt, body: r.Body}
		for _, name := range r.Hubs {
			l.hubs = append(l.hubs, g.currentName(name))
		}
	}
	g.leaves[ref] = l
	return l, nil
}

func (g *trialGraph) hub(ctx context.Context, name string) (*hub, error) {
	if h, ok := g.hubs[name]; ok {
		return h, nil
	}
	var rows []struct {
		Labels      []string
		Description string
		Disabled    bool
		Edges       []edge
		Leaves      []leafRef
	}
	// A node can be both an instruction and a statement, so the label has to
	// match the relation.
	err := g.load(ctx, fmt.Sprintf(`MATCH (n:Scope|Entity {name: %s})
RETURN labels(n) AS labels, coalesce(n.description, '') AS description, coalesce(n.disableModelInvocation, false) AS disabled,
       [(n)-[r]-(m:Scope|Entity) | {from: startNode(r).name, type: type(r), to: endNode(r).name}] AS edges,
       [(n)<-[:ABOUT]-(l) | {label: CASE WHEN l:Event THEN 'Event' ELSE 'Statement' END, key: l.key}] +
       [(n)<-[:APPLIES_IN]-(l) | {label: CASE WHEN l:Reminder THEN 'Reminder' ELSE 'Instruction' END, key: l.key}] AS leaves`, cypherString(name)), &rows)
	if err != nil {
		return nil, err
	}
	var h *hub
	if len(rows) > 0 {
		r := rows[0]
		h = &hub{name: name, serverName: name, description: r.Description, disabled: r.Disabled,
			isScope: slices.Contains(r.Labels, "Scope"), isEntity: slices.Contains(r.Labels, "Entity")}
		for _, e := range r.Edges {
			h.edges = append(h.edges, edge{g.currentName(e.From), e.Type, g.currentName(e.To)})
		}
		for _, ref := range r.Leaves {
			if l, ok := g.leaves[ref]; !ok || l != nil { // Skip leaves deleted here.
				h.leaves = append(h.leaves, ref)
			}
		}
	}
	g.hubs[name] = h
	return h, nil
}

func (g *trialGraph) load(ctx context.Context, cypher string, rows any) error {
	text, err := g.query(ctx, cypher)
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

func (g *trialGraph) currentName(serverName string) string {
	if name, ok := g.renamed[serverName]; ok {
		return name
	}
	return serverName
}

func (g *trialGraph) rename(h *hub, newName string) {
	oldName := h.name
	if h.serverName != "" {
		g.renamed[h.serverName] = newName
	}
	for _, l := range g.leaves {
		if l != nil {
			replaceName(l.hubs, oldName, newName)
		}
	}
	for _, other := range g.hubs {
		if other == nil {
			continue
		}
		for i := range other.edges {
			if other.edges[i].From == oldName {
				other.edges[i].From = newName
			}
			if other.edges[i].To == oldName {
				other.edges[i].To = newName
			}
		}
	}
	h.name = newName
	g.hubs[oldName], g.hubs[newName] = nil, h
}

func replaceName(names []string, oldName, newName string) {
	for i := range names {
		if names[i] == oldName {
			names[i] = newName
		}
	}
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

func (h *hub) countLeaves(relation string) int {
	count := 0
	for _, ref := range h.leaves {
		if _, r := hubLabel(ref.Label); r == relation {
			count++
		}
	}
	return count
}

func removeValue[T comparable](values []T, value T) []T {
	return slices.DeleteFunc(values, func(v T) bool { return v == value })
}

// cypherString quotes text, because graph_query takes no parameters.
func cypherString(text string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(text) + "'"
}
