package main

import (
	"fmt"
)

func toEntity(m map[string]any, withScore bool) (Entity, error) {
	name, ok := m["name"].(string)
	if !ok {
		return Entity{}, fmt.Errorf("entity name has unexpected type %T", m["name"])
	}
	desc, ok := m["description"].(string)
	if !ok {
		return Entity{}, fmt.Errorf("entity description has unexpected type %T", m["description"])
	}
	isScope, _ := m["isScope"].(bool)
	var score float64
	if withScore {
		score, ok = m["score"].(float64)
		if !ok {
			return Entity{}, fmt.Errorf("entity score has unexpected type %T", m["score"])
		}
	}
	return Entity{Name: name, Description: desc, IsScope: isScope, Score: score}, nil
}
