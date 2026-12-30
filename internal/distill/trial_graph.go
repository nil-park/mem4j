package distill

import (
	"context"
	"fmt"
	"slices"
)

type trialHub struct {
	hub
	serverName string // empty for a hub that only exists here
	leaves     []leafRef
}

func (h *trialHub) snapshot() *Snapshot {
	if h == nil {
		return nil
	}
	return h.hub.snapshot()
}

// trialGraph applies changes to copies of the server's memories. Each memory
// is loaded when a change first needs it.
type trialGraph struct {
	server graphReader
	// A nil value means that the memory does not exist or was deleted here.
	leaves  map[leafRef]*leaf
	hubs    map[string]*trialHub
	renamed map[string]string // server names of renamed entities
	created int
}

func newTrialGraph(server graphReader) *trialGraph {
	return &trialGraph{server: server, leaves: map[leafRef]*leaf{}, hubs: map[string]*trialHub{}, renamed: map[string]string{}}
}

func (g *trialGraph) leaf(ctx context.Context, ref leafRef) (*leaf, error) {
	if l, ok := g.leaves[ref]; ok {
		return l, nil
	}
	l, err := g.server.leaf(ctx, ref)
	if err != nil {
		return nil, err
	}
	if l != nil {
		for i, name := range l.hubs {
			l.hubs[i] = g.currentName(name)
		}
	}
	g.leaves[ref] = l
	return l, nil
}

func (g *trialGraph) hub(ctx context.Context, name string) (*trialHub, error) {
	if h, ok := g.hubs[name]; ok {
		return h, nil
	}
	saved, err := g.server.hub(ctx, name)
	if err != nil {
		return nil, err
	}
	if saved == nil {
		g.hubs[name] = nil
		return nil, nil
	}
	h := &trialHub{hub: *saved, serverName: name}
	for i, e := range h.edges {
		h.edges[i] = edge{g.currentName(e.From), e.Type, g.currentName(e.To)}
	}
	// A node can be both an instruction and a statement, so the label has to
	// match the relation.
	var rows []struct{ Leaves []leafRef }
	err = g.server.load(ctx, fmt.Sprintf(`MATCH (n:Scope|Entity {name: %s})
RETURN [(n)<-[:ABOUT]-(l) | {label: CASE WHEN l:Event THEN 'Event' ELSE 'Statement' END, key: l.key}] +
       [(n)<-[:APPLIES_IN]-(l) | {label: CASE WHEN l:Reminder THEN 'Reminder' ELSE 'Instruction' END, key: l.key}] AS leaves`, cypherString(name)), &rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		for _, ref := range row.Leaves {
			if l, ok := g.leaves[ref]; !ok || l != nil { // Skip leaves deleted here.
				h.leaves = append(h.leaves, ref)
			}
		}
	}
	g.hubs[name] = h
	return h, nil
}

func (g *trialGraph) currentName(serverName string) string {
	if name, ok := g.renamed[serverName]; ok {
		return name
	}
	return serverName
}

func (g *trialGraph) rename(h *trialHub, newName string) {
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

func (h *trialHub) countLeaves(relation string) int {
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
