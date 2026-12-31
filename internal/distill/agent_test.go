package distill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

type fakeMemory struct {
	calls   []string
	deleted bool
}

func (f *fakeMemory) ListMemoryTools(context.Context) ([]remote.MemoryTool, error) {
	schema := json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"}},"required":["key"]}`)
	return []remote.MemoryTool{
		{Name: "statement_get", InputSchema: schema, ReadOnly: true},
		{Name: "statement_delete", InputSchema: schema},
		{Name: "instruction_get", InputSchema: schema, ReadOnly: true},
		{Name: "instruction_delete", InputSchema: schema},
	}, nil
}

func (f *fakeMemory) CallMemoryTool(_ context.Context, tool string, input any) (remote.MemoryResult, error) {
	raw, err := json.Marshal(input)
	f.calls = append(f.calls, tool)
	switch {
	case err != nil:
		return remote.MemoryResult{}, err
	case tool == "graph_query" && f.deleted:
		return remote.MemoryResult{}, nil
	case tool == "graph_query":
		return remote.MemoryResult{Text: `{"title":"T","description":"D","occurredAt":"","body":"B","hubs":["app"]}`}, nil
	case string(raw) == `{"key":"setup"}`:
		return remote.MemoryResult{}, fmt.Errorf("%w: bad key", remote.ErrSetup)
	case tool == "statement_delete":
		f.deleted = true
		return remote.MemoryResult{Text: "deleted statement \"s1\"\n"}, nil
	}
	return remote.MemoryResult{}, errors.New("statement not found")
}

type reply struct{ namespace, name, arguments, text string }

// respondWith answers each request with the next reply and keeps the requests.
func respondWith(t *testing.T, requests *[]siwc.ResponsesRequest, replies ...reply) Responder {
	return func(_ context.Context, req siwc.ResponsesRequest) (siwc.ResponsesResult, int, error) {
		if len(*requests) >= len(replies) {
			t.Fatal("too many requests")
		}
		r := replies[len(*requests)]
		*requests = append(*requests, req)
		res := siwc.ResponsesResult{Text: r.text, Usage: siwc.ResponsesUsage{InputTokens: 1_000, CachedTokens: 600, CacheWriteTokens: 100, OutputTokens: 10}}
		if r.name != "" {
			raw, err := json.Marshal(map[string]string{"type": "function_call", "call_id": "c", "namespace": r.namespace, "name": r.name, "arguments": r.arguments})
			if err != nil {
				t.Fatal(err)
			}
			var item siwc.OutputItem
			if err := json.Unmarshal(raw, &item); err != nil {
				t.Fatal(err)
			}
			res.Output = []siwc.OutputItem{item}
		}
		return res, 0, nil
	}
}

func runDistill(t *testing.T, replies ...reply) (Run, []siwc.ResponsesRequest, *fakeMemory, error) {
	t.Helper()
	var saved Run
	var requests []siwc.ResponsesRequest
	memory := &fakeMemory{}
	d := &Distiller{Memory: memory, Respond: respondWith(t, &requests, replies...), Model: "gpt-6.2-sol", Effort: "high",
		Save: func(r Run) error { saved = r; return nil }}
	err := d.Distill(t.Context(), Conversation{Harness: conversation.Claude, SessionID: "s", Items: testItems()[:5]}, 4, nil)
	return saved, requests, memory, err
}

func TestDistillChecksAndRecordsToolCalls(t *testing.T) {
	run, requests, memory, err := runDistill(t,
		reply{memoryNamespace, "statement_delete", `{"key":"s1","evidencePrompts":[2]}`, ""},
		reply{memoryNamespace, "statement_delete", `{"key":"s1","reason":"r","evidencePrompts":[1]}`, ""},
		reply{memoryNamespace, "statement_delete", `{"key":"s1","reason":"r","evidencePrompts":[2,1,2]}`, ""},
		reply{memoryNamespace, "instruction_delete", `{"key":"i1","reason":"r","evidencePrompts":[2]}`, ""},
		reply{memoryNamespace, "statement_get", `{"key":`, ""},
		reply{conversationNamespace, "read", `{"firstItem":6}`, ""},
		reply{text: "보고"},
	)
	if err != nil {
		t.Fatal(err)
	}
	wantErrors := []string{"reason cannot be empty", "at least one prompt of the section", "", "unknown tool", "invalid arguments", "between 1 and 5"}
	for i, want := range wantErrors {
		if got := run.ToolCalls[i].Error; (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("tool call %d: error %q, want %q", i+1, got, want)
		}
	}
	changes := run.Changes()
	if len(changes) != 1 || changes[0].Before.Title != "T" || changes[0].After != nil || changes[0].Reason != "r" || !slices.Equal(changes[0].EvidencePrompts, []int{1, 2}) {
		t.Errorf("changes = %+v", changes)
	}
	if strings.Join(memory.calls, " ") != "graph_query statement_delete graph_query" {
		t.Errorf("server calls = %v", memory.calls)
	}
	if run.Status != StatusOK || run.Report != "보고" || run.FinishedAt == nil {
		t.Errorf("run = %+v", run)
	}
	// 300 ordinary, 600 cached, 100 written, and 10 output tokens in 7 calls.
	if want := 7 * (300*2 + 600*0.10 + 100*2.5 + 10*10) / 1e6; run.CostUSD < want*0.999 || run.CostUSD > want*1.001 {
		t.Errorf("cost = %v, want %v", run.CostUSD, want)
	}
	if last := requests[6]; last.SessionID == "" || last.SessionID != requests[0].SessionID || len(last.Input) != 2+6*2 {
		t.Errorf("last request has session %q and %d items", last.SessionID, len(last.Input))
	}
	var tools []string
	for _, f := range requests[0].Tools[1].Functions {
		tools = append(tools, f.Name)
		if needsReason := strings.Contains(string(f.Parameters), `"required":["key","reason","evidencePrompts"]`); needsReason != (f.Name == "statement_delete") {
			t.Errorf("schema of %s: %s", f.Name, f.Parameters)
		}
	}
	if strings.Join(tools, " ") != "statement_get statement_delete instruction_get" {
		t.Errorf("tools = %v", tools)
	}
	if md := run.Markdown(testItems()); !strings.Contains(md, `프롬프트 2 "second"`) || !strings.Contains(md, "삭제한 내용") {
		t.Errorf("report:\n%s", md)
	}
}

func TestDistillFailuresAreRecorded(t *testing.T) {
	run, _, _, err := runDistill(t, reply{memoryNamespace, "statement_get", `{"key":"setup"}`, ""})
	if !errors.Is(err, remote.ErrSetup) || run.Status != StatusError || run.Error == "" || len(run.ToolCalls) != 1 {
		t.Errorf("err = %v, run = %+v", err, run)
	}
	if run, _, _, err := runDistill(t, reply{}); err == nil || run.Status != StatusError {
		t.Errorf("an empty answer was accepted: %+v", run)
	}
	endless := make([]reply, maxModelCalls)
	for i := range endless {
		endless[i] = reply{conversationNamespace, "search", `{"text":"x"}`, ""}
	}
	if run, _, _, err := runDistill(t, endless...); err == nil || len(run.ModelCalls) != maxModelCalls {
		t.Errorf("err = %v after %d calls", err, len(run.ModelCalls))
	}
}

func TestFailedModelCallIsRecorded(t *testing.T) {
	var saved Run
	d := &Distiller{Memory: &fakeMemory{}, Save: func(r Run) error { saved = r; return nil },
		Respond: func(context.Context, siwc.ResponsesRequest) (siwc.ResponsesResult, int, error) {
			return siwc.ResponsesResult{}, 2, errors.New("HTTP 503")
		}}
	err := d.Distill(t.Context(), Conversation{Items: testItems()}, 1, nil)
	if err == nil || saved.Status != StatusError || len(saved.ModelCalls) != 1 || saved.ModelCalls[0].Retries != 2 || saved.ModelCalls[0].Error != "HTTP 503" {
		t.Errorf("err = %v, run = %+v", err, saved)
	}
}

func TestReportShowsOnlyChangedFields(t *testing.T) {
	run := Run{Model: "gpt-6.2-sol", ToolCalls: []ToolCall{{Change: &Change{Tool: "statement_edit",
		Before: &Snapshot{Title: "same title", Body: "kept\nold ~~~ body\nkept too"}, After: &Snapshot{Title: "same title", Body: "kept\nnew body\nkept too\nadded"}}}}}
	_, details, _ := strings.Cut(run.Markdown(nil), "- 이유")
	if strings.Contains(details, "same title") || !strings.Contains(details, "~~~~diff\n-old ~~~ body\n+new body\n+added\n~~~~") {
		t.Errorf("report:\n%s", details)
	}
}
