package main

import (
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func agyLine(t *testing.T, fields map[string]any) string {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func agyUserInput(t *testing.T, step int, ts, text string) string {
	return agyLine(t, map[string]any{"step_index": step, "source": "USER_EXPLICIT", "type": "USER_INPUT", "created_at": ts,
		"content": "<USER_REQUEST>\n" + text + "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: x.\n</ADDITIONAL_METADATA>"})
}

func agySDKMessage(t *testing.T, step int, ts, hookName, body string, truncated bool) string {
	fields := map[string]any{"step_index": step, "source": "SYSTEM_SDK", "type": "SYSTEM_MESSAGE", "created_at": ts,
		"content": "The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n\n<SYSTEM_MESSAGE>\nThe following system message was injected by a " + hookName + " hook:\n" + body + "\n</SYSTEM_MESSAGE>"}
	if truncated {
		fields["content"] = fields["content"].(string)[:len(fields["content"].(string))-30]
		fields["truncated_fields"] = []string{"content"}
	}
	return agyLine(t, fields)
}

func agyPlanner(t *testing.T, step int, ts, model string, in, cacheRead, out int) string {
	return agyLine(t, map[string]any{"step_index": step, "source": "MODEL", "type": "PLANNER_RESPONSE", "created_at": ts,
		"model": model, "input_tokens": in, "cache_read_tokens": cacheRead, "output_tokens": out})
}

func newAgyTestBuilder() *viewStateBuilder {
	return newBuilderForSession(resolvedViewSession{Harness: "agy", CWD: "C:/Git/repo"})
}

func findTurn(t *testing.T, snap viewSnapshot, turn int) viewTurnGroup {
	t.Helper()
	for _, g := range snap.Turns {
		if g.Turn == turn {
			return g
		}
	}
	t.Fatalf("turn %d not found in %+v", turn, snap.Turns)
	return viewTurnGroup{}
}

func messages(items []viewItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Badge + ": " + it.Message
	}
	return out
}

func TestViewAgyPricing(t *testing.T) {
	tok := viewTokens{Input: 1_000_000, CacheRead: 1_000_000, Output: 1_000_000}
	for model, want := range map[string]float64{
		"gemini-4-neon": 18.15, "gemini-4-neon-xhigh": 18.15, "gemini-helium": 9.075, "gemini-helium-xhigh": 9.075,
	} {
		got, ok := estimateCostUSD(model, tok, false)
		if !ok || math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v, %v; want %v", model, got, ok, want)
		}
		if price, _ := lookupModelPrice(model, 0, false); price.CacheWrite5mPerM != 0 || price.CacheWrite1hPerM != 0 {
			t.Errorf("%s cache write price = %+v", model, price)
		}
	}
	if got, _ := lookupModelPrice("claude-sonnet-5-5-medium", 0, false); got != priceSonnet55 {
		t.Errorf("sonnet medium = %+v", got)
	}
	for _, model := range []string{"gemini-4-hydrogen-medium", "gemini-4-neonx"} {
		if _, ok := estimateCostUSD(model, tok, false); ok {
			t.Errorf("%s priced", model)
		}
	}
}

func TestViewOpus56Pricing(t *testing.T) {
	tok := viewTokens{
		Input:        100_000,
		CacheWrite5m: 200_000,
		CacheWrite1h: 300_000,
		CacheRead:    400_000,
		Output:       500_000,
	}
	const want = 13.88
	for _, model := range []string{"claude-opus-5-6", "claude-opus-5-6-20261201"} {
		if price, ok := lookupModelPrice(model, tok.promptTotal(), false); !ok || price != priceOpus55And56 {
			t.Errorf("lookup(%s) = %+v, %v; want %+v, true", model, price, ok, priceOpus55And56)
		}
		if got, ok := estimateCostUSD(model, tok, false); !ok || math.Abs(got-want) > 1e-9 {
			t.Errorf("cost(%s) = %v, %v; want %v, true", model, got, ok, want)
		}
	}
	if _, ok := lookupModelPrice("claude-opus-5", tok.promptTotal(), false); ok {
		t.Errorf("claude-opus-5 priced")
	}
}

func TestViewAgyUserInputAndPlannerCost(t *testing.T) {
	b := newAgyTestBuilder()
	for _, line := range []string{
		agyUserInput(t, 0, "2026-12-03T03:00:00Z", "first   prompt"),
		agyLine(t, map[string]any{"step_index": 1, "source": "SYSTEM", "type": "USER_INPUT", "created_at": "2026-12-03T03:00:01Z", "content": "not a prompt"}),
		agyPlanner(t, 2, "2026-12-03T03:00:02Z", "gemini-4-neon-xhigh", 1000, 2000, 300),
		agyPlanner(t, 3, "2026-12-03T03:00:03Z", "gemini-helium-xhigh", 0, 0, 0),
		agyLine(t, map[string]any{"step_index": 4, "source": "SYSTEM", "type": "CHECKPOINT", "created_at": "2026-12-03T03:00:04Z", "input_tokens": 50, "output_tokens": 60}),
		agyLine(t, map[string]any{"step_index": 5, "source": "USER_EXPLICIT", "type": "USER_INPUT", "created_at": "2026-12-03T03:01:00Z",
			"content": "second " + strings.Repeat("x", 200) + "\n<ADDITIONAL_METADATA>\nlocal time\n</ADDITIONAL_METADATA>"}),
		agyPlanner(t, 6, "2026-12-03T03:01:01Z", "gemini-4-neon-xhigh", 100, 0, 10),
		agyPlanner(t, 7, "2026-12-03T03:01:02Z", "gemini-4-hydrogen-medium", 100, 0, 10),
	} {
		b.ingestAgyTranscriptLine(line)
	}
	snap := buildSnapshot(b, "agy-id")
	if snap.CWD != "C:/Git/repo" || snap.Model != "gemini-4-hydrogen-medium" || len(snap.Turns) != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}
	first, second := findTurn(t, snap, 1), findTurn(t, snap, 2)
	if first.Text != "first prompt" || !strings.HasPrefix(second.Text, "second xxx") || strings.Contains(second.Text, "METADATA") || len([]rune(second.Text)) != 163 {
		t.Fatalf("prompts = %q / %q", first.Text, second.Text)
	}
	main := first.Items[0]
	if len(first.Items) != 2 || main.Tokens.Input != 1000 || main.Tokens.CacheRead != 2000 || main.Tokens.Output != 300 || main.CostUSD == nil || math.Abs(*main.CostUSD-0.0078) > 1e-12 {
		t.Fatalf("turn 1 = %+v", first.Items)
	}
	if cp := first.Items[1]; cp.Badge != "hook" || cp.Event != "agy-checkpoint" || cp.Message != "compaction checkpoint" || cp.Tokens != nil {
		t.Fatalf("checkpoint = %+v", cp)
	}
	if second.Items[0].CostUSD != nil || second.Items[0].Tokens.Input != 200 {
		t.Fatalf("mixed pricing turn = %+v", second.Items[0])
	}
	if row := snap.Summary.Rows[0]; row.CostUSD != nil || row.Tokens.Input != 1200 {
		t.Fatalf("summary main = %+v", row)
	}
}

func TestViewAgySystemMessagesAndFullBodies(t *testing.T) {
	sessionBody := mem4jSessionContextHeader + "\n" + strings.Repeat("세션 ", 40) + "끝"
	promptBody := mem4jPromptContextHeader + "\n" + strings.Repeat("기억 ", 40) + "끝"
	compact := []string{
		agyUserInput(t, 0, "2026-12-03T03:00:00Z", "prompt"),
		agySDKMessage(t, 1, "2026-12-03T03:00:01Z", "SessionStart", sessionBody, true),
		agySDKMessage(t, 2, "2026-12-03T03:00:02Z", "PreInvocation", promptBody, false),
		agySDKMessage(t, 3, "2026-12-03T03:00:03Z", "PreInvocation", "[agy-compaction-hook]\nContext was just compacted.", false),
		agyLine(t, map[string]any{"step_index": 4, "source": "SYSTEM", "type": "SYSTEM_MESSAGE", "created_at": "2026-12-03T03:00:04Z", "content": "<SYSTEM_MESSAGE>\n" + mem4jPromptContextHeader + "\n</SYSTEM_MESSAGE>"}),
	}
	full := []string{
		agySDKMessage(t, 1, "2026-12-03T03:00:01Z", "SessionStart", sessionBody, false),
		agyLine(t, map[string]any{"step_index": 5, "source": "MODEL", "type": "PLANNER_RESPONSE", "content": "tool output"}),
	}
	check := func(name string, b *viewStateBuilder, wantSession string) {
		t.Helper()
		if len(b.injectBodies) != 2 || b.injectBodies["agy-step-2"] != promptBody || b.injectBodies["agy-step-1"] != wantSession {
			t.Fatalf("%s bodies = %q", name, b.injectBodies)
		}
		items := findTurn(t, buildSnapshot(b, "agy-id"), 1).Items
		if len(items) != 2 || items[0].Message != "PreInvocation injected" || items[1].Message != "SessionStart injected" ||
			items[1].InjectID != "agy-step-1" || items[1].InjectLen != len([]rune(wantSession)) {
			t.Fatalf("%s items = %+v", name, items)
		}
	}

	fullFirst := newAgyTestBuilder()
	for _, line := range full {
		fullFirst.ingestAgyFullTranscriptLine(line)
	}
	for _, line := range compact {
		fullFirst.ingestAgyTranscriptLine(line)
	}
	check("full first", fullFirst, sessionBody)

	compactFirst := newAgyTestBuilder()
	for _, line := range compact {
		compactFirst.ingestAgyTranscriptLine(line)
	}
	truncated := compactFirst.injectBodies["agy-step-1"]
	if truncated == sessionBody || !strings.HasPrefix(truncated, mem4jSessionContextHeader) {
		t.Fatalf("compact body = %q", truncated)
	}
	if !compactFirst.ingestAgyFullTranscriptLine(full[0]) || compactFirst.ingestAgyFullTranscriptLine(full[0]) || compactFirst.ingestAgyFullTranscriptLine(full[1]) {
		t.Fatal("full line change reporting")
	}
	check("compact first", compactFirst, sessionBody)

	compactOnly := newAgyTestBuilder()
	for _, line := range compact {
		compactOnly.ingestAgyTranscriptLine(line)
	}
	check("compact only", compactOnly, truncated)
}

func TestViewAgyHookLogAlignment(t *testing.T) {
	b := newAgyTestBuilder()
	sessionBody := mem4jSessionContextHeader + "\nreload"
	for _, line := range []string{
		agyUserInput(t, 0, "2026-12-03T03:00:10Z", "first"),
		agyUserInput(t, 1, "2026-12-03T03:01:00Z", "/compact"),
		agyLine(t, map[string]any{"step_index": 2, "source": "SYSTEM", "type": "CHECKPOINT", "created_at": "2026-12-03T03:01:01Z"}),
		agyUserInput(t, 3, "2026-12-03T03:02:00Z", "after compact"),
		agySDKMessage(t, 4, "2026-12-03T03:02:02Z", "PreInvocation", sessionBody, false),
		agySDKMessage(t, 5, "2026-12-03T03:02:02Z", "PreInvocation", mem4jPromptContextHeader+"\nrecall", false),
		agySDKMessage(t, 6, "2026-12-03T03:03:02Z", "PreInvocation", mem4jPromptContextHeader+"\nqueued recall", false),
		agyUserInput(t, 7, "2026-12-03T03:03:00Z", "queued while running"),
	} {
		b.ingestAgyTranscriptLine(line)
	}
	for _, line := range []string{
		`{"ts":"2026-12-03T03:00:05Z","event":"agy-session-start","status":"ok","activeScopes":["a","b"],"durationMs":1200}`,
		`{"ts":"2026-12-03T03:00:12Z","event":"agy-pre-invocation","status":"ok","activeScopes":["a"],"durationMs":1500}`,
		`{"ts":"2026-12-03T03:00:20Z","event":"agy-pre-invocation","status":"skipped","reason":"duplicate_turn","durationMs":5}`,
		`{"ts":"2026-12-03T03:01:00Z","event":"agy-pre-invocation","status":"skipped","reason":"short_prompt","durationMs":3}`,
		`{"ts":"2026-12-03T03:02:02Z","event":"agy-pre-invocation","status":"ok","matchedKeys":["reminder:r1","event:e1","event:e2"],"topScore":0.85612,"durationMs":1700}`,
		`{"ts":"2026-12-03T03:03:02Z","event":"agy-pre-invocation","status":"error","error":"boom","matchedKeys":["statement:s1"],"durationMs":900}`,
	} {
		if !b.ingestHookLogLine(line) && !strings.Contains(line, "duplicate_turn") {
			t.Fatalf("rejected %s", line)
		}
	}
	snap := buildSnapshot(b, "agy-id")
	want := map[int][]string{
		0: {"hook: SessionStart hook ok (scopes: 2, 1.2s)"},
		1: {"hook: PreInvocation hook ok (no match, 1.5s)"},
		2: {"hook: compaction checkpoint", "hook: PreInvocation hook skipped (short_prompt, 3ms)"},
		3: {"inject: SessionStart injected", "inject: PreInvocation injected (top 0.856, R1 E2) [reminder:r1, event:e1, event:e2]", "hook: PreInvocation hook ok (1.7s)"},
		4: {"inject: PreInvocation injected (S1) [statement:s1]", "hook: PreInvocation hook error (boom, 900ms)"},
	}
	for turn, msgs := range want {
		items := findTurn(t, snap, turn).Items
		if got := messages(items); strings.Join(got, "\n") != strings.Join(msgs, "\n") {
			t.Errorf("turn %d = %q, want %q", turn, got, msgs)
		}
		for _, it := range items {
			if it.Badge == "inject" && it.InjectID == "" {
				t.Errorf("turn %d unlinked inject %+v", turn, it)
			}
		}
	}
	if id := findTurn(t, snap, 3).Items[0].InjectID; id != "agy-step-4" {
		t.Errorf("reload inject ID = %q", id)
	}
}

func TestViewAgyQueryDecisionBadgesAndAggregates(t *testing.T) {
	b := newAgyTestBuilder()
	body := mem4jPromptContextHeader + "\nrecalled memory"
	for _, line := range []string{
		agyUserInput(t, 0, "2026-12-24T00:00:00Z", "first query"),
		agyPlanner(t, 1, "2026-12-24T00:00:05Z", "gemini-4-neon-xhigh", 1000, 0, 100),
		agySDKMessage(t, 2, "2026-12-24T00:00:02Z", "PreInvocation", body, false),
		agyUserInput(t, 3, "2026-12-24T00:01:00Z", "legacy turn"),
		agySDKMessage(t, 4, "2026-12-24T00:01:02Z", "PreInvocation", body, false),
	} {
		b.ingestAgyTranscriptLine(line)
	}
	for _, line := range []string{
		`{"ts":"2026-12-24T00:00:02Z","event":"agy-pre-invocation","status":"ok","queryMs":5500,"queryModel":"gemini-helium-low","queryTokens":{"input":1000,"cacheRead":2000,"output":200},"queryCostUsd":0.00315,"queryEntities":["repo-a"],"queryTerms":["timeout"],"decisionMs":400,"decisionModel":"gemini-decision-2","decisionTokens":{"input":10000},"decisionCostUsd":0.001,"decisionCandidates":["statement:s1","event:e1"],"decisionScores":{"statement:s1":0.9,"event:e1":0.1},"decisionKept":["statement:s1"],"decisionDropped":["event:e1"],"matchedKeys":["statement:s1","event:e1"],"durationMs":6000}`,
		`{"ts":"2026-12-24T00:01:02Z","event":"agy-pre-invocation","status":"ok","matchedKeys":["reminder:r1"],"topScore":0.85,"durationMs":800}`,
	} {
		if !b.ingestHookLogLine(line) {
			t.Fatalf("rejected %s", line)
		}
	}
	snap := buildSnapshot(b, "agy-qd")
	turn1 := findTurn(t, snap, 1).Items
	badges := map[string]viewItem{}
	for _, it := range turn1 {
		badges[it.Badge] = it
	}
	for _, name := range []string{"query", "decision", "hook", "inject"} {
		if _, ok := badges[name]; !ok {
			t.Fatalf("turn 1 missing badge %q: %+v", name, turn1)
		}
	}
	if q := badges["query"]; !strings.Contains(q.Message, "gemini-helium-low") || q.CostUSD == nil || math.Abs(*q.CostUSD-0.00315) > 1e-9 || q.Tokens == nil || q.Tokens.CacheRead != 2000 {
		t.Fatalf("query item = %+v", q)
	}
	if d := badges["decision"]; !strings.Contains(d.Message, "decision kept 1/2") || d.CostUSD == nil || math.Abs(*d.CostUSD-0.001) > 1e-9 {
		t.Fatalf("decision item = %+v", d)
	}
	if h := badges["hook"]; strings.Contains(h.Message, "no match") {
		t.Fatalf("hook item unexpectedly says no match: %+v", h)
	}
	if inj := badges["inject"]; inj.Message != "PreInvocation injected [statement:s1]" || inj.InjectID != "agy-step-2" {
		t.Fatalf("inject item = %+v", inj)
	}

	turn2 := findTurn(t, snap, 2).Items
	if got := messages(turn2); strings.Join(got, "\n") != "inject: PreInvocation injected (top 0.850, R1) [reminder:r1]\nhook: PreInvocation hook ok (800ms)" {
		t.Fatalf("legacy turn 2 = %q", got)
	}

	cats := map[string]viewCategoryRow{}
	for _, row := range snap.Summary.Rows {
		cats[row.Category] = row
	}
	if cats["query"].CostUSD == nil || math.Abs(*cats["query"].CostUSD-0.00315) > 1e-9 || cats["query"].Tokens.Input != 1000 {
		t.Fatalf("summary query = %+v", cats["query"])
	}
	if cats["decision"].CostUSD == nil || math.Abs(*cats["decision"].CostUSD-0.001) > 1e-9 || cats["decision"].Tokens.Input != 10000 {
		t.Fatalf("summary decision = %+v", cats["decision"])
	}
	if cats["total"].CostUSD == nil || math.Abs(*cats["total"].CostUSD-(0.0045+0.00315+0.001)) > 1e-9 {
		t.Fatalf("summary total = %+v", cats["total"])
	}
	if snap.Summary.BackgroundMainRatio == nil || math.Abs(*snap.Summary.BackgroundMainRatio-(0.00415/0.0045*100.0)) > 1e-6 {
		t.Fatalf("backgroundMainRatio = %v", snap.Summary.BackgroundMainRatio)
	}
}

func TestViewAgyOutOfOrderPromptsAndZeroTokens(t *testing.T) {
	prompts := []viewPrompt{{Turn: 1, Timestamp: "2026-12-03T03:00:10Z"}, {Turn: 2, Timestamp: "2026-12-03T03:00:05Z"}}
	items := []viewItem{{Turn: -1, Timestamp: "2026-12-03T03:00:07Z"}, {Turn: -1, Timestamp: "2026-12-03T03:00:12Z"}, {Turn: -1, Timestamp: "2026-12-03T03:00:01Z"}}
	got, _ := alignByTimestamp(prompts, items, nil)
	if got[0].Turn != 2 || got[1].Turn != 1 || got[2].Turn != 0 {
		t.Fatalf("turns = %d %d %d", got[0].Turn, got[1].Turn, got[2].Turn)
	}

	b := newAgyTestBuilder()
	zero := agyPlanner(t, 0, "2026-12-03T03:00:00Z", "gemini-helium-xhigh", 0, 0, 0)
	if !b.ingestAgyTranscriptLine(zero) || b.ingestAgyTranscriptLine(zero) || len(b.items) != 0 {
		t.Fatalf("zero-token change reporting, items = %+v", b.items)
	}
}

func TestViewAgyEmptyBrainRootIgnoresWorkingDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	writeViewFixture(t, filepath.Join("agy-rel", ".system_generated", "logs", "transcript.jsonl"), agyUserInput(t, 0, "2026-12-03T03:00:00Z", "hi")+"\n")
	if s, err := findViewSessionByID(viewSessionRoots{}, "agy-rel"); err == nil {
		t.Fatalf("resolved relative agy session: %+v", s)
	}
}

func TestViewAgyServerRouting(t *testing.T) {
	root := t.TempDir()
	agyDir := filepath.Join(root, "agy")
	brainDir := filepath.Join(agyDir, "brain")
	dbPath := filepath.Join(agyDir, "conversation_summaries.db")
	roots := viewSessionRoots{
		AgyDirs:       []string{agyDir},
		CodexSessions: filepath.Join(root, "codex"),
	}
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE conversation_summaries (conversation_id TEXT, workspace_uris TEXT, parent_conversation_id TEXT, last_modified_time INTEGER)`,
		`INSERT INTO conversation_summaries VALUES ('agy-main','["file:///c%3A/Git/repo"]',NULL,1), ('agy-child','[]','agy-main',2)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	body := mem4jPromptContextHeader + "\nfull recall body"
	for _, id := range []string{"agy-main", "agy-child"} {
		logs := filepath.Join(brainDir, id, ".system_generated", "logs")
		writeViewFixture(t, filepath.Join(logs, "transcript.jsonl"), agyUserInput(t, 0, "2026-12-03T03:00:00Z", "hi")+"\n"+agySDKMessage(t, 1, "2026-12-03T03:00:01Z", "PreInvocation", body, true)+"\n")
		writeViewFixture(t, filepath.Join(logs, "transcript_full.jsonl"), agySDKMessage(t, 1, "2026-12-03T03:00:01Z", "PreInvocation", body, false)+"\n")
	}
	writeViewFixture(t, filepath.Join(roots.CodexSessions, "rollout-2026-12-03T03-00-00-codex-id.jsonl"), `{"type":"session_meta","timestamp":"2026-12-03T03:00:00Z","payload":{"id":"codex-id","cwd":"C:/Git/codex"}}`+"\n")
	hookLog := filepath.Join(root, "agy-main.jsonl")
	writeViewFixture(t, hookLog, `{"ts":"2026-12-03T03:00:01Z","event":"agy-pre-invocation","status":"ok","matchedKeys":["statement:s1"],"durationMs":10}`+"\n")

	vs := newViewServer(roots)
	vs.resolveHookLog = func(_, id string) (string, bool, error) { return filepath.Join(root, id+".jsonl"), false, nil }
	handler := vs.handler()
	request := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	var list struct {
		Sessions []viewSessionEntry `json:"sessions"`
	}
	if err := json.Unmarshal(request("/api/sessions").Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	clickable := map[string]bool{}
	for _, s := range list.Sessions {
		clickable[s.SessionID] = s.Clickable
	}
	if len(clickable) != 2 || !clickable["agy-main"] || !clickable["codex-id"] {
		t.Fatalf("sessions = %+v", list.Sessions)
	}

	rec := request("/api/state?session=agy-main")
	var snap viewSnapshot
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &snap) != nil || snap.CWD != "c:/Git/repo" {
		t.Fatalf("state = %d %s", rec.Code, rec.Body.String())
	}
	if items := findTurn(t, snap, 1).Items; len(items) != 2 || items[0].InjectID != "agy-step-1" || items[0].InjectLen != len([]rune(body)) {
		t.Fatalf("items = %+v", items)
	}
	if rec := request("/api/inject/agy-step-1?session=agy-main"); rec.Code != http.StatusOK || rec.Body.String() != body {
		t.Fatalf("inject = %d %q", rec.Code, rec.Body.String())
	}
	if rec := request("/api/state?session=agy-child"); rec.Code != http.StatusNotFound {
		t.Errorf("agy-child state = %d", rec.Code)
	}
	var codexSnap viewSnapshot
	if rec := request("/api/state?session=codex-id"); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &codexSnap) != nil || codexSnap.SessionID != "codex-id" || codexSnap.CWD != "C:/Git/codex" {
		t.Errorf("codex-id state = %d %s", rec.Code, rec.Body.String())
	}
}
