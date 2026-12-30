package graph

import (
	"fmt"
	"slices"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type Reminder struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Body        string   `json:"body"`
	Scopes      []string `json:"scopes,omitempty"`
	Score       float64  `json:"score,omitempty"`
}

type Statement struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Body        string   `json:"body"`
	Entities    []string `json:"entities,omitempty"`
	Score       float64  `json:"score,omitempty"`
}

type Event struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	OccurredAt  string   `json:"occurredAt"`
	Body        string   `json:"body"`
	Entities    []string `json:"entities,omitempty"`
	Score       float64  `json:"score,omitempty"`
}

func CollectStatements(records []*neo4j.Record, withScore bool) ([]Statement, error) {
	out := make([]Statement, 0, len(records))
	for _, rec := range records {
		m := rec.AsMap()
		key, ok := m["key"].(string)
		title, okTitle := m["title"].(string)
		desc, okDesc := m["description"].(string)
		body, okBody := m["body"].(string)
		entities, err := Strings(m["entities"])
		if !ok || !okTitle || !okDesc || !okBody || err != nil {
			return nil, fmt.Errorf("statement record has unexpected field types")
		}
		slices.Sort(entities)
		var score float64
		if withScore {
			score, ok = m["score"].(float64)
			if !ok {
				return nil, fmt.Errorf("statement score has unexpected type %T", m["score"])
			}
		}
		out = append(out, Statement{Key: key, Title: title, Description: desc, Body: body, Entities: entities, Score: score})
	}
	return out, nil
}

func CollectEvents(records []*neo4j.Record, withScore bool) ([]Event, error) {
	out := make([]Event, 0, len(records))
	for _, rec := range records {
		m := rec.AsMap()
		key, ok := m["key"].(string)
		title, okTitle := m["title"].(string)
		desc, okDesc := m["description"].(string)
		occ, okOcc := m["occurredAt"].(string)
		body, okBody := m["body"].(string)
		entities, err := Strings(m["entities"])
		if !ok || !okTitle || !okDesc || !okOcc || !okBody || err != nil {
			return nil, fmt.Errorf("event record has unexpected field types")
		}
		slices.Sort(entities)
		var score float64
		if withScore {
			score, ok = m["score"].(float64)
			if !ok {
				return nil, fmt.Errorf("event score has unexpected type %T", m["score"])
			}
		}
		out = append(out, Event{Key: key, Title: title, Description: desc, OccurredAt: occ, Body: body, Entities: entities, Score: score})
	}
	return out, nil
}

func toReminder(m map[string]any, withScore bool) (Reminder, error) {
	key, ok := m["key"].(string)
	if !ok {
		return Reminder{}, fmt.Errorf("reminder key has unexpected type %T", m["key"])
	}
	title, ok := m["title"].(string)
	if !ok {
		return Reminder{}, fmt.Errorf("reminder title has unexpected type %T", m["title"])
	}
	desc, ok := m["description"].(string)
	if !ok {
		return Reminder{}, fmt.Errorf("reminder description has unexpected type %T", m["description"])
	}
	body, ok := m["body"].(string)
	if !ok {
		return Reminder{}, fmt.Errorf("reminder body has unexpected type %T", m["body"])
	}
	var score float64
	if withScore {
		score, ok = m["score"].(float64)
		if !ok {
			return Reminder{}, fmt.Errorf("reminder score has unexpected type %T", m["score"])
		}
	}
	rawScopes, ok := m["scopes"].([]any)
	if !ok {
		return Reminder{}, fmt.Errorf("reminder scopes has unexpected type %T", m["scopes"])
	}
	scopes := make([]string, len(rawScopes))
	for i, raw := range rawScopes {
		s, ok := raw.(string)
		if !ok {
			return Reminder{}, fmt.Errorf("reminder scope has unexpected type %T", raw)
		}
		scopes[i] = s
	}
	slices.Sort(scopes)
	return Reminder{Key: key, Title: title, Description: desc, Body: body, Scopes: scopes, Score: score}, nil
}

func Strings(v any) ([]string, error) {
	items, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("expected a list, got %T", v)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("expected a string, got %T", item)
		}
		out = append(out, s)
	}
	return out, nil
}
