package graph

import (
	"context"
	"fmt"
	"slices"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

const instructionExistsQuery = "MATCH (i:Instruction {key: $key}) RETURN i.key AS key"
const scopeExistsQuery = "MATCH (s:Scope {name: $scope}) RETURN s.name AS name"
const lockInstructionQuery = "MATCH (i:Instruction {key: $key}) SET i._lock = true REMOVE i._lock RETURN i.key AS key"

const candidateQuery = `
MATCH (s:Scope)<-[:APPLIES_IN]-(i:Instruction)
WHERE s.name IN $scopes AND i.key IS NOT NULL
WITH DISTINCT i LIMIT $limit
RETURN i.key AS key, coalesce(i.title, '') AS title, coalesce(i.body, '') AS body,
       [(i)-[:APPLIES_IN]->(t:Scope) | t.name] AS scopes`

func (r Reader) InstructionCandidates(ctx context.Context, scopes []string) ([]Instruction, error) {
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, candidateQuery,
		map[string]any{"scopes": scopes, "limit": CandidateLimit},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	if len(res.Records) >= CandidateLimit {
		return nil, fmt.Errorf("candidate instructions reached the limit of %d", CandidateLimit)
	}
	insts := make([]Instruction, 0, len(res.Records))
	for _, rec := range res.Records {
		inst, err := toInstruction(rec.AsMap())
		if err != nil {
			return nil, err
		}
		insts = append(insts, inst)
	}
	return insts, nil
}

// toInstruction rejects a record whose fields have unexpected types, since
// other agents also write to the shared graph.
func toInstruction(m map[string]any) (Instruction, error) {
	key, ok := m["key"].(string)
	if !ok {
		return Instruction{}, fmt.Errorf("instruction key has type %T", m["key"])
	}
	title, okTitle := m["title"].(string)
	body, okBody := m["body"].(string)
	scopes, errScopes := Strings(m["scopes"])
	if !okTitle || !okBody || errScopes != nil {
		return Instruction{}, fmt.Errorf("instruction %s has a field of an unexpected type", key)
	}
	return Instruction{Key: key, Title: title, Body: body, Scopes: scopes}, nil
}

func (s *Store) CreateInstruction(ctx context.Context, key, title, body string, scopes []string) error {
	if err := s.ensureConstraints(ctx); err != nil {
		return err
	}
	uniqueScopes := Dedup(scopes)
	slices.Sort(uniqueScopes)
	params := map[string]any{"key": key, "title": title, "body": body, "scopes": uniqueScopes}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		_, exists, err := querySingleRow(ctx, tx, "MATCH (i:Instruction {key: $key}) RETURN i.key AS key LIMIT 1", params)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("instruction %q already exists", key)
		}
		for _, name := range uniqueScopes {
			if err := checkNodeExists(ctx, tx, lockScopeQuery, map[string]any{"name": name}, "scope", name); err != nil {
				return err
			}
		}
		return runAndConsume(ctx, tx, `
			CREATE (i:Instruction {key: $key, title: $title, body: $body})
			WITH i
			UNWIND $scopes AS name
			MATCH (s:Scope {name: name})
			CREATE (i)-[:APPLIES_IN]->(s)`, params)
	})
}

func (s *Store) EditInstruction(ctx context.Context, key string, title, body *string) error {
	params := map[string]any{"key": key, "title": nil, "body": nil}
	if title != nil {
		params["title"] = *title
	}
	if body != nil {
		params["body"] = *body
	}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		if err := checkNodeExists(ctx, tx, instructionExistsQuery, params, "instruction", key); err != nil {
			return err
		}
		return runAndConsume(ctx, tx, `
			MATCH (i:Instruction {key: $key})
			SET i.title = coalesce($title, i.title),
			    i.body = coalesce($body, i.body)`, params)
	})
}

func (s *Store) LinkInstruction(ctx context.Context, key, scope string) error {
	params := map[string]any{"key": key, "name": scope}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		if err := checkNodeExists(ctx, tx, lockScopeQuery, params, "scope", scope); err != nil {
			return err
		}
		if err := checkNodeExists(ctx, tx, instructionExistsQuery, params, "instruction", key); err != nil {
			return err
		}
		return runAndConsume(ctx, tx, `
			MATCH (i:Instruction {key: $key}), (s:Scope {name: $name})
			MERGE (i)-[:APPLIES_IN]->(s)`, params)
	})
}

func (s *Store) UnlinkInstruction(ctx context.Context, key, scope string) error {
	params := map[string]any{"key": key, "scope": scope}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		if err := checkNodeExists(ctx, tx, lockInstructionQuery, params, "instruction", key); err != nil {
			return err
		}
		if err := checkNodeExists(ctx, tx, scopeExistsQuery, params, "scope", scope); err != nil {
			return err
		}
		row, _, err := querySingleRow(ctx, tx, `
			MATCH (i:Instruction {key: $key})
			RETURN EXISTS { (i)-[:APPLIES_IN]->(:Scope {name: $scope}) } AS linked,
			       COUNT { (i)-[:APPLIES_IN]->(:Scope) } AS scopeCount`, params)
		if err != nil {
			return err
		}
		linked, _ := row["linked"].(bool)
		if !linked {
			return fmt.Errorf("instruction %q is not linked to scope %q", key, scope)
		}
		scopeCount, _ := row["scopeCount"].(int64)
		if scopeCount <= 1 {
			return fmt.Errorf("cannot unlink the last scope %q from instruction %q", scope, key)
		}
		return runAndConsume(ctx, tx, `
			MATCH (i:Instruction {key: $key})-[r:APPLIES_IN]->(:Scope {name: $scope})
			DELETE r`, params)
	})
}

func (s *Store) DeleteInstruction(ctx context.Context, key string) error {
	params := map[string]any{"key": key}
	return s.withWriteTx(ctx, func(tx neo4j.ManagedTransaction) error {
		if err := checkNodeExists(ctx, tx, instructionExistsQuery, params, "instruction", key); err != nil {
			return err
		}
		return runAndConsume(ctx, tx, "MATCH (i:Instruction {key: $key}) DETACH DELETE i", params)
	})
}
