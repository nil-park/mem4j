package graph

import (
	"context"
	"fmt"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// Query runs Cypher in read mode, which stops accidental writes but is not
// access control.
func (r Reader) Query(ctx context.Context, cypher string) ([]map[string]any, error) {
	session := r.Driver.NewSession(ctx, neo4j.SessionConfig{
		DatabaseName: r.DB,
		AccessMode:   neo4j.AccessModeRead,
	})
	defer session.Close(ctx)

	out, err := session.ExecuteRead(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		res, err := tx.Run(ctx, cypher, nil)
		if err != nil {
			return nil, err
		}
		rows := make([]map[string]any, 0)
		for res.Next(ctx) {
			if len(rows) >= CandidateLimit {
				return nil, fmt.Errorf("query exceeded the limit of %d rows; narrow the query with LIMIT", CandidateLimit)
			}
			rows = append(rows, convertMap(res.Record().AsMap()))
		}
		if err := res.Err(); err != nil {
			return nil, err
		}
		return rows, nil
	}, neo4j.WithTxTimeout(TxTimeout))
	if err != nil {
		return nil, err
	}
	rows, ok := out.([]map[string]any)
	if !ok {
		return nil, fmt.Errorf("query result has unexpected type %T", out)
	}
	return rows, nil
}

func convertMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = convertValue(v)
	}
	return out
}

func convertValue(v any) any {
	switch x := v.(type) {
	case nil, bool, int64, float64, string:
		return x
	case neo4j.Node:
		return map[string]any{"labels": x.Labels, "properties": convertMap(x.Props)}
	case neo4j.Relationship:
		return map[string]any{"type": x.Type, "properties": convertMap(x.Props)}
	case neo4j.Path:
		nodes := make([]any, len(x.Nodes))
		for i, n := range x.Nodes {
			nodes[i] = convertValue(n)
		}
		rels := make([]any, len(x.Relationships))
		for i, r := range x.Relationships {
			rels[i] = convertValue(r)
		}
		return map[string]any{"nodes": nodes, "relationships": rels}
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = convertValue(elem)
		}
		return out
	case map[string]any:
		return convertMap(x)
	case time.Time:
		return x.Format(time.RFC3339Nano)
	case fmt.Stringer:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}
