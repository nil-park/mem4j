package main

import (
	"context"

	"github.com/nil-park/mem4j/internal/graph"
)

type (
	Entity    = graph.Entity
	Reminder  = graph.Reminder
	Statement = graph.Statement
	Event     = graph.Event
)

func (s *store) reader() graph.Reader {
	return graph.Reader{Driver: s.driver, DB: s.db}
}

func (s *store) recallReminders(ctx context.Context, scopes []string, queryVec []float64, threshold float64, limit int) ([]Reminder, error) {
	return s.reader().RecallReminders(ctx, dedup(scopes), queryVec, threshold, limit)
}

func (s *store) recallStatements(ctx context.Context, entities []string, queryVec []float64, threshold float64, limit int) ([]Statement, error) {
	return s.reader().RecallStatements(ctx, dedup(entities), queryVec, threshold, limit)
}

func (s *store) recallEvents(ctx context.Context, entities []string, queryVec []float64, threshold float64, limit int) ([]Event, error) {
	return s.reader().RecallEvents(ctx, dedup(entities), queryVec, threshold, limit)
}

func (s *store) recallEntities(ctx context.Context, queryVec []float64, threshold float64, limit int) ([]Entity, error) {
	return s.reader().RecallEntities(ctx, queryVec, threshold, limit)
}

func (s *store) listEntities(ctx context.Context) ([]Entity, error) {
	return s.reader().ListEntities(ctx)
}

func (s *store) listStatements(ctx context.Context, entity string) ([]Statement, error) {
	return s.reader().ListStatements(ctx, entity)
}

func (s *store) listEvents(ctx context.Context, entity string) ([]Event, error) {
	return s.reader().ListEvents(ctx, entity)
}
