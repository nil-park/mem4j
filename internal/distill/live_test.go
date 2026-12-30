package distill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

// liveMemory saves titles by key and fails where the test asks for it.
type liveMemory struct {
	titles      map[string]string
	changeErr   error
	lookupErrAt int // fails this lookup, counted from 1
	lookups     int
	changes     []string
}

func (m *liveMemory) ListMemoryTools(context.Context) ([]remote.MemoryTool, error) {
	schema := json.RawMessage(`{"type":"object"}`)
	return []remote.MemoryTool{{Name: "statement_create", InputSchema: schema}, {Name: "statement_edit", InputSchema: schema}}, nil
}

func (m *liveMemory) CallMemoryTool(_ context.Context, tool string, input any) (remote.MemoryResult, error) {
	if q, ok := input.(remote.GraphQueryInput); ok {
		if m.lookups++; m.lookups == m.lookupErrAt {
			return remote.MemoryResult{}, errors.New("lookup failed")
		}
		for key, title := range m.titles {
			if strings.Contains(q.Cypher, "Statement {key: '"+key+"'}") {
				return remote.MemoryResult{Text: fmt.Sprintf(`{"title":%q,"hubs":["app"]}`, title)}, nil
			}
		}
		return remote.MemoryResult{}, nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return remote.MemoryResult{}, err
	}
	m.changes = append(m.changes, string(raw))
	if m.changeErr != nil {
		return remote.MemoryResult{}, m.changeErr
	}
	var in struct{ Key, Title string }
	if err := json.Unmarshal(raw, &in); err != nil {
		return remote.MemoryResult{}, err
	}
	verb := "updated"
	if tool == "statement_create" {
		verb, in.Key = "created", "new1"
	}
	m.titles[in.Key] = in.Title
	return remote.MemoryResult{Text: fmt.Sprintf("%s statement %q\n", verb, in.Key)}, nil
}

const (
	editS1 = `{"key":"s1","title":"new","reason":"r","evidencePrompts":[3]}`
	create = `{"title":"T2","reason":"r","evidencePrompts":[3]}`
)

func TestDistillRecordsWhatTheServerSaved(t *testing.T) {
	memory := &liveMemory{titles: map[string]string{"s1": "old"}}
	var saves []Run
	var requests []siwc.ResponsesRequest
	d := &Distiller{Memory: memory, Model: "gpt-6.2-sol",
		Respond: respondWith(t, &requests, reply{memoryNamespace, "statement_edit", editS1, ""}, reply{memoryNamespace, "statement_create", create, ""}, reply{text: "보고"}),
		Save: func(r Run) error {
			if changes := r.Changes(); len(changes) == 1 && changes[0].Status == ChangePending && memory.titles["s1"] != "old" {
				t.Error("the change was sent before its record was saved")
			}
			saves = append(saves, r)
			return nil
		}}
	earlier := []Change{{Tool: "statement_create", Status: ChangeUnconfirmed}}
	if err := d.Distill(t.Context(), Conversation{Harness: conversation.Codex, Items: testItems()}, 5, earlier); err != nil {
		t.Fatal(err)
	}
	run := saves[len(saves)-1]
	changes := run.Changes()
	if len(changes) != 2 || changes[0].Before.Title != "old" || changes[0].After.Title != "new" ||
		changes[1].Before != nil || changes[1].After == nil || changes[1].After.Key != "new1" || changes[1].Status != ChangeOK {
		t.Errorf("changes = %+v", changes)
	}
	if got := strings.Join(memory.changes, " "); got != `{"key":"s1","title":"new"} {"title":"T2"}` {
		t.Errorf("sent %s", got)
	}
	if run.Mode != "live" || run.Section != (Section{5, 6, 2, 3}) || run.ItemsHash == "" {
		t.Errorf("run = %+v", run)
	}
	input := requests[0].Input
	if !strings.Contains(input[1].(siwc.InputMessage).Content, "may already be saved") || strings.Contains(input[0].(siwc.InputMessage).Content, "Trial mode") {
		t.Errorf("wrong model input: %v", input)
	}
}

func TestDistillChangeFailures(t *testing.T) {
	for name, c := range map[string]struct {
		memory   liveMemory
		status   ChangeStatus // empty when the change is not recorded
		sent     int
		inReport string
	}{
		"refused":                {liveMemory{changeErr: errors.New("no")}, ChangeFailed, 1, "실제 변경 0건"},
		"unknown outcome":        {liveMemory{changeErr: fmt.Errorf("lost (%w)", remote.ErrOutcomeUnknown)}, ChangeUnconfirmed, 1, "확인 필요"},
		"lookup before failed":   {liveMemory{lookupErrAt: 1}, "", 0, "실제 변경 0건"},
		"lookup after it failed": {liveMemory{lookupErrAt: 2}, ChangeOK, 1, "lookup failed"},
	} {
		c.memory.titles = map[string]string{"s1": "old"}
		var run Run
		var requests []siwc.ResponsesRequest
		d := &Distiller{Memory: &c.memory, Model: "gpt-6.2-sol", Save: func(r Run) error { run = r; return nil },
			Respond: respondWith(t, &requests, reply{memoryNamespace, "statement_edit", editS1, ""}, reply{text: "보고"})}
		if err := d.Distill(t.Context(), Conversation{Items: testItems()}, 6, nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		var status ChangeStatus
		if change := run.ToolCalls[0].Change; change != nil {
			status = change.Status
		}
		if status != c.status || len(c.memory.changes) != c.sent {
			t.Errorf("%s: status = %q, sent %d times", name, status, len(c.memory.changes))
		}
		if md := run.Markdown(testItems()); !strings.Contains(md, c.inReport) || strings.Contains(md, "삭제한 내용") {
			t.Errorf("%s: report:\n%s", name, md)
		}
	}
}

func TestDistillStopsWhenTheRecordCannotBeSaved(t *testing.T) {
	memory := &liveMemory{titles: map[string]string{"s1": "old"}}
	saves := 0
	var last Run
	var requests []siwc.ResponsesRequest
	d := &Distiller{Memory: memory, Respond: respondWith(t, &requests, reply{memoryNamespace, "statement_edit", editS1, ""}),
		Save: func(r Run) error {
			if saves++; saves == 2 {
				return errors.New("bucket is down")
			}
			last = r
			return nil
		}}
	if err := d.Distill(t.Context(), Conversation{Items: testItems()}, 6, nil); !errors.Is(err, errSaveRecord) || len(memory.changes) != 0 {
		t.Errorf("err = %v, sent %v", err, memory.changes)
	}
	if last.Status != StatusError || len(last.Changes()) != 0 {
		t.Errorf("the last record has status %s and changes %+v", last.Status, last.Changes())
	}
}

func TestChangedMemory(t *testing.T) {
	for _, c := range []struct {
		tool, arguments, result string
		before, after           memoryRef
	}{
		{"entity_edit", `{"name":"a","newName":"b"}`, "", memoryRef{hub: "a"}, memoryRef{hub: "b"}},
		{"entity_link", `{"from":"a","to":"b","type":"USES"}`, "", memoryRef{hub: "a"}, memoryRef{hub: "a"}},
		{"reminder_unlink", `{"key":"r","scope":"s"}`, "", memoryRef{leaf: leafRef{"Reminder", "r"}}, memoryRef{leaf: leafRef{"Reminder", "r"}}},
		{"event_create", `{"title":"t"}`, "created event \"a\\\"b\"\n", memoryRef{leaf: leafRef{"Event", ""}}, memoryRef{leaf: leafRef{"Event", `a"b`}}},
	} {
		ref, err := changedMemory(c.tool, json.RawMessage(c.arguments))
		if err != nil || ref.hub != c.before.hub || ref.leaf != c.before.leaf {
			t.Errorf("%s: %+v, %v", c.tool, ref, err)
		}
		if err := ref.follow(c.result); err != nil || ref.hub != c.after.hub || ref.leaf != c.after.leaf {
			t.Errorf("%s after the change: %+v, %v", c.tool, ref, err)
		}
	}
	if _, err := changedMemory("memory_merge", json.RawMessage(`{}`)); err == nil {
		t.Error("an unknown tool was accepted")
	}
}
