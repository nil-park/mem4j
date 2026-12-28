package graph

import (
	"context"
	"fmt"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type Entity struct {
	Name        string
	Description string
	IsScope     bool
	Score       float64
}

func (r Reader) ListEntities(ctx context.Context) ([]Entity, error) {
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, `
		MATCH (e:Entity) WHERE e.name IS NOT NULL
		RETURN e.name AS name, coalesce(e.description, '') AS description, e:Scope AS isScope
		ORDER BY e.name LIMIT $limit`,
		map[string]any{"limit": CandidateLimit},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	out := make([]Entity, 0, len(res.Records))
	for _, rec := range res.Records {
		e, err := toEntity(rec.AsMap(), false)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (r Reader) RecallEntities(ctx context.Context, queryVec []float64, threshold float64, limit int) ([]Entity, error) {
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, `
		MATCH (e:Entity) WHERE e.name IS NOT NULL AND e.embedding IS NOT NULL
		WITH e LIMIT $candidateLimit
		WITH e, vector.similarity.cosine(e.embedding, $queryVec) AS score
		WHERE score >= $threshold
		RETURN e.name AS name, coalesce(e.description, '') AS description, e:Scope AS isScope, score
		ORDER BY score DESC, e.name ASC LIMIT $limit`,
		map[string]any{"candidateLimit": CandidateLimit, "queryVec": queryVec, "threshold": threshold, "limit": limit},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	out := make([]Entity, 0, len(res.Records))
	for _, rec := range res.Records {
		e, err := toEntity(rec.AsMap(), true)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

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
