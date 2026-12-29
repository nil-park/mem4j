package graph

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

var constraintQueries = []string{
	"CREATE CONSTRAINT instruction_key IF NOT EXISTS FOR (i:Instruction) REQUIRE i.key IS UNIQUE",
	"CREATE CONSTRAINT reminder_key IF NOT EXISTS FOR (r:Reminder) REQUIRE r.key IS UNIQUE",
	"CREATE CONSTRAINT scope_name IF NOT EXISTS FOR (s:Scope) REQUIRE s.name IS UNIQUE",
	"CREATE CONSTRAINT entity_name IF NOT EXISTS FOR (e:Entity) REQUIRE e.name IS UNIQUE",
	"CREATE CONSTRAINT statement_key IF NOT EXISTS FOR (s:Statement) REQUIRE s.key IS UNIQUE",
	"CREATE CONSTRAINT event_key IF NOT EXISTS FOR (e:Event) REQUIRE e.key IS UNIQUE",
}

// Store adds writes to Reader. Create it with NewStore.
type Store struct {
	Reader
	constraintsMu    sync.Mutex
	constraintsReady bool
}

func NewStore(driver neo4j.DriverWithContext, db string) *Store {
	return &Store{Reader: Reader{Driver: driver, DB: db}}
}

func (s *Store) ensureConstraints(ctx context.Context) error {
	s.constraintsMu.Lock()
	defer s.constraintsMu.Unlock()
	if s.constraintsReady {
		return nil
	}
	for _, q := range constraintQueries {
		if _, err := neo4j.ExecuteQuery(ctx, s.Driver, q, nil, neo4j.EagerResultTransformer,
			neo4j.ExecuteQueryWithDatabase(s.DB),
			neo4j.ExecuteQueryWithTransactionConfig(neo4j.WithTxTimeout(TxTimeout))); err != nil {
			return err
		}
	}
	s.constraintsReady = true
	return nil
}

func (s *Store) withWriteTx(ctx context.Context, fn func(neo4j.ManagedTransaction) error) error {
	session := s.Driver.NewSession(ctx, neo4j.SessionConfig{DatabaseName: s.DB})
	defer session.Close(ctx)
	_, err := session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		return nil, fn(tx)
	}, neo4j.WithTxTimeout(TxTimeout))
	return err
}

func runAndConsume(ctx context.Context, tx neo4j.ManagedTransaction, query string, params map[string]any) error {
	res, err := tx.Run(ctx, query, params)
	if err != nil {
		return err
	}
	_, err = res.Consume(ctx)
	return err
}

func querySingleRow(ctx context.Context, tx neo4j.ManagedTransaction, query string, params map[string]any) (map[string]any, bool, error) {
	res, err := tx.Run(ctx, query, params)
	if err != nil {
		return nil, false, err
	}
	records, err := res.Collect(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(records) == 0 {
		return nil, false, nil
	}
	return records[0].AsMap(), true, nil
}

func checkNodeExists(ctx context.Context, tx neo4j.ManagedTransaction, query string, params map[string]any, kind, id string) error {
	_, found, err := querySingleRow(ctx, tx, query, params)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%s %q not found", kind, id)
	}
	return nil
}

func Dedup(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}
