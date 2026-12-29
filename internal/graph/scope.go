package graph

import (
	"context"
	"fmt"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type Scope struct {
	Name                   string
	Description            string
	DisableModelInvocation bool
}

const listScopesQuery = `
MATCH (s:Scope)
RETURN s.name AS name, coalesce(s.description, '') AS description,
       coalesce(s.disableModelInvocation, false) AS disableModelInvocation
ORDER BY s.name
LIMIT $limit`

func (r Reader) MissingScopes(ctx context.Context, scopes []string) ([]string, error) {
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, `
		UNWIND $scopes AS name
		OPTIONAL MATCH (s:Scope {name: name})
		WITH name, s
		WHERE s IS NULL
		RETURN name`,
		map[string]any{"scopes": Dedup(scopes)},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	missing := make([]string, 0, len(res.Records))
	for _, rec := range res.Records {
		raw, _ := rec.Get("name")
		name, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("scope name has unexpected type %T", raw)
		}
		missing = append(missing, name)
	}
	return missing, nil
}

func (r Reader) ListScopes(ctx context.Context) ([]Scope, error) {
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, listScopesQuery,
		map[string]any{"limit": CandidateLimit},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	if len(res.Records) >= CandidateLimit {
		return nil, fmt.Errorf("scopes reached the limit of %d", CandidateLimit)
	}
	scopes := make([]Scope, 0, len(res.Records))
	for _, rec := range res.Records {
		m := rec.AsMap()
		name, ok := m["name"].(string)
		if !ok {
			return nil, fmt.Errorf("scope name has unexpected type %T", m["name"])
		}
		desc, ok := m["description"].(string)
		if !ok {
			return nil, fmt.Errorf("scope description has unexpected type %T", m["description"])
		}
		disable, ok := m["disableModelInvocation"].(bool)
		if !ok {
			return nil, fmt.Errorf("scope disableModelInvocation has unexpected type %T", m["disableModelInvocation"])
		}
		scopes = append(scopes, Scope{Name: name, Description: desc, DisableModelInvocation: disable})
	}
	return scopes, nil
}

// createScope creates a Scope node, or adds :Scope to a single matching
// Entity that carries no Instruction or Reminder label.
func (s *Store) CreateScope(ctx context.Context, name, description string, disableModelInvocation bool) error {
	if err := s.ensureConstraints(ctx); err != nil {
		return err
	}
	params := map[string]any{
		"name":                   name,
		"description":            description,
		"disableModelInvocation": disableModelInvocation,
	}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		_, exists, err := querySingleRow(ctx, tx, "MATCH (s:Scope {name: $name}) RETURN s.name AS name LIMIT 1", params)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("scope %q already exists", name)
		}
		row, found, err := querySingleRow(ctx, tx, `
			MATCH (e:Entity {name: $name})
			WITH collect(e) AS entities
			WHERE size(entities) = 1
			WITH entities[0] AS e
			WHERE NOT e:Instruction AND NOT e:Reminder
			SET e:Scope, e.description = $description,
			    e.disableModelInvocation = CASE WHEN $disableModelInvocation THEN true END
			RETURN true AS promoted`, params)
		if err != nil {
			return err
		}
		if found && row["promoted"] == true {
			return nil
		}
		return runAndConsume(ctx, tx, `
			CREATE (n:Scope {name: $name, description: $description})
			SET n.disableModelInvocation = CASE WHEN $disableModelInvocation THEN true END`, params)
	})
}

func (s *Store) EditScope(ctx context.Context, name, description string) error {
	params := map[string]any{"name": name, "description": description}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		if err := checkNodeExists(ctx, tx,
			"MATCH (s:Scope {name: $name}) RETURN s.name AS name",
			params, "scope", name); err != nil {
			return err
		}
		return runAndConsume(ctx, tx, "MATCH (s:Scope {name: $name}) SET s.description = $description", params)
	})
}

// SET+REMOVE on a scratch property takes an exclusive write lock on the node
// for the transaction (Neo4j Java Reference, Transaction management -> Isolation levels).
const lockScopeQuery = "MATCH (s:Scope {name: $name}) SET s._lock = true REMOVE s._lock RETURN s.name AS name"

func (s *Store) DeleteScope(ctx context.Context, name string) error {
	params := map[string]any{"name": name}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		if err := checkNodeExists(ctx, tx, lockScopeQuery, params, "scope", name); err != nil {
			return err
		}
		row, _, err := querySingleRow(ctx, tx,
			"MATCH (s:Scope {name: $name})<-[:APPLIES_IN]-(n) WHERE n:Instruction OR n:Reminder RETURN count(n) AS linked",
			params)
		if err != nil {
			return err
		}
		if linked, _ := row["linked"].(int64); linked > 0 {
			return fmt.Errorf("scope %q still has %d linked instruction(s) or reminder(s)", name, linked)
		}
		dual, _, err := querySingleRow(ctx, tx, "MATCH (s:Scope {name: $name}) RETURN s:Entity AS isEntity", params)
		if err != nil {
			return err
		}
		if isEntity, _ := dual["isEntity"].(bool); isEntity {
			return runAndConsume(ctx, tx, `
				MATCH (s:Scope {name: $name})
				REMOVE s:Scope, s.disableModelInvocation`, params)
		}
		return runAndConsume(ctx, tx, "MATCH (s:Scope {name: $name}) DETACH DELETE s", params)
	})
}
