package distill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nil-park/mem4j/internal/graph"
	"github.com/nil-park/mem4j/internal/memtext"
	"github.com/nil-park/mem4j/internal/remote"
)

// trialChange is what a call would have changed.
type trialChange struct {
	before, after *Snapshot
	message       string // what the server would have answered
}

// apply runs a memory tool that writes, and refuses what the server refuses.
func (g *trialGraph) apply(ctx context.Context, tool string, arguments json.RawMessage) (trialChange, error) {
	kind, action, _ := strings.Cut(tool, "_")
	if kind == "scope" || kind == "entity" {
		return g.applyToHub(ctx, tool, kind, action, arguments)
	}
	return g.applyToLeaf(ctx, tool, kind, action, arguments)
}

func (g *trialGraph) applyToLeaf(ctx context.Context, tool, kind, action string, arguments json.RawMessage) (trialChange, error) {
	label := map[string]string{"statement": "Statement", "event": "Event", "reminder": "Reminder"}[kind]
	if label == "" {
		return trialChange{}, fmt.Errorf("trial mode does not know the tool %s", tool)
	}
	if action == "create" {
		return g.createLeaf(ctx, kind, label, arguments)
	}

	var c inputCheck
	var key, hubName string
	var edit remote.EventEditInput
	var err error
	switch action {
	case "edit":
		if kind == "event" {
			err = decodeStrict(arguments, &edit)
		} else { // A reminder has the same fields as a statement.
			err = decodeStrict(arguments, &edit.StatementEditInput)
		}
		key = edit.Key
		edit.Title, edit.Description, edit.Body = c.optional("title", edit.Title), c.optional("description", edit.Description), c.optional("body", edit.Body)
		if edit.OccurredAt != nil {
			at := c.occurredAt(*edit.OccurredAt)
			edit.OccurredAt = &at
		}
		if edit.Title == nil && edit.Description == nil && edit.Body == nil && edit.OccurredAt == nil {
			c.fail("provide at least one field to change")
		}
	case "link", "unlink":
		if kind == "reminder" {
			var in remote.ScopeLinkInput
			err = decodeStrict(arguments, &in)
			key, hubName = in.Key, c.text("scope", in.Scope)
		} else {
			var in remote.EntityLinkInput
			err = decodeStrict(arguments, &in)
			key, hubName = in.Key, c.text("entity", in.Entity)
		}
	case "delete":
		var in remote.KeyInput
		err = decodeStrict(arguments, &in)
		key = in.Key
	default:
		return trialChange{}, fmt.Errorf("trial mode does not know the tool %s", tool)
	}
	key = c.text("key", key)
	if err = firstError(err, c.err); err != nil {
		return trialChange{}, err
	}
	l, err := g.leaf(ctx, leafRef{label, key})
	if err != nil {
		return trialChange{}, err
	}
	if l == nil {
		return trialChange{}, fmt.Errorf("%s %q not found", kind, key)
	}
	change := trialChange{before: l.snapshot()}
	switch action {
	case "edit":
		setIfGiven(&l.title, edit.Title)
		setIfGiven(&l.description, edit.Description)
		setIfGiven(&l.body, edit.Body)
		setIfGiven(&l.occurredAt, edit.OccurredAt)
		change.message = fmt.Sprintf("updated %s %q", kind, key)
	case "link", "unlink":
		h, err := g.requireHub(ctx, label, hubName)
		if err != nil {
			return trialChange{}, err
		}
		if action == "link" {
			if !slices.Contains(l.hubs, hubName) {
				l.hubs, h.leaves = append(l.hubs, hubName), append(h.leaves, l.ref)
			}
			change.message = fmt.Sprintf("linked %q to %q", key, hubName)
			break
		}
		if !slices.Contains(l.hubs, hubName) {
			return trialChange{}, fmt.Errorf("%s %q is not linked to %q", kind, key, hubName)
		}
		if len(l.hubs) == 1 {
			return trialChange{}, fmt.Errorf("cannot unlink the last link %q from %s %q", hubName, kind, key)
		}
		l.hubs, h.leaves = removeValue(l.hubs, hubName), removeValue(h.leaves, l.ref)
		change.message = fmt.Sprintf("unlinked %q from %q", key, hubName)
	case "delete":
		g.leaves[l.ref] = nil
		for _, name := range l.hubs {
			if h := g.hubs[name]; h != nil {
				h.leaves = removeValue(h.leaves, l.ref)
			}
		}
		change.message = fmt.Sprintf("deleted %s %q", kind, key)
		return change, nil
	}
	change.after = l.snapshot()
	return change, nil
}

func (g *trialGraph) createLeaf(ctx context.Context, kind, label string, arguments json.RawMessage) (trialChange, error) {
	var in remote.EventCreateInput
	var c inputCheck
	var err error
	hubField := "entities"
	switch kind {
	case "event":
		err = decodeStrict(arguments, &in)
		in.OccurredAt = c.occurredAt(in.OccurredAt)
	case "statement":
		err = decodeStrict(arguments, &in.StatementCreateInput)
	case "reminder":
		var r remote.ReminderCreateInput
		err = decodeStrict(arguments, &r)
		in.StatementCreateInput = remote.StatementCreateInput{Key: r.Key, Title: r.Title, Description: &r.Description, Body: r.Body, Entities: r.Scopes}
		hubField = "scopes"
	}
	l := &leaf{title: c.text("title", in.Title), body: c.text("body", in.Body), occurredAt: in.OccurredAt}
	l.description = l.body
	setIfGiven(&l.description, c.optional("description", in.Description))
	if len(in.Entities) == 0 {
		c.fail(hubField + " needs at least one value")
	}
	for _, name := range in.Entities {
		l.hubs = append(l.hubs, c.text(hubField, name))
	}
	l.hubs = graph.Dedup(l.hubs)
	key := in.Key
	if key != "" {
		key = c.text("key", key)
	}
	if err = firstError(err, c.err); err != nil {
		return trialChange{}, err
	}
	if key != "" {
		existing, err := g.leaf(ctx, leafRef{label, key})
		if err != nil {
			return trialChange{}, err
		}
		if existing != nil {
			return trialChange{}, fmt.Errorf("%s %q already exists", kind, key)
		}
	}
	hubs := make([]*hub, len(l.hubs))
	for i, name := range l.hubs {
		if hubs[i], err = g.requireHub(ctx, label, name); err != nil {
			return trialChange{}, err
		}
	}
	for key == "" {
		g.created++
		candidate := leafRef{label, fmt.Sprintf("trial-%d", g.created)}
		if g.leaves[candidate] == nil { // The model can also choose such a key.
			key = candidate.Key
		}
	}
	l.ref = leafRef{label, key}
	for _, h := range hubs {
		h.leaves = append(h.leaves, l.ref)
	}
	g.leaves[l.ref] = l
	return trialChange{after: l.snapshot(), message: fmt.Sprintf("created %s %q", kind, key)}, nil
}

// requireHub finds the scope or entity that a leaf of the label can link to.
func (g *trialGraph) requireHub(ctx context.Context, leafLabel, name string) (*hub, error) {
	label, _ := hubLabel(leafLabel)
	return g.labeledHub(ctx, strings.ToLower(label), name)
}

func (g *trialGraph) labeledHub(ctx context.Context, kind, name string) (*hub, error) {
	h, err := g.hub(ctx, name)
	if err != nil {
		return nil, err
	}
	if h == nil || !h.is(kind) {
		return nil, fmt.Errorf("%s %q not found", kind, name)
	}
	return h, nil
}

func (h *hub) is(kind string) bool {
	if kind == "scope" {
		return h.isScope
	}
	return h.isEntity
}

func (g *trialGraph) applyToHub(ctx context.Context, tool, kind, action string, arguments json.RawMessage) (trialChange, error) {
	var c inputCheck
	switch action {
	case "create":
		var in remote.ScopeCreateInput
		var err error
		if kind == "scope" {
			err = decodeStrict(arguments, &in)
			if strings.HasPrefix(strings.TrimSpace(in.Name), "-") {
				c.fail("name must not start with '-'")
			}
		} else {
			var e remote.EntityCreateInput
			err = decodeStrict(arguments, &e)
			in.Name, in.Description = e.Name, e.Description
		}
		name, description := c.text("name", in.Name), c.text("description", in.Description)
		if err = firstError(err, c.err); err != nil {
			return trialChange{}, err
		}
		h, err := g.hub(ctx, name)
		if err != nil {
			return trialChange{}, err
		}
		if h != nil && h.is(kind) {
			return trialChange{}, fmt.Errorf("%s %q already exists", kind, name)
		}
		before := h.snapshot()
		if h == nil {
			h = &hub{name: name}
			g.hubs[name] = h
		}
		// A scope that becomes an entity, or the reverse, keeps its other data.
		h.description = description
		if kind == "scope" {
			h.isScope, h.disabled = true, in.DisableModelInvocation
		} else {
			h.isEntity = true
		}
		return trialChange{before, h.snapshot(), fmt.Sprintf("created %s %q", kind, name)}, nil

	case "edit":
		var in remote.EntityEditInput
		var err error
		if kind == "scope" {
			var s remote.ScopeEditInput
			err = decodeStrict(arguments, &s)
			in.Name, in.Description = s.Name, &s.Description
		} else {
			err = decodeStrict(arguments, &in)
		}
		name, newName, description := c.text("name", in.Name), c.optional("newName", in.NewName), c.optional("description", in.Description)
		if newName == nil && description == nil {
			c.fail("provide at least one of newName or description")
		}
		if newName != nil && *newName == name {
			c.fail("newName must differ from name")
		}
		if err = firstError(err, c.err); err != nil {
			return trialChange{}, err
		}
		h, err := g.labeledHub(ctx, kind, name)
		if err != nil {
			return trialChange{}, err
		}
		before := h.snapshot()
		if newName != nil {
			if h.isScope {
				return trialChange{}, fmt.Errorf("cannot rename entity %q because it also has the Scope label", name)
			}
			existing, err := g.hub(ctx, *newName)
			if err != nil {
				return trialChange{}, err
			}
			if existing != nil {
				return trialChange{}, fmt.Errorf("entity or scope %q already exists", *newName)
			}
			g.rename(h, *newName)
		}
		setIfGiven(&h.description, description)
		return trialChange{before, h.snapshot(), fmt.Sprintf("updated %s %q", kind, h.name)}, nil

	case "link", "unlink":
		var in remote.HubLinkInput
		err := decodeStrict(arguments, &in)
		e := edge{c.text("from", in.From), c.text("type", in.Type), c.text("to", in.To)}
		if err = firstError(err, c.err, graph.ValidateRelType(e.Type)); err != nil {
			return trialChange{}, err
		}
		if e.From == e.To {
			return trialChange{}, fmt.Errorf("cannot link %s %q to itself", kind, e.From)
		}
		from, err := g.labeledHub(ctx, kind, e.From)
		if err != nil {
			return trialChange{}, err
		}
		to, err := g.labeledHub(ctx, kind, e.To)
		if err != nil {
			return trialChange{}, err
		}
		before := from.snapshot()
		linked := slices.Contains(from.edges, e)
		switch {
		case action == "unlink" && !linked:
			return trialChange{}, fmt.Errorf("%s link %s not found", kind, e)
		case action == "unlink":
			from.edges, to.edges = removeValue(from.edges, e), removeValue(to.edges, e)
		case !linked:
			from.edges, to.edges = append(from.edges, e), append(to.edges, e)
		}
		return trialChange{before, from.snapshot(), fmt.Sprintf("%sed %s", action, e)}, nil

	case "delete":
		var in remote.NameInput
		err := decodeStrict(arguments, &in)
		name := c.text("name", in.Name)
		if err = firstError(err, c.err); err != nil {
			return trialChange{}, err
		}
		h, err := g.labeledHub(ctx, kind, name)
		if err != nil {
			return trialChange{}, err
		}
		relation := "ABOUT"
		if kind == "scope" {
			relation = "APPLIES_IN"
		}
		if n := h.countLeaves(relation); n > 0 {
			return trialChange{}, fmt.Errorf("%s %q still has %d linked memories", kind, name, n)
		}
		change := trialChange{before: h.snapshot(), message: fmt.Sprintf("deleted %s %q", kind, name)}
		if h.isScope && h.isEntity {
			if kind == "scope" {
				h.isScope, h.disabled = false, false
			} else {
				h.isEntity = false
			}
			change.after = h.snapshot()
			return change, nil
		}
		for _, e := range h.edges {
			other := e.From
			if other == name {
				other = e.To
			}
			neighbor, err := g.hub(ctx, other)
			if err != nil {
				return trialChange{}, err
			}
			if neighbor != nil {
				neighbor.edges = removeValue(neighbor.edges, e)
			}
		}
		g.hubs[name] = nil
		return change, nil
	}
	return trialChange{}, fmt.Errorf("trial mode does not know the tool %s", tool)
}

// inputCheck follows the input rules of the server and keeps the first problem.
type inputCheck struct{ err error }

func (c *inputCheck) fail(message string) {
	if c.err == nil {
		c.err = errors.New(message)
	}
}

func (c *inputCheck) text(field, value string) string {
	if strings.TrimSpace(value) == "" {
		c.fail(field + " cannot be empty")
	}
	return memtext.NormalizeText(value)
}

func (c *inputCheck) optional(field string, value *string) *string {
	if value == nil {
		return nil
	}
	text := c.text(field, *value)
	return &text
}

func (c *inputCheck) occurredAt(value string) string {
	at, err := memtext.NormalizeOccurredAt(value)
	if err != nil {
		c.fail("invalid occurredAt " + err.Error())
	}
	return at
}

func setIfGiven(target, value *string) {
	if value != nil {
		*target = *value
	}
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
