package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/conversation"
)

func writeTranscript(t *testing.T, name string, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func checkConversation(t *testing.T, harness conversation.Harness, path string, want []conversation.Item) {
	t.Helper()
	got, err := extractConversation(harness, path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Items, want) {
		t.Errorf("items differ\n got: %+v\nwant: %+v", got.Items, want)
	}
}

func TestExtractClaudeConversation(t *testing.T) {
	path := writeTranscript(t, "s.jsonl",
		`{"type":"user","uuid":"m0","timestamp":"t0","isMeta":true,"message":{"content":[{"type":"text","text":"skill body"}]}}`,
		`{"type":"user","uuid":"u1","timestamp":"t2","message":{"content":"배포 <하자>"}}`,
		`{"type":"attachment","attachment":{"type":"hook_additional_context","content":["injected"]}}`,
		`{"type":"assistant","timestamp":"t1","message":{"content":[{"type":"thinking","thinking":"hidden"}]}}`,
		`{"type":"assistant","timestamp":"t3","message":{"content":[{"type":"text","text":"확인합니다"}]}}`,
		`{"type":"assistant","timestamp":"t4","message":{"content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"user","timestamp":"t5","toolUseResult":{"stdout":"copy"},"message":{"content":[{"type":"tool_result","tool_use_id":"c1","content":"a.go"}]}}`,
		`{"type":"user","timestamp":"t6","message":{"content":[{"type":"tool_result","tool_use_id":"c2","content":[{"type":"text","text":"shot"},{"type":"image","source":{"data":"AAAA"}}]}]}}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"side"}]}}`,
		`{"type":"queue-operation","operation":"enqueue","timestamp":"t7","content":"그리고"}`,
		`{"type":"queue-operation","operation":"remove","timestamp":"t7","content":"그리고"}`,
		`{"type":"user","isMeta":true,"timestamp":"t8","message":{"content":"Another Claude session sent a message:\n<cross-session-message from=\"agy\">리뷰</cross-session-message>\n\nnot typed by your user"}}`,
		`{"type":"user","timestamp":"t9","message":{"content":"<task-notification>done</task-notification>"}}`,
		`{"type":"user","timestamp":"t10","message":{"content":"<bash-stdout>signed out</bash-stdout><bash-stderr></bash-stderr>"}}`,
		`{"type":"user","timestamp":"t11","message":{"content":"<command-name>/compact</command-name>"}}`,
		`{"type":"user","timestamp":"t12","isCompactSummary":true,"message":{"content":"summary"}}`,
		`{"type":"user","uuid":"u3","timestamp":"t13","message":{"content":"half writ`,
	)
	checkConversation(t, conversation.Claude, path, []conversation.Item{
		{Prompt: 1, Kind: conversation.KindPrompt, Time: "t2", ID: "u1", Text: "배포 <하자>"},
		{Prompt: 1, Kind: conversation.KindAssistant, Time: "t3", Text: "확인합니다"},
		{Prompt: 1, Kind: conversation.KindToolCall, Time: "t4", Tool: "Bash", CallID: "c1", Text: `{"command":"ls"}`},
		{Prompt: 1, Kind: conversation.KindToolResult, Time: "t5", CallID: "c1", Text: "a.go"},
		{Prompt: 1, Kind: conversation.KindToolResult, Time: "t6", CallID: "c2", Text: "shot\n[image]"},
		{Prompt: 2, Kind: conversation.KindPrompt, Time: "t7", ID: "t7", Text: "그리고"},
		{Prompt: 2, Kind: conversation.KindMessage, Time: "t8", Text: "<cross-session-message from=\"agy\">리뷰</cross-session-message>\n\nnot typed by your user"},
		{Prompt: 2, Kind: conversation.KindNotice, Time: "t9", Text: "<task-notification>done</task-notification>"},
		{Prompt: 2, Kind: conversation.KindShell, Time: "t10", Text: "<bash-stdout>signed out</bash-stdout><bash-stderr></bash-stderr>"},
	})
}

func TestExtractCodexConversation(t *testing.T) {
	path := writeTranscript(t, "rollout.jsonl",
		`{"type":"session_meta","timestamp":"t0","payload":{"id":"s1","cwd":"C:/repo"}}`,
		`{"type":"event_msg","timestamp":"t1","payload":{"type":"task_started","turn_attribution":{"turn_trigger":"user"}}}`,
		`{"type":"response_item","timestamp":"t1","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions"}]}}`,
		`{"type":"event_msg","timestamp":"t2","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"p1","content":[{"type":"text","text":"고쳐줘"}]}}}`,
		`{"type":"event_msg","timestamp":"t3","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"type":"Text","text":"봅니다"}]}}}`,
		`{"type":"response_item","timestamp":"t4","payload":{"type":"custom_tool_call","call_id":"c1","name":"exec","input":"run()"}}`,
		`{"type":"response_item","timestamp":"t5","payload":{"type":"custom_tool_call_output","call_id":"c1","output":[{"type":"input_text","text":"ok"},{"type":"input_text","text":"done"}]}}`,
		`{"type":"response_item","timestamp":"t6","payload":{"type":"function_call","call_id":"c2","name":"wait","arguments":"{}"}}`,
		`{"type":"response_item","timestamp":"t7","payload":{"type":"function_call_output","call_id":"c2","output":"end"}}`,
		`{"type":"event_msg","timestamp":"t7","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"p1b","content":[{"type":"text","text":"테스트도"}]}}}`,
		`{"type":"event_msg","timestamp":"t8","payload":{"type":"task_started","turn_attribution":{"turn_trigger":"queue"}}}`,
		`{"type":"event_msg","timestamp":"t9","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"p2","content":[{"type":"text","text":"peer review"}]}}}`,
	)
	checkConversation(t, conversation.Codex, path, []conversation.Item{
		{Prompt: 1, Kind: conversation.KindPrompt, Time: "t1", ID: "p1", Text: "고쳐줘"},
		{Prompt: 1, Kind: conversation.KindAssistant, Time: "t3", Text: "봅니다"},
		{Prompt: 1, Kind: conversation.KindToolCall, Time: "t4", Tool: "exec", CallID: "c1", Text: "run()"},
		{Prompt: 1, Kind: conversation.KindToolResult, Time: "t5", CallID: "c1", Text: "ok\ndone"},
		{Prompt: 1, Kind: conversation.KindToolCall, Time: "t6", Tool: "wait", CallID: "c2", Text: "{}"},
		{Prompt: 1, Kind: conversation.KindToolResult, Time: "t7", CallID: "c2", Text: "end"},
		{Prompt: 2, Kind: conversation.KindPrompt, Time: "t7", ID: "p1b", Text: "테스트도"},
		{Prompt: 2, Kind: conversation.KindMessage, Time: "t9", Text: "peer review"},
	})

	for name, line := range map[string]string{
		"child thread": `{"type":"session_meta","payload":{"id":"s2","parent_thread_id":"s1"}}`,
		"guardian":     `{"type":"event_msg","payload":{"type":"task_started","turn_attribution":{"turn_trigger":"guardian_review"}}}`,
	} {
		if _, err := extractConversation(conversation.Codex, writeTranscript(t, "rollout.jsonl", line)); !errors.Is(err, errSubagentTranscript) {
			t.Errorf("%s: err = %v, want errSubagentTranscript", name, err)
		}
	}
}

func TestExtractAgyConversationReadsTheFullTranscript(t *testing.T) {
	full := writeTranscript(t, "transcript_full.jsonl",
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"t0","content":"<USER_REQUEST>\n리뷰해줘\n</USER_REQUEST>\n<ADDITIONAL_METADATA>x</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"source":"SYSTEM_SDK","type":"SYSTEM_MESSAGE","created_at":"t1","content":"<SYSTEM_MESSAGE>injected [Message]</SYSTEM_MESSAGE>"}`,
		`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"t2","thinking":"hidden","content":"읽습니다","tool_calls":[{"name":"read_file","args":{"Path":"a.go"}}]}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","created_at":"t3","content":"package a"}`,
		`{"step_index":4,"source":"MODEL","type":"GENERIC","created_at":"t4","content":"","error":"not found"}`,
		`{"step_index":5,"source":"SYSTEM","type":"SYSTEM_MESSAGE","created_at":"t5","content":"The following is a <SYSTEM_MESSAGE>\n[Message] sender=x 답장\n</SYSTEM_MESSAGE>"}`,
		`{"step_index":6,"source":"SYSTEM","type":"CHECKPOINT","created_at":"t6","content":"summary"}`,
	)
	checkConversation(t, conversation.Agy, filepath.Join(filepath.Dir(full), "transcript.jsonl"), []conversation.Item{
		{Prompt: 1, Kind: conversation.KindPrompt, Time: "t0", ID: "0", Text: "리뷰해줘"},
		{Prompt: 1, Kind: conversation.KindAssistant, Time: "t2", Text: "읽습니다"},
		{Prompt: 1, Kind: conversation.KindToolCall, Time: "t2", Tool: "read_file", Text: `{"Path":"a.go"}`},
		{Prompt: 1, Kind: conversation.KindToolResult, Time: "t3", Text: "package a"},
		{Prompt: 1, Kind: conversation.KindToolResult, Time: "t4", Text: "not found"},
		{Prompt: 1, Kind: conversation.KindMessage, Time: "t5", Text: "[Message] sender=x 답장"},
	})
}
