package graph

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

const (
	lockEntityQuery = "MATCH (e:Entity {name: $name}) SET e._lock = true REMOVE e._lock RETURN e.name AS name, e:Scope AS isScope"
)

var relTypePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

type HubEdge struct {
	From string
	Type string
	To   string
}

type NeighborView struct {
	Root       string
	Edges      []HubEdge
	Statements []Statement
	Events     []Event
}

func ValidateRelType(relType string) error {
	if !relTypePattern.MatchString(relType) {
		return fmt.Errorf("invalid relationship type %q (expected UPPER_SNAKE_CASE)", relType)
	}
	if relType == "APPLIES_IN" || relType == "ABOUT" {
		return fmt.Errorf("relationship type %q is reserved for leaf links", relType)
	}
	return nil
}

func (s *Store) CreateEntity(ctx context.Context, name, description string, embedding []float64) error {
	if err := s.ensureConstraints(ctx); err != nil {
		return err
	}
	params := map[string]any{"name": name, "description": description, "embedding": embedding}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		_, exists, err := querySingleRow(ctx, tx, "MATCH (e:Entity {name: $name}) RETURN e.name AS name LIMIT 1", params)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("entity %q already exists", name)
		}
		row, found, err := querySingleRow(ctx, tx, `
			MATCH (sc:Scope {name: $name})
			WITH collect(sc) AS scopes
			WHERE size(scopes) = 1
			WITH scopes[0] AS sc
			WHERE NOT sc:Instruction AND NOT sc:Reminder
			SET sc:Entity, sc.description = $description, sc.embedding = $embedding
			RETURN true AS promoted`, params)
		if err != nil {
			return err
		}
		if found && row["promoted"] == true {
			return nil
		}
		return runAndConsume(ctx, tx,
			"CREATE (:Entity {name: $name, description: $description, embedding: $embedding})", params)
	})
}

func (s *Store) EditEntity(ctx context.Context, name string, newName, description *string, embedding []float64) error {
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		row, found, err := querySingleRow(ctx, tx, lockEntityQuery, map[string]any{"name": name})
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("entity %q not found", name)
		}
		params := map[string]any{"name": name}
		setClauses := make([]string, 0, 3)
		if newName != nil {
			if isScope, _ := row["isScope"].(bool); isScope {
				return fmt.Errorf("cannot rename entity %q because it also has the Scope label", name)
			}
			dupRow, _, err := querySingleRow(ctx, tx, `
				OPTIONAL MATCH (e:Entity {name: $newName})
				OPTIONAL MATCH (sc:Scope {name: $newName})
				RETURN (e IS NOT NULL OR sc IS NOT NULL) AS exists`,
				map[string]any{"newName": *newName})
			if err != nil {
				return err
			}
			if exists, _ := dupRow["exists"].(bool); exists {
				return fmt.Errorf("entity or scope %q already exists", *newName)
			}
			params["newName"] = *newName
			setClauses = append(setClauses, "e.name = $newName")
		}
		if description != nil {
			params["description"] = *description
			params["embedding"] = embedding
			setClauses = append(setClauses, "e.description = $description", "e.embedding = $embedding")
		}
		return runAndConsume(ctx, tx,
			"MATCH (e:Entity {name: $name}) SET "+strings.Join(setClauses, ", "), params)
	})
}

func (s *Store) DeleteEntity(ctx context.Context, name string) error {
	params := map[string]any{"name": name}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		locked, found, err := querySingleRow(ctx, tx, lockEntityQuery, params)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("entity %q not found", name)
		}
		row, _, err := querySingleRow(ctx, tx,
			"MATCH (e:Entity {name: $name})<-[:ABOUT]-(n) WHERE n:Statement OR n:Event RETURN count(n) AS linked",
			params)
		if err != nil {
			return err
		}
		if linked, _ := row["linked"].(int64); linked > 0 {
			return fmt.Errorf("entity %q still has %d linked statement(s) or event(s)", name, linked)
		}
		if isScope, _ := locked["isScope"].(bool); isScope {
			return runAndConsume(ctx, tx, "MATCH (e:Entity {name: $name}) REMOVE e:Entity, e.embedding", params)
		}
		return runAndConsume(ctx, tx, "MATCH (e:Entity {name: $name}) DETACH DELETE e", params)
	})
}

func (s *Store) LinkHubs(ctx context.Context, label, from, to, relType string, link bool) error {
	if err := ValidateRelType(relType); err != nil {
		return err
	}
	if from == to {
		return fmt.Errorf("cannot link %s %q to itself", label, from)
	}
	existsQ := fmt.Sprintf("MATCH (n:%s {name: $name}) RETURN n.name AS name", label)
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		if err := checkNodeExists(ctx, tx, existsQ, map[string]any{"name": from}, label, from); err != nil {
			return err
		}
		if err := checkNodeExists(ctx, tx, existsQ, map[string]any{"name": to}, label, to); err != nil {
			return err
		}
		params := map[string]any{"from": from, "to": to}
		if link {
			q := fmt.Sprintf("MATCH (a:%s {name: $from}), (b:%s {name: $to}) MERGE (a)-[:%s]->(b)", label, label, relType)
			return runAndConsume(ctx, tx, q, params)
		}
		checkQ := fmt.Sprintf("MATCH (a:%s {name: $from})-[r:%s]->(b:%s {name: $to}) RETURN count(r) AS cnt", label, relType, label)
		row, _, err := querySingleRow(ctx, tx, checkQ, params)
		if err != nil {
			return err
		}
		if cnt, _ := row["cnt"].(int64); cnt == 0 {
			return fmt.Errorf("%s link (%q)-[:%s]->(%q) not found", label, from, relType, to)
		}
		delQ := fmt.Sprintf("MATCH (a:%s {name: $from})-[r:%s]->(b:%s {name: $to}) DELETE r", label, relType, label)
		return runAndConsume(ctx, tx, delQ, params)
	})
}
