package main

import (
	"strings"
	"testing"
)

func TestViewTurnAlignmentCancelledPromptGap(t *testing.T) {
	b := newViewStateBuilder()

	// Transcript has two user prompts; a cancelled prompt between them incremented
	// the hook turn counter to 2 and was killed before writing a hook log.
	trLines := []string{
		`{"type":"user","timestamp":"2026-12-05T10:00:00Z","cwd":"C:\\Git\\repo","message":{"content":"first prompt"}}`,
		`{"type":"assistant","timestamp":"2026-12-05T10:00:05Z","message":{"id":"m1","model":"claude-opus-5-5","usage":{"input_tokens":100,"output_tokens":50}}}`,
		`{"type":"user","timestamp":"2026-12-05T10:02:00Z","message":{"content":"second prompt"}}`,
		`{"type":"attachment","uuid":"att-up-2","timestamp":"2026-12-05T10:02:00.200Z","attachment":{"type":"hook_additional_context","hookEvent":"UserPromptSubmit","content":["recalled for turn 3"]}}`,
		`{"type":"assistant","timestamp":"2026-12-05T10:02:05Z","message":{"id":"m2","model":"claude-opus-5-5","usage":{"input_tokens":200,"output_tokens":80}}}`,
	}
	for _, line := range trLines {
		b.ingestTranscriptLine(line)
	}

	logLines := []string{
		`{"ts":"2026-12-05T10:00:00.500Z","event":"claude-user-prompt","turn":1,"status":"ok","durationMs":10}`,
		`{"ts":"2026-12-05T10:02:00.500Z","event":"claude-user-prompt","turn":3,"status":"ok","matchedKeys":["statement:s3"],"judgeKept":["statement:s3"],"durationMs":20}`,
	}
	for _, line := range logLines {
		b.ingestHookLogLine(line)
	}

	snap := buildSnapshot(b, "sess-gap", "")
	if len(snap.Turns) != 2 {
		t.Fatalf("turns = %d, want 2: %+v", len(snap.Turns), snap.Turns)
	}

	// Turns are ordered newest-first: turn 3 then turn 1.
	t3 := snap.Turns[0]
	if t3.Turn != 3 || t3.Text != "second prompt" {
		t.Fatalf("first group = %+v, want turn=3 text=second prompt", t3)
	}
	var gotMain, gotInject bool
	for _, it := range t3.Items {
		if it.Category == "main" && it.Tokens != nil && it.Tokens.Input == 200 {
			gotMain = true
		}
		if it.Badge == "inject" && it.InjectID == "att-up-2" && strings.Contains(it.Message, "statement:s3") {
			gotInject = true
		}
	}
	if !gotMain || !gotInject {
		t.Fatalf("turn 3 missing expected rows (main=%v, inject=%v): %+v", gotMain, gotInject, t3.Items)
	}

	t1 := snap.Turns[1]
	if t1.Turn != 1 || t1.Text != "first prompt" {
		t.Fatalf("second group = %+v, want turn=1 text=first prompt", t1)
	}
}

func TestViewTurnAlignmentQueuedPromptUsesEnqueueTime(t *testing.T) {
	b := newViewStateBuilder()

	// A prompt typed mid-turn runs UserPromptSubmit before it is enqueued, then
	// waits in the queue. Its transcript entry carries the later dequeue time,
	// in either the old remove form or the newer enqueue/dequeue + user form.
	trLines := []string{
		`{"type":"user","timestamp":"2026-12-05T10:00:00Z","cwd":"C:\\Git\\repo","message":{"content":"first prompt"}}`,
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-05T10:00:30.300Z","content":"queued old form"}`,
		`{"type":"queue-operation","operation":"remove","timestamp":"2026-12-05T10:00:35Z","content":"queued old form"}`,
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-05T10:01:00.300Z","content":"queued new form"}`,
		`{"type":"queue-operation","operation":"dequeue","timestamp":"2026-12-05T10:01:05Z"}`,
		`{"type":"user","timestamp":"2026-12-05T10:01:05Z","message":{"content":"queued new form"}}`,
		`{"type":"user","timestamp":"2026-12-05T10:02:00Z","message":{"content":"last prompt"}}`,
	}
	for _, line := range trLines {
		b.ingestTranscriptLine(line)
	}
	logLines := []string{
		`{"ts":"2026-12-05T10:00:05Z","event":"claude-user-prompt","turn":1,"status":"ok","durationMs":10}`,
		`{"ts":"2026-12-05T10:00:30Z","event":"claude-user-prompt","turn":2,"status":"ok","durationMs":10}`,
		`{"ts":"2026-12-05T10:01:00Z","event":"claude-user-prompt","turn":3,"status":"ok","durationMs":10}`,
		`{"ts":"2026-12-05T10:02:05Z","event":"claude-user-prompt","turn":4,"status":"ok","durationMs":10}`,
	}
	for _, line := range logLines {
		b.ingestHookLogLine(line)
	}

	snap := buildSnapshot(b, "sess-queued", "")
	want := map[int]struct{ text, kind, hookTS string }{
		1: {"first prompt", "user", "2026-12-05T10:00:05Z"},
		2: {"queued old form", "queued", "2026-12-05T10:00:30Z"},
		3: {"queued new form", "queued", "2026-12-05T10:01:00Z"},
		4: {"last prompt", "user", "2026-12-05T10:02:05Z"},
	}
	if len(snap.Turns) != len(want) {
		t.Fatalf("turns = %d, want %d: %+v", len(snap.Turns), len(want), snap.Turns)
	}
	for _, g := range snap.Turns {
		w, ok := want[g.Turn]
		if !ok || g.Text != w.text || g.Kind != w.kind {
			t.Fatalf("turn %d = (%q, %q), want %+v", g.Turn, g.Text, g.Kind, w)
		}
		var hooks []string
		for _, it := range g.Items {
			if it.Event == "claude-user-prompt" {
				hooks = append(hooks, it.Timestamp)
			}
		}
		if len(hooks) != 1 || hooks[0] != w.hookTS {
			t.Fatalf("turn %d hook rows = %v, want [%s]", g.Turn, hooks, w.hookTS)
		}
	}
}

func TestViewTurnAlignmentQueuedDuplicateTextAndNonUserEnqueue(t *testing.T) {
	b := newViewStateBuilder()

	trLines := []string{
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-05T10:00:00Z","content":"<cross-session-message from=\"peer\">ping</cross-session-message>"}`,
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-05T10:00:10.200Z","content":"continue"}`,
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-05T10:00:20.200Z","content":"continue"}`,
		`{"type":"queue-operation","operation":"dequeue","timestamp":"2026-12-05T10:00:15Z"}`,
		`{"type":"user","timestamp":"2026-12-05T10:00:15Z","message":{"content":"continue"}}`,
		`{"type":"queue-operation","operation":"dequeue","timestamp":"2026-12-05T10:00:25Z"}`,
		`{"type":"user","timestamp":"2026-12-05T10:00:25Z","message":{"content":"continue"}}`,
	}
	for _, line := range trLines {
		b.ingestTranscriptLine(line)
	}
	if len(b.pendingEnqueues) != 0 {
		t.Fatalf("pendingEnqueues leaked entries: %+v", b.pendingEnqueues)
	}

	logLines := []string{
		`{"ts":"2026-12-05T10:00:10Z","event":"claude-user-prompt","turn":1,"status":"ok","durationMs":10}`,
		`{"ts":"2026-12-05T10:00:20Z","event":"claude-user-prompt","turn":2,"status":"ok","durationMs":10}`,
	}
	for _, line := range logLines {
		b.ingestHookLogLine(line)
	}

	snap := buildSnapshot(b, "sess-queued-dup", "")
	if len(snap.Turns) != 2 {
		t.Fatalf("turns = %d, want 2: %+v", len(snap.Turns), snap.Turns)
	}
	wantHook := map[int]string{
		1: "2026-12-05T10:00:10Z",
		2: "2026-12-05T10:00:20Z",
	}
	for _, g := range snap.Turns {
		if g.Kind != "queued" || g.Text != "continue" {
			t.Fatalf("turn %d = (%q, %q), want (continue, queued)", g.Turn, g.Text, g.Kind)
		}
		var hooks []string
		for _, it := range g.Items {
			if it.Event == "claude-user-prompt" {
				hooks = append(hooks, it.Timestamp)
			}
		}
		if len(hooks) != 1 || hooks[0] != wantHook[g.Turn] {
			t.Fatalf("turn %d hooks = %v, want [%s]", g.Turn, hooks, wantHook[g.Turn])
		}
	}
}

func TestViewTurnAlignmentSkipsCancelledPromptLog(t *testing.T) {
	b := newViewStateBuilder()

	// Cancelled prompt at 10:01:00 did write a hook log (turn 2) before being cancelled,
	// so its log timestamp is more than 1 s before the second transcript prompt at 10:02:00.
	trLines := []string{
		`{"type":"user","timestamp":"2026-12-05T10:00:00Z","cwd":"C:\\Git\\repo","message":{"content":"first prompt"}}`,
		`{"type":"user","timestamp":"2026-12-05T10:02:00Z","message":{"content":"second prompt"}}`,
		`{"type":"assistant","timestamp":"2026-12-05T10:02:05Z","message":{"id":"m2","model":"claude-opus-5-5","usage":{"input_tokens":300,"output_tokens":90}}}`,
	}
	for _, line := range trLines {
		b.ingestTranscriptLine(line)
	}

	logLines := []string{
		`{"ts":"2026-12-05T10:00:00.400Z","event":"claude-user-prompt","turn":1,"status":"ok","durationMs":10}`,
		`{"ts":"2026-12-05T10:01:00.400Z","event":"claude-user-prompt","turn":2,"status":"ok","durationMs":12}`,
		`{"ts":"2026-12-05T10:02:00.400Z","event":"claude-user-prompt","turn":3,"status":"ok","durationMs":15}`,
	}
	for _, line := range logLines {
		b.ingestHookLogLine(line)
	}

	snap := buildSnapshot(b, "sess-cancelled-log", "")
	if len(snap.Turns) != 2 {
		t.Fatalf("turns = %d, want 2: %+v", len(snap.Turns), snap.Turns)
	}

	byTurn := make(map[int]viewTurnGroup)
	for _, g := range snap.Turns {
		byTurn[g.Turn] = g
	}

	t3, ok := byTurn[3]
	if !ok || t3.Text != "second prompt" {
		t.Fatalf("turn 3 = %+v, want second prompt", t3)
	}
	var t3Main bool
	for _, it := range t3.Items {
		if it.Category == "main" && it.Tokens != nil && it.Tokens.Input == 300 {
			t3Main = true
		}
	}
	if !t3Main {
		t.Fatalf("turn 3 missing main row: %+v", t3.Items)
	}

	// Cancelled turn 2's hook row attaches to the nearest lower prompt turn (turn 1).
	t1 := byTurn[1]
	hookRows := 0
	for _, it := range t1.Items {
		if it.Event == "claude-user-prompt" {
			hookRows++
		}
	}
	if hookRows != 2 {
		t.Fatalf("turn 1 hook rows = %d, want 2 (turn 1 + cancelled turn 2): %+v", hookRows, t1.Items)
	}
}

func TestViewTurnAlignmentOldPeerPromptLogsAttachToPreviousTurn(t *testing.T) {
	b := newViewStateBuilder()

	trLines := []string{
		`{"type":"user","timestamp":"2026-12-05T10:00:00Z","cwd":"C:\\Git\\repo","message":{"content":"first prompt"}}`,
		`{"type":"user","timestamp":"2026-12-05T10:01:00Z","isMeta":true,"message":{"content":"Another Claude session sent a message:\n<cross-session-message from=\"peer\">reply-1.md</cross-session-message>"}}`,
		`{"type":"user","timestamp":"2026-12-05T10:02:00Z","message":{"content":"second prompt"}}`,
	}
	for _, line := range trLines {
		b.ingestTranscriptLine(line)
	}

	logLines := []string{
		`{"ts":"2026-12-05T10:00:00.300Z","event":"claude-user-prompt","turn":1,"status":"ok","durationMs":10}`,
		`{"ts":"2026-12-05T10:01:00.100Z","event":"claude-user-prompt","turn":2,"status":"skipped","reason":"peer_prompt","durationMs":1}`,
		`{"ts":"2026-12-05T10:01:02.100Z","event":"claude-user-prompt","turn":2,"status":"skipped","reason":"task_notification","durationMs":1}`,
		`{"ts":"2026-12-05T10:01:05.000Z","event":"claude-post-tool-use","turn":2,"status":"ok","toolName":"Read","matchedKeys":["statement:s2"],"durationMs":5}`,
		`{"ts":"2026-12-05T10:02:00.300Z","event":"claude-user-prompt","turn":3,"status":"skipped","reason":"short_prompt","durationMs":1}`,
	}
	for _, line := range logLines {
		b.ingestHookLogLine(line)
	}

	snap := buildSnapshot(b, "sess-old-peer", "")
	if len(snap.Turns) != 2 {
		t.Fatalf("turns = %d, want 2 (turns 3 and 1): %+v", len(snap.Turns), snap.Turns)
	}

	byTurn := make(map[int]viewTurnGroup)
	for _, g := range snap.Turns {
		byTurn[g.Turn] = g
	}
	if byTurn[3].Text != "second prompt" {
		t.Fatalf("turn 3 = %+v, want second prompt", byTurn[3])
	}

	var gotShortPromptSkip bool
	for _, it := range byTurn[3].Items {
		if it.Event == "claude-user-prompt" && strings.Contains(it.Message, "short_prompt") {
			gotShortPromptSkip = true
		}
	}
	if !gotShortPromptSkip {
		t.Fatalf("turn 3 missing short_prompt skipped row: %+v", byTurn[3].Items)
	}

	var gotPostToolInject bool
	for _, g := range snap.Turns {
		for _, it := range g.Items {
			if it.Event == "claude-user-prompt" && (strings.Contains(it.Message, "peer_prompt") || strings.Contains(it.Message, "task_notification")) {
				t.Fatalf("non-user skipped prompt row must be hidden, got %+v in turn %d", it, g.Turn)
			}
		}
	}
	for _, it := range byTurn[1].Items {
		if it.Badge == "inject" && strings.Contains(it.Message, "statement:s2") {
			gotPostToolInject = true
		}
	}
	if !gotPostToolInject {
		t.Fatalf("turn 1 missing attached peer-turn PostToolUse row: %+v", byTurn[1].Items)
	}
}

func TestViewTurnAlignmentFallbackWithoutLogsAndPrePromptRows(t *testing.T) {
	b := newViewStateBuilder()

	trLines := []string{
		`{"type":"user","timestamp":"2026-12-05T10:00:00Z","cwd":"C:\\Git\\repo","message":{"content":"first prompt"}}`,
		`{"type":"user","timestamp":"2026-12-05T10:01:00Z","message":{"content":"second prompt"}}`,
	}
	for _, line := range trLines {
		b.ingestTranscriptLine(line)
	}

	// Hook log before first prompt (turn 1 cancelled) + memory_disabled (turn 0) +
	// first prompt mapped to turn 2, second prompt has no log yet -> fallback 3.
	logLines := []string{
		`{"ts":"2026-12-05T09:59:00Z","event":"claude-user-prompt","turn":1,"status":"ok","durationMs":10}`,
		`{"ts":"2026-12-05T10:00:00.200Z","event":"claude-user-prompt","turn":2,"status":"ok","durationMs":10}`,
		`{"ts":"2026-12-05T10:01:00.100Z","event":"claude-user-prompt","turn":0,"status":"skipped","reason":"memory_disabled","durationMs":1}`,
	}
	for _, line := range logLines {
		b.ingestHookLogLine(line)
	}

	snap := buildSnapshot(b, "sess-fallback", "")
	byTurn := make(map[int]viewTurnGroup)
	for _, g := range snap.Turns {
		byTurn[g.Turn] = g
	}
	if byTurn[2].Text != "first prompt" {
		t.Fatalf("turn 2 = %+v, want first prompt", byTurn[2])
	}
	if byTurn[3].Text != "second prompt" {
		t.Fatalf("turn 3 = %+v, want second prompt", byTurn[3])
	}
	// Turn 1 (before first mapped prompt turn 2) and turn 0 stay at turn 0.
	if len(byTurn[0].Items) != 2 {
		t.Fatalf("turn 0 items = %d, want 2: %+v", len(byTurn[0].Items), byTurn[0].Items)
	}
}
