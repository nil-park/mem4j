package main

import (
	"context"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/memtext"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/vertex"
)

func (m *memoryTools) registerInstructionTools(s *mcp.Server) {
	addTool(s, readsMemory, "instruction_recall", "Get the merged instructions for the active scopes.", m.recallInstructions)
	addTool(s, readsMemory, "instruction_get", "Get an instruction by key.", m.getInstruction)
	addTool(s, addsMemory, "instruction_create", "Create an instruction that applies when all its scopes are active.", m.createInstruction)
	addTool(s, overwritesMemory, "instruction_edit", "Replace the title or body of an instruction.", m.editInstruction)
	addTool(s, addsMemory, "instruction_link", "Add a scope that an instruction requires.", m.linkToScope((*graph.Store).LinkInstruction, "linked %q to %q\n"))
	addTool(s, overwritesMemory, "instruction_unlink", "Remove a scope that an instruction requires.", m.linkToScope((*graph.Store).UnlinkInstruction, "unlinked %q from %q\n"))
	addTool(s, overwritesMemory, "instruction_delete", "Delete an instruction.", m.deleteByKey("instruction", (*graph.Store).DeleteInstruction))
}

func (m *memoryTools) registerReminderTools(s *mcp.Server) {
	addTool(s, readsMemory, "reminder_recall", "Search reminders of the active scopes by meaning.", m.recallReminders)
	addTool(s, readsMemory, "reminder_get", "Get a reminder by key.", m.getReminder)
	addTool(s, addsMemory, "reminder_create", "Create a reminder that is shown when a prompt matches its description.", m.createReminder)
	addTool(s, overwritesMemory, "reminder_edit", "Replace the title, description, or body of a reminder.", m.editReminder)
	addTool(s, addsMemory, "reminder_link", "Add a scope that a reminder requires.", m.linkToScope((*graph.Store).LinkReminder, "linked %q to %q\n"))
	addTool(s, overwritesMemory, "reminder_unlink", "Remove a scope that a reminder requires.", m.linkToScope((*graph.Store).UnlinkReminder, "unlinked %q from %q\n"))
	addTool(s, overwritesMemory, "reminder_delete", "Delete a reminder.", m.deleteByKey("reminder", (*graph.Store).DeleteReminder))
}

func (m *memoryTools) recallInstructions(ctx context.Context, in remote.InstructionRecallInput) (toolOutput, error) {
	var c inputCheck
	scopes := c.texts("scopes", in.Scopes)
	for _, scope := range scopes {
		c.scopeName("scopes", scope)
	}
	if c.err != nil {
		return toolOutput{}, c.err
	}
	candidates, err := m.store.InstructionCandidates(ctx, scopes)
	if err != nil {
		return toolOutput{}, err
	}
	if merged := graph.Merge(candidates, scopes); len(merged) > 0 {
		return written(func(w io.Writer) { memtext.WriteMerged(w, merged) }), nil
	}
	missing, err := m.store.MissingScopes(ctx, scopes)
	if err != nil {
		return toolOutput{}, err
	}
	return notice(func(w io.Writer) { memtext.WriteEmptyMergeNotice(w, missing) }), nil
}

func (m *memoryTools) getInstruction(ctx context.Context, in remote.GetInput) (toolOutput, error) {
	return getByKey(ctx, m.store, in, (*graph.Store).GetInstruction, func(w io.Writer, i graph.Instruction) {
		memtext.WriteMerged(w, []graph.Instruction{i})
	}, func(i graph.Instruction) string { return i.Body })
}

func (m *memoryTools) getReminder(ctx context.Context, in remote.GetInput) (toolOutput, error) {
	return getByKey(ctx, m.store, in, (*graph.Store).GetReminder, func(w io.Writer, r graph.Reminder) {
		memtext.WriteReminders(w, []graph.Reminder{r}, memtext.Extras{Description: true})
	}, func(r graph.Reminder) string { return r.Body })
}

func (m *memoryTools) createInstruction(ctx context.Context, in remote.InstructionCreateInput) (toolOutput, error) {
	var c inputCheck
	key, title, body := c.text("key", in.Key), c.text("title", in.Title), c.text("body", in.Body)
	scopes := c.texts("scopes", in.Scopes)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	if err := m.store.CreateInstruction(ctx, key, title, body, scopes); err != nil {
		return toolOutput{}, err
	}
	return textOutput("created instruction %q\n", key)
}

func (m *memoryTools) editInstruction(ctx context.Context, in remote.InstructionEditInput) (toolOutput, error) {
	var c inputCheck
	key, title, body := c.text("key", in.Key), c.optionalText("title", in.Title), c.optionalText("body", in.Body)
	c.anyEdit("title or body", title != nil, body != nil)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	if err := m.store.EditInstruction(ctx, key, title, body); err != nil {
		return toolOutput{}, err
	}
	return textOutput("updated instruction %q\n", key)
}

func (m *memoryTools) recallReminders(ctx context.Context, in remote.ReminderRecallInput) (toolOutput, error) {
	var c inputCheck
	p, scopes := c.recall(in.RecallOptions), c.texts("scopes", in.Scopes)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedText(ctx, p.query, vertex.TaskTypeQuery)
	if err != nil {
		return toolOutput{}, err
	}
	reminders, err := m.store.RecallReminders(ctx, scopes, vec, p.threshold, p.limit)
	if err != nil {
		return toolOutput{}, err
	}
	if len(reminders) > 0 {
		return written(func(w io.Writer) {
			memtext.WriteReminders(w, reminders, memtext.Extras{Description: true, Score: true})
		}), nil
	}
	missing, err := m.store.MissingScopes(ctx, scopes)
	if err != nil {
		return toolOutput{}, err
	}
	return notice(func(w io.Writer) { memtext.WriteEmptyReminderNotice(w, missing) }), nil
}

func (m *memoryTools) createReminder(ctx context.Context, in remote.ReminderCreateInput) (toolOutput, error) {
	var c inputCheck
	key, title := c.newKey(in.Key), c.text("title", in.Title)
	description, body := c.text("description", in.Description), c.text("body", in.Body)
	scopes := c.texts("scopes", in.Scopes)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedText(ctx, description, vertex.TaskTypeDocument)
	if err != nil {
		return toolOutput{}, err
	}
	key, err = m.store.CreateReminder(ctx, key, title, description, body, vec, scopes)
	if err != nil {
		return toolOutput{}, err
	}
	return textOutput("created reminder %q\n", key)
}

func (m *memoryTools) editReminder(ctx context.Context, in remote.ReminderEditInput) (toolOutput, error) {
	var c inputCheck
	key, title := c.text("key", in.Key), c.optionalText("title", in.Title)
	description, body := c.optionalText("description", in.Description), c.optionalText("body", in.Body)
	c.anyEdit("title, description, or body", title != nil, description != nil, body != nil)
	if c.err != nil {
		return toolOutput{}, c.err
	}
	vec, err := m.embedNewDescription(ctx, description)
	if err != nil {
		return toolOutput{}, err
	}
	if err := m.store.EditReminder(ctx, key, title, description, body, vec); err != nil {
		return toolOutput{}, err
	}
	return textOutput("updated reminder %q\n", key)
}

func (m *memoryTools) linkToScope(change func(*graph.Store, context.Context, string, string) error, done string) func(context.Context, remote.ScopeLinkInput) (toolOutput, error) {
	return func(ctx context.Context, in remote.ScopeLinkInput) (toolOutput, error) {
		var c inputCheck
		key, scope := c.text("key", in.Key), c.text("scope", in.Scope)
		if c.err != nil {
			return toolOutput{}, c.err
		}
		if err := change(m.store, ctx, key, scope); err != nil {
			return toolOutput{}, err
		}
		return textOutput(done, key, scope)
	}
}

func (m *memoryTools) deleteByKey(kind string, remove func(*graph.Store, context.Context, string) error) func(context.Context, remote.KeyInput) (toolOutput, error) {
	return func(ctx context.Context, in remote.KeyInput) (toolOutput, error) {
		var c inputCheck
		key := c.text("key", in.Key)
		if c.err != nil {
			return toolOutput{}, c.err
		}
		if err := remove(m.store, ctx, key); err != nil {
			return toolOutput{}, err
		}
		return textOutput("deleted %s %q\n", kind, key)
	}
}
