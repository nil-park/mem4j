package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func codexLine(t *testing.T, typ, ts string, payload map[string]any) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"type": typ, "timestamp": ts, "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func codexTaskStarted(t *testing.T, ts, trigger string) string {
	payload := map[string]any{"type": "task_started"}
	if trigger != "" {
		payload["turn_attribution"] = map[string]any{"turn_trigger": trigger}
	}
	return codexLine(t, "event_msg", ts, payload)
}

func codexUserMessage(t *testing.T, ts, text string) string {
	return codexLine(t, "event_msg", ts, map[string]any{"type": "item_completed", "item": map[string]any{
		"type": "UserMessage", "content": []any{map[string]any{"type": "text", "text": text}},
	}})
}

func codexDeveloper(t *testing.T, ts, id, text string) string {
	return codexLine(t, "response_item", ts, map[string]any{"type": "message", "role": "developer", "id": id,
		"content": []any{map[string]any{"type": "input_text", "text": text}}})
}

func codexUsage(t *testing.T, ts, responseID, model string, in, cached, out, reasoning int) string {
	payload := map[string]any{"response_id": responseID, "usage": map[string]any{
		"input_tokens": in, "cached_input_tokens": cached, "cache_write_input_tokens": 0,
		"output_tokens": out, "reasoning_output_tokens": reasoning, "total_tokens": in + out,
	}}
	if model != "" {
		payload["model"] = model
	}
	return codexLine(t, "token_usage_record", ts, payload)
}

func newCodexTestBuilder() *viewStateBuilder {
	return newBuilderForSession(resolvedViewSession{Harness: "codex"})
}

func ingestCodexLines(t *testing.T, b *viewStateBuilder, lines ...string) {
	t.Helper()
	for _, line := range lines {
		b.ingestCodexTranscriptLine(line)
	}
}

func TestViewCodexLegacySessionPromptsAndModelFallback(t *testing.T) {
	b := newCodexTestBuilder()
	ingestCodexLines(t, b,
		codexLine(t, "session_meta", "2026-09-08T15:00:00Z", map[string]any{"id": "legacy", "cwd": " C:/Git/repo "}),
		codexTaskStarted(t, "2026-09-08T15:00:01Z", ""),
		codexLine(t, "turn_context", "2026-09-08T15:00:01.100Z", map[string]any{"model": "gpt-6.2-sol"}),
		codexUserMessage(t, "2026-09-08T15:00:01.200Z", "legacy prompt"),
		codexUsage(t, "2026-09-08T15:00:03Z", "r1", "", 1000, 400, 100, 50),
	)
	snap := buildSnapshot(b, "legacy")
	if snap.CWD != "C:/Git/repo" || snap.Model != "gpt-6.2-sol" || snap.StartedAt != "2026-09-08T15:00:00Z" || snap.LastAt != "2026-09-08T15:00:03Z" {
		t.Fatalf("header = %+v", snap)
	}
	turn := findTurn(t, snap, 1)
	if turn.Text != "legacy prompt" || turn.Kind != "user" || turn.Timestamp != "2026-09-08T15:00:01Z" {
		t.Fatalf("prompt = %+v", turn)
	}
	main := turn.Items[0]
	if main.Tokens == nil || *main.Tokens != (viewTokens{Input: 600, CacheRead: 400, Output: 100}) {
		t.Fatalf("tokens = %+v", main.Tokens)
	}
	assertApproxUSD(t, "legacy cost", main.CostUSD, (600*2+400*0.10+100*10)/1e6)
}

func TestViewCodexTurnTriggersSteeringAndCompaction(t *testing.T) {
	b := newCodexTestBuilder()
	ingestCodexLines(t, b,
		codexLine(t, "turn_context", "2026-12-21T13:00:00Z", map[string]any{"model": "gpt-6.2-sol"}),
		codexTaskStarted(t, "2026-12-21T13:00:01Z", "user"),
		codexUserMessage(t, "2026-12-21T13:00:01.050Z", "first"),
		codexUsage(t, "2026-12-21T13:00:02Z", "r1", "gpt-6.2-sol", 100, 0, 10, 0),
		codexUsage(t, "2026-12-21T13:00:02Z", "r1", "gpt-6.2-sol", 100, 0, 10, 0),
		codexUserMessage(t, "2026-12-21T13:00:05Z", "steer"),
		codexUsage(t, "2026-12-21T13:00:06Z", "r2", "gpt-6.2-sol", 200, 0, 20, 0),
		codexTaskStarted(t, "2026-12-21T13:01:00Z", "queue"),
		codexUserMessage(t, "2026-12-21T13:01:00.050Z", "[Claude Code] peer"),
		codexUsage(t, "2026-12-21T13:01:01Z", "r3", "gpt-6.2-sol", 300, 0, 30, 0),
		codexTaskStarted(t, "2026-12-21T13:02:00Z", ""),
		codexLine(t, "compacted", "2026-12-21T13:02:01Z", map[string]any{"latest_token_usage_record": map[string]any{
			"response_id": "r4", "usage": map[string]any{"input_tokens": 999999, "output_tokens": 999},
		}}),
		codexLine(t, "event_msg", "2026-12-21T13:02:01.030Z", map[string]any{"type": "item_completed", "item": map[string]any{"type": "ContextCompaction"}}),
		codexUsage(t, "2026-12-21T13:02:01Z", "r4", "gpt-6.2-sol", 400, 0, 40, 0),
	)
	snap := buildSnapshot(b, "steer")
	if len(snap.Turns) != 2 {
		t.Fatalf("turns = %+v", snap.Turns)
	}
	first, second := findTurn(t, snap, 1), findTurn(t, snap, 2)
	if first.Text != "first" || first.Kind != "user" || first.Timestamp != "2026-12-21T13:00:01Z" {
		t.Fatalf("first = %+v", first)
	}
	if second.Text != "steer" || second.Kind != "queued" || second.Timestamp != "2026-12-21T13:00:05Z" {
		t.Fatalf("steer = %+v", second)
	}
	if got := messages(first.Items); strings.Join(got, "\n") != "main: in 100, out 10" {
		t.Fatalf("first items = %q", got)
	}
	if got := messages(second.Items); strings.Join(got, "\n") != "main: in 900, out 90\nhook: compaction checkpoint" {
		t.Fatalf("second items = %q", got)
	}
	if total := snap.Summary.Rows[len(snap.Summary.Rows)-1]; total.Tokens.Input != 1000 || total.Tokens.Output != 100 {
		t.Fatalf("total = %+v", total)
	}
}

func TestViewCodexResumeInjectionPairing(t *testing.T) {
	first := mem4jSessionContextHeader + "\nfirst body"
	resumed := mem4jSessionContextHeader + "\nresumed body"
	transcript := []string{
		codexLine(t, "session_meta", "2026-12-18T14:34:52.050Z", map[string]any{"id": "resume"}),
		codexTaskStarted(t, "2026-12-18T14:34:52.100Z", "user"),
		codexDeveloper(t, "2026-12-18T14:34:52.200Z", "msg_other", "<permissions instructions>"),
		codexDeveloper(t, "2026-12-18T14:34:52.444Z", "msg_a", first),
		codexUserMessage(t, "2026-12-18T14:34:52.500Z", "hello"),
		codexTaskStarted(t, "2026-12-18T15:04:15.100Z", "user"),
		codexDeveloper(t, "2026-12-18T15:04:15.340Z", "msg_b", resumed),
		codexUserMessage(t, "2026-12-18T15:04:15.358Z", "resumed"),
	}
	hooks := []string{
		`{"ts":"2026-12-18T14:34:52Z","event":"codex-session-start","status":"ok","activeScopes":["a","b"],"durationMs":1300}`,
		`{"ts":"2026-12-18T15:00:00Z","event":"codex-session-start","status":"skipped","reason":"no_scopes","durationMs":5}`,
		`{"ts":"2026-12-18T15:04:15Z","event":"codex-session-start","status":"ok","activeScopes":["a"],"durationMs":1200}`,
	}
	transcriptFirst, hooksFirst := newCodexTestBuilder(), newCodexTestBuilder()
	ingestCodexLines(t, transcriptFirst, transcript...)
	for _, line := range hooks {
		if !transcriptFirst.ingestHookLogLine(line) || !hooksFirst.ingestHookLogLine(line) {
			t.Fatalf("rejected %s", line)
		}
	}
	ingestCodexLines(t, hooksFirst, transcript...)

	snap := buildSnapshot(transcriptFirst, "resume")
	want := map[int][]string{
		1: {"hook: SessionStart hook skipped (no_scopes, 5ms)", "inject: SessionStart injected", "hook: SessionStart hook ok (scopes: 2, 1.3s)"},
		2: {"inject: SessionStart injected", "hook: SessionStart hook ok (scopes: 1, 1.2s)"},
	}
	for turn, msgs := range want {
		items := findTurn(t, snap, turn).Items
		if got := messages(items); strings.Join(got, "\n") != strings.Join(msgs, "\n") {
			t.Errorf("turn %d = %q, want %q", turn, got, msgs)
		}
	}
	for turn, id := range map[int]string{1: "msg_a", 2: "msg_b"} {
		items := findTurn(t, snap, turn).Items
		inject, hook := items[len(items)-2], items[len(items)-1]
		if inject.InjectID != id || inject.Timestamp != hook.Timestamp {
			t.Errorf("turn %d inject %+v, hook %+v", turn, inject, hook)
		}
	}
	if body, ok := transcriptFirst.injectBody("msg_b"); !ok || body != resumed {
		t.Fatalf("resumed body = %q", body)
	}
	if _, ok := transcriptFirst.injectBody("msg_other"); ok {
		t.Fatal("non-mem4j developer message recorded")
	}
	a, _ := json.Marshal(snap)
	b, _ := json.Marshal(buildSnapshot(hooksFirst, "resume"))
	if string(a) != string(b) {
		t.Fatalf("order dependent:\n%s\n%s", a, b)
	}
}

func TestViewCodexPromptRecallAlignment(t *testing.T) {
	body := mem4jPromptContextHeader + "\nrecalled memory"
	transcript := []string{
		codexTaskStarted(t, "2026-12-23T00:00:00.100Z", "user"),
		codexUserMessage(t, "2026-12-23T00:00:00.150Z", "first"),
		codexTaskStarted(t, "2026-12-23T00:00:01.100Z", "user"),
		codexUserMessage(t, "2026-12-23T00:00:01.150Z", "no matches"),
		codexTaskStarted(t, "2026-12-23T00:00:02.100Z", "queue"),
		codexUserMessage(t, "2026-12-23T00:00:02.150Z", "peer message"),
		codexDeveloper(t, "2026-12-23T00:00:02.200Z", "peer", body),
		codexTaskStarted(t, "2026-12-23T00:00:03.100Z", "user"),
		codexUserMessage(t, "2026-12-23T00:00:03.150Z", "with matches"),
		codexDeveloper(t, "2026-12-23T00:00:03.200Z", "match", body),
		codexUserMessage(t, "2026-12-23T00:00:03.800Z", "steering"),
		codexDeveloper(t, "2026-12-23T00:00:03.850Z", "steer", body),
	}
	logs := []string{
		`{"ts":"2026-12-23T00:00:01Z","event":"codex-user-prompt","turn":1,"promptOrdinal":2,"status":"ok","queryModel":"gpt-6.2-sol","queryTokens":{"input":2990,"cacheRead":5120,"output":33},"queryCostUsd":0.006822,"durationMs":30}`,
		`{"ts":"2026-12-23T00:00:02Z","event":"codex-user-prompt","turn":1,"status":"skipped","reason":"peer_prompt","durationMs":5}`,
		`{"ts":"2026-12-23T00:00:03Z","event":"codex-user-prompt","turn":2,"promptOrdinal":3,"status":"ok","queryModel":"gpt-6.2-sol","decisionModel":"gemini-decision-2","decisionKept":["statement:a"],"durationMs":30}`,
		`{"ts":"2026-12-23T00:00:03Z","event":"codex-user-prompt","turn":3,"promptOrdinal":4,"status":"ok","matchedKeys":["reminder:b"],"durationMs":30}`,
	}
	for _, logsFirst := range []bool{false, true} {
		b := newCodexTestBuilder()
		if !logsFirst {
			ingestCodexLines(t, b, transcript...)
		}
		for _, line := range logs {
			b.ingestHookLogLine(line)
		}
		if logsFirst {
			ingestCodexLines(t, b, transcript...)
		}
		snap := buildSnapshot(b, "recall")
		if len(snap.Turns) != 4 || len(findTurn(t, snap, 1).Items) != 0 || len(findTurn(t, snap, 2).Items) != 2 {
			t.Fatalf("unexpected turns: %+v", snap.Turns)
		}
		query := findTurn(t, snap, 2).Items[1]
		if query.Badge != "query" || !strings.Contains(query.Message, "gpt-6.2-sol") || query.CostUSD == nil || *query.CostUSD != 0.006822 ||
			query.Tokens == nil || query.Tokens.Input != 2990 || query.Tokens.CacheRead != 5120 || query.Tokens.Output != 33 {
			t.Fatalf("query item = %+v", query)
		}
		for _, tc := range []struct {
			turn int
			id   string
			want int
		}{{3, "match", 4}, {4, "steer", 2}} {
			items := findTurn(t, snap, tc.turn).Items
			if len(items) != tc.want {
				t.Fatalf("turn %d items = %+v", tc.turn, items)
			}
			found := false
			for _, item := range items {
				if item.Badge == "inject" && item.InjectID == tc.id && item.HookEvent == "UserPromptSubmit" {
					found = true
				}
			}
			if !found {
				t.Fatalf("turn %d missing attachment %s: %+v", tc.turn, tc.id, items)
			}
		}
		if _, ok := b.injectBody("peer"); ok {
			t.Fatal("peer injection recorded")
		}
	}
}

func TestViewCodexOpenAIPricingTiers(t *testing.T) {
	rates := map[string][2][3]float64{
		"gpt-6.2-sol":   {{2, 0.10, 10}, {4, 0.20, 15}},
		"gpt-6.3-astra": {{8, 0.40, 40}, {16, 0.80, 60}},
		"gpt-6.1-terra": {{1, 0.05, 5}, {2, 0.10, 7.50}},
		"gpt-6-luna":    {{0.10, 0.01, 0.50}, {0.20, 0.02, 0.75}},
	}
	for model, tiers := range rates {
		for tier, input := range []int{200_000, 200_001} {
			tok := viewTokens{Input: input, CacheRead: 72_000, Output: 1000}
			r := tiers[tier]
			got, ok := estimateCostUSD(model, tok, false)
			want := (float64(input)*r[0] + 72_000*r[1] + 1000*r[2]) / 1e6
			if !ok || math.Abs(got-want) > 1e-9 {
				t.Errorf("%s prompt %d = %v %v, want %v", model, tok.promptTotal(), got, ok, want)
			}
		}
	}
	for _, model := range []string{"gpt-6-sol", "gpt-6.2-sol-mini", "gpt-5.6-sol"} {
		if _, ok := estimateCostUSD(model, viewTokens{Input: 1}, false); ok {
			t.Errorf("%s priced", model)
		}
	}

	b := newCodexTestBuilder()
	ingestCodexLines(t, b,
		codexTaskStarted(t, "2026-12-21T13:00:00Z", "user"),
		codexUserMessage(t, "2026-12-21T13:00:00.050Z", "mixed"),
		codexUsage(t, "2026-12-21T13:00:01Z", "r1", "gpt-6.2-sol", 100, 0, 10, 0),
		codexUsage(t, "2026-12-21T13:00:02Z", "r2", "gpt-5.6-sol", 100, 0, 10, 0),
	)
	snap := buildSnapshot(b, "mixed")
	if total := snap.Summary.Rows[len(snap.Summary.Rows)-1]; total.CostUSD != nil || snap.Summary.Rows[0].CostUSD != nil {
		t.Fatalf("unpriced model kept cost: %+v", snap.Summary.Rows)
	}
}

func TestViewCodexFindSessionByID(t *testing.T) {
	root := t.TempDir()
	agyDir := filepath.Join(root, "agy")
	roots := viewSessionRoots{AgyDirs: []string{agyDir}, CodexSessions: filepath.Join(root, "codex")}
	if err := os.MkdirAll(filepath.Join(agyDir, "brain"), 0700); err != nil {
		t.Fatal(err)
	}
	day := filepath.Join(roots.CodexSessions, "2026", "12", "21")
	meta := func(id, parent string) string {
		return codexLine(t, "session_meta", "2026-12-21T13:00:00Z", map[string]any{"id": id, "cwd": "C:/Git/repo", "parent_thread_id": parent}) + "\n"
	}
	writeViewFixture(t, filepath.Join(day, "rollout-2026-12-21T22-00-00-main.jsonl"), meta("main", ""))
	writeViewFixture(t, filepath.Join(day, "rollout-2026-12-21T22-00-01-child.jsonl"), meta("child", "main"))
	writeViewFixture(t, filepath.Join(day, "rollout-2026-12-21T22-00-02-renamed.jsonl"), meta("other", ""))
	writeViewFixture(t, filepath.Join(day, "rollout-2026-12-21T22-00-03-nometa.jsonl"), codexLine(t, "turn_context", "2026-12-21T13:00:00Z", map[string]any{"id": "nometa"})+"\n"+meta("nometa", ""))
	if err := os.MkdirAll(filepath.Join(day, "rollout-dir-dironly.jsonl"), 0700); err != nil {
		t.Fatal(err)
	}

	got, err := findViewSessionByID(roots, "main")
	if err != nil || got.Harness != "codex" || got.CWD != "C:/Git/repo" || filepath.Base(got.TranscriptPath) != "rollout-2026-12-21T22-00-00-main.jsonl" {
		t.Fatalf("main = %+v, %v", got, err)
	}
	for _, id := range []string{"child", "renamed", "other", "nometa", "dironly", "missing", "..", "a/b"} {
		if s, err := findViewSessionByID(roots, id); err == nil {
			t.Errorf("%s resolved to %+v", id, s)
		}
	}
	roots.CodexSessions = ""
	if s, err := findViewSessionByID(roots, "main"); err == nil {
		t.Fatalf("empty Codex root resolved %+v", s)
	}
}

func TestViewCodexWatcherLiveUpdatesAndInject(t *testing.T) {
	root := t.TempDir()
	roots := viewSessionRoots{CodexSessions: filepath.Join(root, "codex")}
	transcript := filepath.Join(roots.CodexSessions, "rollout-2026-12-21T22-00-00-live.jsonl")
	body := mem4jSessionContextHeader + "\nlive body"
	writeViewFixture(t, transcript, strings.Join([]string{
		codexLine(t, "session_meta", "2026-12-21T13:00:00Z", map[string]any{"id": "live"}),
		codexTaskStarted(t, "2026-12-21T13:00:01Z", "user"),
		codexDeveloper(t, "2026-12-21T13:00:01.300Z", "msg_live", body),
		codexUserMessage(t, "2026-12-21T13:00:01.400Z", "one"),
	}, "\n")+"\n")
	hookLog := filepath.Join(root, "live.jsonl")
	writeViewFixture(t, hookLog, `{"ts":"2026-12-21T13:00:01Z","event":"codex-session-start","status":"ok","durationMs":10}`+"\n")

	vs := newViewServer(roots)
	vs.resolveHookLog = func(_, id string) (string, bool, error) { return filepath.Join(root, id+".jsonl"), false, nil }
	handler := vs.handler()
	request := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	state := func() viewSnapshot {
		t.Helper()
		var snap viewSnapshot
		if rec := request("/api/state?session=live"); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &snap) != nil {
			t.Fatalf("state = %d %s", rec.Code, rec.Body.String())
		}
		return snap
	}
	if snap := state(); len(snap.Turns) != 1 || len(findTurn(t, snap, 1).Items) != 2 {
		t.Fatalf("initial = %+v", snap.Turns)
	}
	if rec := request("/api/inject/msg_live?session=live"); rec.Code != http.StatusOK || rec.Body.String() != body {
		t.Fatalf("inject = %d %q", rec.Code, rec.Body.String())
	}

	appendLine := func(text string) {
		f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString(text)
		if closeErr := f.Close(); err != nil || closeErr != nil {
			t.Fatalf("append: %v %v", err, closeErr)
		}
	}
	second := codexTaskStarted(t, "2026-12-21T13:01:00Z", "user") + "\n" + codexUserMessage(t, "2026-12-21T13:01:00.100Z", "two")
	appendLine(second[:len(second)-10])
	vs.pollWatchers(time.Now())
	if snap := state(); len(snap.Turns) != 1 {
		t.Fatalf("partial line ingested: %+v", snap.Turns)
	}
	appendLine(second[len(second)-10:] + "\n")
	vs.pollWatchers(time.Now())
	if snap := state(); len(snap.Turns) != 2 || findTurn(t, snap, 2).Text != "two" {
		t.Fatalf("appended = %+v", snap.Turns)
	}

	writeViewFixture(t, transcript, codexLine(t, "session_meta", "2026-12-21T14:00:00Z", map[string]any{"id": "live"})+"\n")
	vs.pollWatchers(time.Now())
	if snap := state(); snap.LastAt != "2026-12-21T14:00:00Z" || len(snap.Turns) != 1 || snap.Turns[0].Turn != 0 {
		t.Fatalf("reset = %+v", snap)
	}
	if rec := request("/api/inject/msg_live?session=live"); rec.Code != http.StatusNotFound {
		t.Fatalf("stale inject = %d", rec.Code)
	}
}
