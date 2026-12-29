package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/memtext"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/vertex"
)

func (m *memoryTools) registerScopeTools(s *mcp.Server) {
	addTool(s, readsMemory, "scope_list", "List all scopes.", m.listScopes)
	addTool(s, overwritesMemory, "scope_create", "Create a scope, or make an existing entity a scope too and replace its description.", m.createScope)
	addTool(s, overwritesMemory, "scope_edit", "Replace a scope description.", m.editScope)
	addTool(s, addsMemory, "scope_link", "Link two scopes.", m.linkHubs("Scope", true))
	addTool(s, overwritesMemory, "scope_unlink", "Remove a link between two scopes.", m.linkHubs("Scope", false))
	addTool(s, readsMemory, "scope_neighbors", "List links around a scope.", m.hubNeighbors("Scope"))
	addTool(s, overwritesMemory, "scope_delete", "Delete a scope that no instruction or reminder uses.", m.deleteScope)
}

func (m *memoryTools) registerEntityTools(s *mcp.Server) {
	addTool(s, readsMemory, "entity_list", "List all entities.", m.listEntities)
	addTool(s, readsMemory, "entity_recall", "Search entities by meaning.", m.recallEntities)
	addTool(s, overwritesMemory, "entity_create", "Create an entity, or make an existing scope an entity too and replace its description.", m.createEntity)
	addTool(s, overwritesMemory, "entity_edit", "Rename an entity or replace its description.", m.editEntity)
	addTool(s, addsMemory, "entity_link", "Link two entities.", m.linkHubs("Entity", true))
	addTool(s, overwritesMemory, "entity_unlink", "Remove a link between two entities.", m.linkHubs("Entity", false))
	addTool(s, readsMemory, "entity_neighbors", "List links around an entity, with its own statements and events.", m.hubNeighbors("Entity"))
	addTool(s, overwritesMemory, "entity_delete", "Delete an entity that no statement or event uses.", m.deleteEntity)
}

func (m *memoryTools) listScopes(ctx context.Context, _ struct{}) (toolOutput, error) {
	scopes, err := m.store.ListScopes(ctx)
	if err != nil {
		return toolOutput{}, err
	}
	return written(func(w io.Writer) { memtext.WriteScopes(w, scopes) }), nil
}

func (m *memoryTools) createScope(ctx context.Context, in remote.ScopeCreateInput) (toolOutput, error) {
	var c inputCheck
	name, description := c.scopeName("name", in.Name), c.text("description", in.Description)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	if err := m.store.CreateScope(ctx, name, description, in.DisableModelInvocation); err != nil {
		return toolOutput{}, err
	}
	return textOutput("created scope %q\n", name)
}

func (m *memoryTools) editScope(ctx context.Context, in remote.ScopeEditInput) (toolOutput, error) {
	var c inputCheck
	name, description := c.text("name", in.Name), c.text("description", in.Description)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	if err := m.store.EditScope(ctx, name, description); err != nil {
		return toolOutput{}, err
	}
	return textOutput("updated scope %q\n", name)
}

func (m *memoryTools) deleteScope(ctx context.Context, in remote.NameInput) (toolOutput, error) {
	var c inputCheck
	name := c.text("name", in.Name)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	if err := m.store.DeleteScope(ctx, name); err != nil {
		return toolOutput{}, err
	}
	return textOutput("deleted scope %q\n", name)
}

func (m *memoryTools) listEntities(ctx context.Context, _ struct{}) (toolOutput, error) {
	entities, err := m.store.ListEntities(ctx)
	if err != nil {
		return toolOutput{}, err
	}
	return written(func(w io.Writer) { memtext.WriteEntities(w, entities, false) }), nil
}

func (m *memoryTools) recallEntities(ctx context.Context, in remote.RecallOptions) (toolOutput, error) {
	var c inputCheck
	p := c.recall(in)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedText(ctx, p.query, vertex.TaskTypeQuery)
	if err != nil {
		return toolOutput{}, err
	}
	entities, err := m.store.RecallEntities(ctx, vec, p.threshold, p.limit)
	if err != nil {
		return toolOutput{}, err
	}
	if len(entities) == 0 {
		return notice(func(w io.Writer) { fmt.Fprintln(w, "mem4j: no entities match the query") }), nil
	}
	return written(func(w io.Writer) { memtext.WriteEntities(w, entities, true) }), nil
}

func (m *memoryTools) createEntity(ctx context.Context, in remote.EntityCreateInput) (toolOutput, error) {
	var c inputCheck
	name, description := c.text("name", in.Name), c.text("description", in.Description)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedText(ctx, description, vertex.TaskTypeDocument)
	if err != nil {
		return toolOutput{}, err
	}
	if err := m.store.CreateEntity(ctx, name, description, vec); err != nil {
		return toolOutput{}, err
	}
	return textOutput("created entity %q\n", name)
}

func (m *memoryTools) editEntity(ctx context.Context, in remote.EntityEditInput) (toolOutput, error) {
	var c inputCheck
	name := c.text("name", in.Name)
	newName, description := c.optionalText("newName", in.NewName), c.optionalText("description", in.Description)
	c.anyEdit("newName or description", newName != nil, description != nil)
	if newName != nil && *newName == name {
		c.fail(errors.New("newName must differ from name"))
	}
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedNewDescription(ctx, description)
	if err != nil {
		return toolOutput{}, err
	}
	if err := m.store.EditEntity(ctx, name, newName, description, vec); err != nil {
		return toolOutput{}, err
	}
	switch {
	case newName != nil && description != nil:
		return textOutput("renamed entity %q to %q and updated description\n", name, *newName)
	case newName != nil:
		return textOutput("renamed entity %q to %q\n", name, *newName)
	}
	return textOutput("updated entity %q\n", name)
}

func (m *memoryTools) deleteEntity(ctx context.Context, in remote.NameInput) (toolOutput, error) {
	var c inputCheck
	name := c.text("name", in.Name)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	if err := m.store.DeleteEntity(ctx, name); err != nil {
		return toolOutput{}, err
	}
	return textOutput("deleted entity %q\n", name)
}

func (m *memoryTools) linkHubs(label string, link bool) func(context.Context, remote.HubLinkInput) (toolOutput, error) {
	return func(ctx context.Context, in remote.HubLinkInput) (toolOutput, error) {
		var c inputCheck
		from, to, relType := c.text("from", in.From), c.text("to", in.To), c.text("type", in.Type)
		if c.err != nil {
			return toolOutput{}, c.err
		}
		if err := m.store.LinkHubs(ctx, label, from, to, relType, link); err != nil {
			return toolOutput{}, err
		}
		verb := "unlinked"
		if link {
			verb = "linked"
		}
		return textOutput("%s (%q)-[:%s]->(%q)\n", verb, from, relType, to)
	}
}

func (m *memoryTools) hubNeighbors(label string) func(context.Context, remote.NeighborsInput) (toolOutput, error) {
	return func(ctx context.Context, in remote.NeighborsInput) (toolOutput, error) {
		var c inputCheck
		name, depth := c.text("name", in.Name), 1
		if in.Depth != nil {
			depth = *in.Depth
		}
		if depth < 1 || depth > graph.MaxNeighborDepth {
			c.fail(fmt.Errorf("depth must be between 1 and %d", graph.MaxNeighborDepth))
		}
		if c.err != nil {
			return toolOutput{}, c.err
		}
		view, err := m.store.HubNeighbors(ctx, label, name, depth)
		if err != nil {
			return toolOutput{}, err
		}
		return written(func(w io.Writer) { memtext.WriteNeighbors(w, view) }), nil
	}
}
