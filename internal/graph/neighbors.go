package graph

import (
	"context"
	"fmt"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

func (r Reader) HubNeighbors(ctx context.Context, label, name string, depth int) (NeighborView, error) {
	checkQ := fmt.Sprintf("MATCH (n:%s {name: $name}) RETURN n.name AS name LIMIT 1", label)
	checkRes, err := neo4j.ExecuteQuery(ctx, r.Driver, checkQ,
		map[string]any{"name": name},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return NeighborView{}, err
	}
	if len(checkRes.Records) == 0 {
		return NeighborView{}, fmt.Errorf("%s %q not found", label, name)
	}
	q := fmt.Sprintf(`
		MATCH (root:%s {name: $name})
		OPTIONAL MATCH p = (root)-[r*1..%d]-(other:%s)
		WHERE all(rel IN r WHERE type(rel) <> 'APPLIES_IN' AND type(rel) <> 'ABOUT')
		  AND all(n IN nodes(p) WHERE n:%s)
		UNWIND coalesce(relationships(p), [null]) AS rel
		WITH DISTINCT rel WHERE rel IS NOT NULL
		RETURN startNode(rel).name AS fromName, type(rel) AS relType, endNode(rel).name AS toName
		ORDER BY fromName, relType, toName LIMIT $limit`, label, depth, label, label)
	res, err := neo4j.ExecuteQuery(ctx, r.Driver, q,
		map[string]any{"name": name, "limit": CandidateLimit},
		neo4j.EagerResultTransformer, neo4j.ExecuteQueryWithDatabase(r.DB), neo4j.ExecuteQueryWithReadersRouting(),
		neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout)))
	if err != nil {
		return NeighborView{}, err
	}
	view := NeighborView{Root: name}
	for _, rec := range res.Records {
		m := rec.AsMap()
		from, _ := m["fromName"].(string)
		relType, _ := m["relType"].(string)
		to, _ := m["toName"].(string)
		if from != "" && relType != "" && to != "" {
			view.Edges = append(view.Edges, HubEdge{From: from, Type: relType, To: to})
		}
	}
	if label == "Entity" {
		stmts, err := r.ListStatements(ctx, name)
		if err != nil {
			return NeighborView{}, err
		}
		events, err := r.ListEvents(ctx, name)
		if err != nil {
			return NeighborView{}, err
		}
		view.Statements = stmts
		view.Events = events
	}
	return view, nil
}
