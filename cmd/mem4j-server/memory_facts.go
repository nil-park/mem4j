package main

import (
	"context"
	"fmt"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/memtext"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/vertex"
)

func (m *memoryTools) registerFactTools(s *mcp.Server) {
	addTool(s, readsMemory, "statement_list", "List the statements of an entity.", m.listStatements)
	addTool(s, readsMemory, "statement_get", "Get a statement by key.", m.getStatement)
	addTool(s, readsMemory, "statement_recall", "Search statements by meaning.", m.recallStatements)
	addTool(s, addsMemory, "statement_create", "Create a statement: a fact that is true now.", m.createStatement)
	addTool(s, overwritesMemory, "statement_edit", "Replace the title, description, or body of a statement.", m.editStatement)
	addTool(s, addsMemory, "statement_link", "Link a statement to another entity.", m.linkFact("Statement", true))
	addTool(s, overwritesMemory, "statement_unlink", "Unlink a statement from an entity.", m.linkFact("Statement", false))
	addTool(s, overwritesMemory, "statement_delete", "Delete a statement.", m.deleteFact("statement", "Statement"))

	addTool(s, readsMemory, "event_list", "List the events of an entity, newest first.", m.listEvents)
	addTool(s, readsMemory, "event_get", "Get an event by key.", m.getEvent)
	addTool(s, readsMemory, "event_recall", "Search events by meaning.", m.recallEvents)
	addTool(s, addsMemory, "event_create", "Create an event: something that happened at a point in time.", m.createEvent)
	addTool(s, overwritesMemory, "event_edit", "Replace the title, description, body, or time of an event.", m.editEvent)
	addTool(s, addsMemory, "event_link", "Link an event to another entity.", m.linkFact("Event", true))
	addTool(s, overwritesMemory, "event_unlink", "Unlink an event from an entity.", m.linkFact("Event", false))
	addTool(s, overwritesMemory, "event_delete", "Delete an event.", m.deleteFact("event", "Event"))
}

func (m *memoryTools) listStatements(ctx context.Context, in remote.EntityInput) (toolOutput, error) {
	var c inputCheck
	entity := c.text("entity", in.Entity)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	stmts, err := m.store.ListStatements(ctx, entity)
	if err != nil {
		return toolOutput{}, err
	}
	return written(func(w io.Writer) { memtext.WriteStatements(w, stmts, memtext.Extras{Description: true}) }), nil
}

func (m *memoryTools) listEvents(ctx context.Context, in remote.EntityInput) (toolOutput, error) {
	var c inputCheck
	entity := c.text("entity", in.Entity)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	events, err := m.store.ListEvents(ctx, entity)
	if err != nil {
		return toolOutput{}, err
	}
	return written(func(w io.Writer) { memtext.WriteEvents(w, events, memtext.Extras{Description: true}) }), nil
}

func (m *memoryTools) getStatement(ctx context.Context, in remote.GetInput) (toolOutput, error) {
	return getByKey(ctx, m.store, in, (*graph.Store).GetStatement, func(w io.Writer, s graph.Statement) {
		memtext.WriteStatements(w, []graph.Statement{s}, memtext.Extras{Description: true})
	}, func(s graph.Statement) string { return s.Body })
}

func (m *memoryTools) getEvent(ctx context.Context, in remote.GetInput) (toolOutput, error) {
	return getByKey(ctx, m.store, in, (*graph.Store).GetEvent, func(w io.Writer, e graph.Event) {
		memtext.WriteEvents(w, []graph.Event{e}, memtext.Extras{Description: true})
	}, func(e graph.Event) string { return e.Body })
}

func (m *memoryTools) recallStatements(ctx context.Context, in remote.FactRecallInput) (toolOutput, error) {
	var c inputCheck
	p, entities := c.recall(in.RecallOptions), c.optionalTexts("entities", in.Entities)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedText(ctx, p.query, vertex.TaskTypeQuery)
	if err != nil {
		return toolOutput{}, err
	}
	stmts, err := m.store.RecallStatements(ctx, entities, vec, p.threshold, p.limit)
	if err != nil {
		return toolOutput{}, err
	}
	if len(stmts) == 0 {
		return notice(func(w io.Writer) { fmt.Fprintln(w, "mem4j: no statements match the query") }), nil
	}
	return written(func(w io.Writer) { memtext.WriteStatements(w, stmts, memtext.Extras{Description: true, Score: true}) }), nil
}

func (m *memoryTools) recallEvents(ctx context.Context, in remote.FactRecallInput) (toolOutput, error) {
	var c inputCheck
	p, entities := c.recall(in.RecallOptions), c.optionalTexts("entities", in.Entities)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedText(ctx, p.query, vertex.TaskTypeQuery)
	if err != nil {
		return toolOutput{}, err
	}
	events, err := m.store.RecallEvents(ctx, entities, vec, p.threshold, p.limit)
	if err != nil {
		return toolOutput{}, err
	}
	if len(events) == 0 {
		return notice(func(w io.Writer) { fmt.Fprintln(w, "mem4j: no events match the query") }), nil
	}
	return written(func(w io.Writer) { memtext.WriteEvents(w, events, memtext.Extras{Description: true, Score: true}) }), nil
}

func (m *memoryTools) createStatement(ctx context.Context, in remote.StatementCreateInput) (toolOutput, error) {
	return m.createFact(ctx, "statement", "Statement", in, nil)
}

func (m *memoryTools) createEvent(ctx context.Context, in remote.EventCreateInput) (toolOutput, error) {
	return m.createFact(ctx, "event", "Event", in.StatementCreateInput, &in.OccurredAt)
}

// createFact takes occurredAt only for an event.
func (m *memoryTools) createFact(ctx context.Context, kind, label string, in remote.StatementCreateInput, occurredAt *string) (toolOutput, error) {
	var c inputCheck
	key, title, body := c.newKey(in.Key), c.text("title", in.Title), c.text("body", in.Body)
	entities := c.texts("entities", in.Entities)
	description := body
	if d := c.optionalText("description", in.Description); d != nil {
		description = *d
	}
	at := ""
	if occurredAt != nil {
		at = c.occurredAt(*occurredAt)
	}
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedText(ctx, description, vertex.TaskTypeDocument)
	if err != nil {
		return toolOutput{}, err
	}
	key, err = m.store.CreateFact(ctx, label, key, title, description, at, body, vec, entities)
	if err != nil {
		return toolOutput{}, err
	}
	return textOutput("created %s %q\n", kind, key)
}

func (m *memoryTools) editStatement(ctx context.Context, in remote.StatementEditInput) (toolOutput, error) {
	return m.editFact(ctx, "statement", "Statement", in, nil, "title, description, or body")
}

func (m *memoryTools) editEvent(ctx context.Context, in remote.EventEditInput) (toolOutput, error) {
	return m.editFact(ctx, "event", "Event", in.StatementEditInput, in.OccurredAt, "title, description, body, or occurredAt")
}

func (m *memoryTools) editFact(ctx context.Context, kind, label string, in remote.StatementEditInput, occurredAt *string, editable string) (toolOutput, error) {
	var c inputCheck
	key, title := c.text("key", in.Key), c.optionalText("title", in.Title)
	description, body := c.optionalText("description", in.Description), c.optionalText("body", in.Body)
	var at *string
	if occurredAt != nil {
		v := c.occurredAt(*occurredAt)
		at = &v
	}
	c.anyEdit(editable, title != nil, description != nil, body != nil, at != nil)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedNewDescription(ctx, description)
	if err != nil {
		return toolOutput{}, err
	}
	if err := m.store.EditFact(ctx, label, key, title, description, at, body, vec); err != nil {
		return toolOutput{}, err
	}
	return textOutput("updated %s %q\n", kind, key)
}

func (m *memoryTools) linkFact(label string, link bool) func(context.Context, remote.EntityLinkInput) (toolOutput, error) {
	return func(ctx context.Context, in remote.EntityLinkInput) (toolOutput, error) {
		var c inputCheck
		key, entity := c.text("key", in.Key), c.text("entity", in.Entity)
		if c.err != nil {
			return toolOutput{}, c.err
		}
		if err := m.store.LinkFact(ctx, label, key, entity, link); err != nil {
			return toolOutput{}, err
		}
		if link {
			return textOutput("linked %q to %q\n", key, entity)
		}
		return textOutput("unlinked %q from %q\n", key, entity)
	}
}

func (m *memoryTools) deleteFact(kind, label string) func(context.Context, remote.KeyInput) (toolOutput, error) {
	return m.deleteByKey(kind, func(s *graph.Store, ctx context.Context, key string) error {
		return s.DeleteFact(ctx, label, key)
	})
}
