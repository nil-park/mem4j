package graph

import (
	"context"
	"fmt"
	"slices"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

func (r Reader) GetStatement(ctx context.Context, key string) (Statement, error) {
	rec, err := r.recordByKey(ctx, "statement", key, `
		MATCH (n:Statement {key: $key})
		RETURN n.key AS key, coalesce(n.title, '') AS title, coalesce(n.description, '') AS description,
		       coalesce(n.body, '') AS body, [(n)-[:ABOUT]->(e:Entity) | e.name] AS entities`)
	if err != nil {
		return Statement{}, err
	}
	stmts, err := CollectStatements([]*neo4j.Record{rec}, false)
	if err != nil {
		return Statement{}, err
	}
	return stmts[0], nil
}

func (r Reader) GetEvent(ctx context.Context, key string) (Event, error) {
	rec, err := r.recordByKey(ctx, "event", key, `
		MATCH (n:Event {key: $key})
		RETURN n.key AS key, coalesce(n.title, '') AS title, coalesce(n.description, '') AS description,
		       coalesce(n.occurredAt, '') AS occurredAt, coalesce(n.body, '') AS body,
		       [(n)-[:ABOUT]->(e:Entity) | e.name] AS entities`)
	if err != nil {
		return Event{}, err
	}
	events, err := CollectEvents([]*neo4j.Record{rec}, false)
	if err != nil {
		return Event{}, err
	}
	return events[0], nil
}

func (r Reader) GetReminder(ctx context.Context, key string) (Reminder, error) {
	rec, err := r.recordByKey(ctx, "reminder", key, `
		MATCH (r:Reminder {key: $key})
		RETURN r.key AS key, coalesce(r.title, '') AS title, coalesce(r.description, '') AS description,
		       coalesce(r.body, '') AS body, [(r)-[:APPLIES_IN]->(s:Scope) | s.name] AS scopes`)
	if err != nil {
		return Reminder{}, err
	}
	return toReminder(rec.AsMap(), false)
}

func (r Reader) GetInstruction(ctx context.Context, key string) (Instruction, error) {
	rec, err := r.recordByKey(ctx, "instruction", key, `
		MATCH (i:Instruction {key: $key})
		RETURN i.key AS key, coalesce(i.title, '') AS title, coalesce(i.body, '') AS body,
		       [(i)-[:APPLIES_IN]->(s:Scope) | s.name] AS scopes`)
	if err != nil {
		return Instruction{}, err
	}
	inst, err := toInstruction(rec.AsMap())
	slices.Sort(inst.Scopes)
	return inst, err
}

func (r Reader) recordByKey(ctx context.Context, kind, key, query string) (*neo4j.Record, error) {
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, query, map[string]any{"key": key},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	if len(res.Records) == 0 {
		return nil, fmt.Errorf("%s %q not found", kind, key)
	}
	return res.Records[0], nil
}
