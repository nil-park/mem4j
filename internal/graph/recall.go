// Package graph reads and writes memories in the shared Neo4j graph.
package graph

import (
	"context"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

const (
	// CandidateLimit bounds reads; hitting it means the graph outgrew mem4j.
	CandidateLimit = 1000
	TxTimeout      = 20 * time.Second

	DefaultThreshold = 0.75
	DefaultLimit     = 5
	MaxNeighborDepth = 3
)

type Reader struct {
	Driver neo4j.DriverWithContext
	DB     string
}

const recallRemindersQuery = `
MATCH (r:Reminder)-[:APPLIES_IN]->(s:Scope)
WHERE s.name IN $scopes AND r.key IS NOT NULL AND r.embedding IS NOT NULL
WITH DISTINCT r LIMIT $candidateLimit
WITH r, [(r)-[:APPLIES_IN]->(t:Scope) | t.name] AS scopes
WHERE size(scopes) > 0 AND all(x IN scopes WHERE x IN $scopes)
WITH r, scopes, vector.similarity.cosine(r.embedding, $queryVec) AS score
WHERE score >= $threshold
RETURN r.key AS key, coalesce(r.title, '') AS title,
       coalesce(r.description, '') AS description,
       coalesce(r.body, '') AS body, scopes, score
ORDER BY score DESC, r.key ASC
LIMIT $limit`

func (r Reader) RecallReminders(ctx context.Context, scopes []string, queryVec []float64, threshold float64, limit int) ([]Reminder, error) {
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, recallRemindersQuery,
		map[string]any{
			"scopes":         scopes,
			"candidateLimit": CandidateLimit,
			"queryVec":       queryVec,
			"threshold":      threshold,
			"limit":          limit,
		},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	out := make([]Reminder, 0, len(res.Records))
	for _, rec := range res.Records {
		reminder, err := toReminder(rec.AsMap(), true)
		if err != nil {
			return nil, err
		}
		out = append(out, reminder)
	}
	return out, nil
}

func (r Reader) RecallStatements(ctx context.Context, entities []string, queryVec []float64, threshold float64, limit int) ([]Statement, error) {
	q := `MATCH (n:Statement) WHERE n.key IS NOT NULL AND n.embedding IS NOT NULL
		WITH n LIMIT $candidateLimit`
	if len(entities) > 0 {
		q = `MATCH (n:Statement)-[:ABOUT]->(e:Entity)
			WHERE e.name IN $entities AND n.key IS NOT NULL AND n.embedding IS NOT NULL
			WITH DISTINCT n LIMIT $candidateLimit`
	}
	q += `
		WITH n, vector.similarity.cosine(n.embedding, $queryVec) AS score
		WHERE score >= $threshold
		RETURN n.key AS key, coalesce(n.title, '') AS title, coalesce(n.description, '') AS description,
		       coalesce(n.body, '') AS body,
		       [(n)-[:ABOUT]->(t:Entity) | t.name] AS entities, score
		ORDER BY score DESC, n.key ASC LIMIT $limit`
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, q,
		map[string]any{
			"entities":       entities,
			"candidateLimit": CandidateLimit,
			"queryVec":       queryVec,
			"threshold":      threshold,
			"limit":          limit,
		},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	return CollectStatements(res.Records, true)
}

func (r Reader) RecallEvents(ctx context.Context, entities []string, queryVec []float64, threshold float64, limit int) ([]Event, error) {
	q := `MATCH (n:Event) WHERE n.key IS NOT NULL AND n.embedding IS NOT NULL
		WITH n LIMIT $candidateLimit`
	if len(entities) > 0 {
		q = `MATCH (n:Event)-[:ABOUT]->(e:Entity)
			WHERE e.name IN $entities AND n.key IS NOT NULL AND n.embedding IS NOT NULL
			WITH DISTINCT n LIMIT $candidateLimit`
	}
	q += `
		WITH n, vector.similarity.cosine(n.embedding, $queryVec) AS score
		WHERE score >= $threshold
		RETURN n.key AS key, coalesce(n.title, '') AS title, coalesce(n.description, '') AS description,
		       coalesce(n.occurredAt, '') AS occurredAt, coalesce(n.body, '') AS body,
		       [(n)-[:ABOUT]->(t:Entity) | t.name] AS entities, score
		ORDER BY score DESC, n.occurredAt DESC, n.key ASC LIMIT $limit`
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, q,
		map[string]any{
			"entities":       entities,
			"candidateLimit": CandidateLimit,
			"queryVec":       queryVec,
			"threshold":      threshold,
			"limit":          limit,
		},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	return CollectEvents(res.Records, true)
}
