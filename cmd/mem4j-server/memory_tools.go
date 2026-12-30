package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/memtext"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/vertex"
)

type memoryTools struct {
	store *graph.Store
	embed func(ctx context.Context, text, taskType string) ([]float64, error)
}

type toolOutput struct {
	text     string
	isNotice bool
}

type toolEffect int

const (
	readsMemory toolEffect = iota
	addsMemory
	overwritesMemory
)

type embedError struct{ err error }

func (e *embedError) Error() string { return e.err.Error() }
func (e *embedError) Unwrap() error { return e.err }

func (m *memoryTools) register(s *mcp.Server) {
	m.registerScopeTools(s)
	m.registerInstructionTools(s)
	m.registerReminderTools(s)
	m.registerEntityTools(s)
	m.registerFactTools(s)
	addTool(s, readsMemory, "graph_query", "Run a read-only Cypher query and return JSON Lines.", m.queryGraph)
}

func addTool[In any](s *mcp.Server, effect toolEffect, name, description string, run func(context.Context, In) (toolOutput, error)) {
	destructive, openWorld := effect == overwritesMemory, false
	tool := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{
		ReadOnlyHint:    effect == readsMemory,
		DestructiveHint: &destructive,
		OpenWorldHint:   &openWorld,
	}}
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		out, err := run(ctx, in)
		if err != nil {
			return nil, nil, err
		}
		res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out.text}}}
		if out.isNotice {
			res.Meta = mcp.Meta{remote.NoticeMetaKey: true}
		}
		return res, nil, nil
	})
}

func (m *memoryTools) queryGraph(ctx context.Context, in remote.GraphQueryInput) (toolOutput, error) {
	var c inputCheck
	cypher := c.text("cypher", in.Cypher)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	rows, err := m.store.Query(ctx, cypher)
	if err != nil {
		return toolOutput{}, err
	}
	var b strings.Builder
	if err := memtext.WriteJSONLines(&b, rows); err != nil {
		return toolOutput{}, err
	}
	return toolOutput{text: b.String()}, nil
}

func getByKey[T any](ctx context.Context, store *graph.Store, in remote.GetInput, get func(*graph.Store, context.Context, string) (T, error), write func(io.Writer, T), body func(T) string) (toolOutput, error) {
	var c inputCheck
	key := c.text("key", in.Key)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	memory, err := get(store, ctx, key)
	if err != nil {
		return toolOutput{}, err
	}
	if in.BodyOnly {
		return toolOutput{text: body(memory)}, nil
	}
	return written(func(w io.Writer) { write(w, memory) }), nil
}

// embedNewDescription returns nil when an edit keeps the description.
func (m *memoryTools) embedNewDescription(ctx context.Context, description *string) ([]float64, error) {
	if description == nil {
		return nil, nil
	}
	return m.embedText(ctx, *description, vertex.TaskTypeDocument)
}

func (m *memoryTools) embedText(ctx context.Context, text, taskType string) ([]float64, error) {
	vec, err := m.embed(ctx, text, taskType)
	if err != nil {
		return nil, &embedError{err}
	}
	return vec, nil
}

func textOutput(format string, args ...any) (toolOutput, error) {
	return toolOutput{text: fmt.Sprintf(format, args...)}, nil
}

func written(write func(io.Writer)) toolOutput {
	var b strings.Builder
	write(&b)
	return toolOutput{text: b.String()}
}

func notice(write func(io.Writer)) toolOutput {
	out := written(write)
	out.isNotice = true
	return out
}
