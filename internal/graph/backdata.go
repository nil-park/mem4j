package graph

import (
	"context"
	"fmt"
	"sync"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

func (r Reader) ListStatements(ctx context.Context, entity string) ([]Statement, error) {
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, `
		MATCH (n:Statement)-[:ABOUT]->(:Entity {name: $entity})
		WHERE n.key IS NOT NULL
		WITH DISTINCT n LIMIT $limit
		RETURN n.key AS key, coalesce(n.title, '') AS title, coalesce(n.description, '') AS description,
		       coalesce(n.body, '') AS body,
		       [(n)-[:ABOUT]->(e:Entity) | e.name] AS entities
		ORDER BY n.key`,
		map[string]any{"entity": entity, "limit": CandidateLimit},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	return CollectStatements(res.Records, false)
}

func (r Reader) ListEvents(ctx context.Context, entity string) ([]Event, error) {
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, `
		MATCH (n:Event)-[:ABOUT]->(:Entity {name: $entity})
		WHERE n.key IS NOT NULL
		WITH DISTINCT n LIMIT $limit
		RETURN n.key AS key, coalesce(n.title, '') AS title, coalesce(n.description, '') AS description,
		       coalesce(n.occurredAt, '') AS occurredAt, coalesce(n.body, '') AS body,
		       [(n)-[:ABOUT]->(e:Entity) | e.name] AS entities
		ORDER BY n.occurredAt DESC, n.key ASC`,
		map[string]any{"entity": entity, "limit": CandidateLimit},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return nil, err
	}
	return CollectEvents(res.Records, false)
}

func (r Reader) ScoreByKeys(ctx context.Context, stmtKeys, eventKeys []string, queryVecs [][]float64) (map[string]float64, error) {
	if len(queryVecs) == 0 || (len(stmtKeys) == 0 && len(eventKeys) == 0) {
		return nil, nil
	}
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		scores   = make(map[string]float64, len(stmtKeys)+len(eventKeys))
		firstErr error
	)
	run := func(label, prefix string, keys []string) {
		defer wg.Done()
		q := fmt.Sprintf(`
			MATCH (n:%s) WHERE n.key IN $keys
			RETURN n.key AS key,
			       CASE WHEN n.embedding IS NULL THEN -2.0
			            ELSE reduce(best = -2.0, x IN [v IN $queryVecs | vector.similarity.cosine(n.embedding, v)] |
			                 CASE WHEN x > best THEN x ELSE best END)
			       END AS score`, label)
		res, err := neo4j.ExecuteQuery(ctx, r.Driver, q,
			map[string]any{"keys": keys, "queryVecs": queryVecs},
			neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
			neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return
		}
		for _, rec := range res.Records {
			k, _ := rec.Get("key")
			sc, _ := rec.Get("score")
			if keyStr, ok := k.(string); ok {
				if scoreVal, ok := sc.(float64); ok {
					scores[prefix+keyStr] = scoreVal
				}
			}
		}
	}
	if len(stmtKeys) > 0 {
		wg.Add(1)
		go run("Statement", "statement:", stmtKeys)
	}
	if len(eventKeys) > 0 {
		wg.Add(1)
		go run("Event", "event:", eventKeys)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return scores, nil
}
