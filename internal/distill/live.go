package distill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/nil-park/mem4j/internal/memtext"
	"github.com/nil-park/mem4j/internal/remote"
)

const liveMode = "live"

// Distill saves memories from firstItem to the end of the conversation.
// earlier holds changes of runs that failed after they changed memories. The
// first failure stops it, and the finished sections keep their records.
func (d *Distiller) Distill(ctx context.Context, conv Conversation, firstItem int, earlier []Change) error {
	return d.run(ctx, conv, splitItems(conv.Items, firstItem, len(conv.Items), maxSectionBytes), mode{
		name:         liveMode,
		instructions: instructions,
		earlierNote:  "changes of earlier runs for this part, which may already be saved; look them up before you create or edit anything",
		change:       d.saveChange,
	}, earlier)
}

// saveChange records the memory before and after the change. The record says
// that the change is pending before the server gets it, so that a run that is
// killed still shows it.
func (d *Distiller) saveChange(ctx context.Context, arguments json.RawMessage, change *Change, begin func() error) (string, error) {
	ref, err := changedMemory(change.Tool, arguments)
	if err != nil {
		return "", err
	}
	reader := graphReader(d.queryGraph)
	if change.Before, err = reader.snapshot(ctx, ref); err != nil {
		return "", err
	}
	change.Status = ChangePending
	if err := begin(); err != nil {
		return "", err
	}
	res, err := d.Memory.CallMemoryTool(ctx, change.Tool, arguments)
	if err != nil {
		change.Status = ChangeFailed
		if errors.Is(err, remote.ErrOutcomeUnknown) {
			change.Status = ChangeUnconfirmed
		}
		return "", err
	}
	change.Status = ChangeOK
	if err = ref.follow(res.Text); err == nil {
		change.After, err = reader.snapshot(ctx, ref)
	}
	if err != nil { // The change itself is saved.
		change.AfterError = err.Error()
	}
	return res.Text, nil
}

// memoryRef names the memory that a change is recorded for. A link between
// hubs is recorded for the hub that it starts from.
type memoryRef struct {
	kind    string
	leaf    leafRef // without a key while the server has not chosen one
	hub     string
	newName string
}

func changedMemory(tool string, arguments json.RawMessage) (memoryRef, error) {
	var in struct{ Key, Name, NewName, From string }
	if err := json.Unmarshal(arguments, &in); err != nil {
		return memoryRef{}, fmt.Errorf("invalid arguments: %w", err)
	}
	kind, action, _ := strings.Cut(tool, "_")
	if label, ok := leafLabels[kind]; ok {
		return memoryRef{kind: kind, leaf: leafRef{label, memtext.NormalizeText(in.Key)}}, nil
	}
	if kind != "scope" && kind != "entity" {
		return memoryRef{}, fmt.Errorf("changes by %s cannot be recorded", tool)
	}
	ref := memoryRef{kind: kind, hub: memtext.NormalizeText(in.Name), newName: memtext.NormalizeText(in.NewName)}
	if action == "link" || action == "unlink" {
		ref.hub = memtext.NormalizeText(in.From)
	}
	return ref, nil
}

// follow makes ref name the memory as it is after the change.
func (r *memoryRef) follow(result string) error {
	if r.newName != "" {
		r.hub = r.newName
	}
	if r.hub != "" || r.leaf.Key != "" {
		return nil
	}
	quoted, _ := strings.CutPrefix(strings.TrimSpace(result), "created "+r.kind+" ")
	key, err := strconv.Unquote(quoted)
	if err != nil {
		return fmt.Errorf("find the new key in %q: %w", result, err)
	}
	r.leaf.Key = key
	return nil
}

// snapshot returns nil when the memory does not exist.
func (q graphReader) snapshot(ctx context.Context, ref memoryRef) (*Snapshot, error) {
	switch {
	case ref.hub != "":
		h, err := q.hub(ctx, ref.hub)
		return h.snapshot(), err
	case ref.leaf.Key != "":
		l, err := q.leaf(ctx, ref.leaf)
		return l.snapshot(), err
	}
	return nil, nil
}
