package distill

import (
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/conversation"
)

func TestResume(t *testing.T) {
	items := []conversation.Item{
		{Prompt: 1, Kind: conversation.KindPrompt, ID: "p1", Text: "a"},
		{Prompt: 1, Kind: conversation.KindAssistant, Text: "b"},
		{Prompt: 2, Kind: conversation.KindPrompt, ID: "p2", Text: "c"},
		{Prompt: 2, Kind: conversation.KindAssistant, Text: "d"},
	}
	record := func(status Status, last int, changes ...ChangeStatus) Run {
		hash, err := itemsHash(items[:last])
		if err != nil {
			t.Fatal(err)
		}
		run := Run{Status: status, Section: Section{LastItem: last}, ItemsHash: hash, LastPromptID: lastPromptID(items[:last])}
		for _, s := range changes {
			run.ToolCalls = append(run.ToolCalls, ToolCall{Change: &Change{Status: s, Tool: string(status) + "/" + string(s)}})
		}
		return run
	}
	edited := append([]conversation.Item{}, items...)
	edited[1].Text = "other"
	done := record(StatusOK, 3, ChangeOK)
	noID := done
	noID.LastPromptID = ""
	for name, c := range map[string]struct {
		items   []conversation.Item
		runs    []Run
		first   int // 0 for an error
		earlier []string
	}{
		"no records":                    {items, nil, 1, nil},
		"stopped inside a turn":         {items, []Run{done}, 4, nil},
		"nothing new":                   {items, []Run{record(StatusOK, 4)}, 5, nil},
		"only failures":                 {items, []Run{record(StatusError, 4, ChangeOK, ChangeFailed)}, 1, []string{"error/ok"}},
		"failures after a success":      {items, []Run{record(StatusRunning, 4, ChangePending), record(StatusError, 4, ChangeUnconfirmed), done}, 4, []string{"error/unconfirmed", "running/pending"}},
		"changed items":                 {edited, []Run{record(StatusError, 4, ChangeOK), done}, 3, []string{"ok/ok", "error/ok"}},
		"fewer items":                   {items[2:], []Run{done}, 1, []string{"ok/ok"}},
		"changed items without the ID":  {edited, []Run{noID}, 0, nil},
		"changed items, prompt missing": {edited[:2], []Run{done}, 0, nil},
	} {
		first, earlier, err := Resume(c.items, c.runs)
		if (err != nil) != (c.first == 0) || first != c.first || len(earlier) != len(c.earlier) {
			t.Errorf("%s: first = %d, earlier = %+v, err = %v", name, first, earlier, err)
			continue
		}
		for i, want := range c.earlier {
			if earlier[i].Tool != want {
				t.Errorf("%s: earlier[%d] = %s, want %s", name, i, earlier[i].Tool, want)
			}
		}
	}
}

func TestResumeAfterRecordsWithoutTheModel(t *testing.T) {
	conv := Conversation{Items: []conversation.Item{
		{Prompt: 1, Kind: conversation.KindPrompt, ID: "p1", Text: "a"},
		{Prompt: 1, Kind: conversation.KindAssistant, Text: "b"},
	}}
	skipped, err := Skipped(conv, "이유")
	if err != nil {
		t.Fatal(err)
	}
	failed, err := Failed(conv, errRewritten)
	if err != nil {
		t.Fatal(err)
	}
	items := append(conv.Items, conversation.Item{Prompt: 2, Kind: conversation.KindPrompt, ID: "p2", Text: "c"})
	if first, earlier, err := Resume(items, []Run{failed, skipped}); err != nil || first != 3 || len(earlier) != 0 {
		t.Errorf("first = %d, earlier = %v, err = %v", first, earlier, err)
	}
	if md := skipped.Markdown(conv.Items); !strings.Contains(md, "다음 정제를 시작할 항목: 3") {
		t.Errorf("report = %s", md)
	}
	if md := failed.Markdown(conv.Items); !strings.Contains(md, errRewritten.Error()) {
		t.Errorf("report = %s", md)
	}
}
