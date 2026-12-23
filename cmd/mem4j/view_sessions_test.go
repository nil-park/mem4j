package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeViewFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestViewCommandAndDirBaseName(t *testing.T) {
	if _, err := parseViewCommand(nil); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-session", "id"}, {"id"}} {
		if _, err := parseViewCommand(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	for in, want := range map[string]string{`C:\Git\repo\`: "repo", `/home/repo/`: "repo", `C:/Git/repo`: "repo", `/`: "", `C:\`: "", "": "", "repo": "repo"} {
		if got := dirBaseName(in); got != want {
			t.Errorf("dirBaseName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestViewSessionScansClaudeAndCodex(t *testing.T) {
	root := t.TempDir()
	roots := viewSessionRoots{ClaudeProjects: filepath.Join(root, "claude"), CodexSessions: filepath.Join(root, "codex")}
	writeViewFixture(t, filepath.Join(roots.ClaudeProjects, "project", "claude-id.jsonl"), strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-03T12:00:00+09:00","cwd":"C:\\Git\\repo","message":{"content":"hello"}}`,
		`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-03T03:00:01Z","content":"queued"}`,
		`{"type":"queue-operation","operation":"remove","timestamp":"2026-12-03T03:00:02Z","content":"queued"}`,
		`{"type":"user","timestamp":"2026-12-03T03:00:03Z","message":{"content":[{"type":"tool_result","content":"` + strings.Repeat("x", 100000) + `"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-03T03:00:04Z","message":{"model":"claude-test"}}`,
		`{"type":"ai-title","title":"new title"}`, `{"type":"mode"}`, `{"timestamp":"invalid"}`, `{"type":`,
	}, "\n"))
	writeViewFixture(t, filepath.Join(roots.CodexSessions, "2026", "12", "03", "rollout-main.jsonl"), strings.Join([]string{
		`{"type":"session_meta","timestamp":"2026-12-03T03:00:00Z","payload":{"id":"codex-id","cwd":"/home/repo"}}`,
		`{"type":"turn_context","timestamp":"2026-12-03T03:00:01Z","payload":{"model":"gpt-test"}}`,
		`{"type":"event_msg","timestamp":"2026-12-03T03:00:02Z","payload":{"type":"task_started","turn_attribution":{"turn_trigger":"user"}}}`,
		`{"type":"event_msg","timestamp":"2026-12-03T03:00:02Z","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"first"}]}}}`,
		`{"type":"event_msg","timestamp":"2026-12-03T03:00:03Z","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"steer"}]}}}`,
		`{"type":"event_msg","timestamp":"2026-12-03T03:00:03Z","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":" "}]}}}`,
		`{"type":"token_usage_record","timestamp":"2026-12-03T03:00:04Z","payload":{"response_id":"r1","model":"gpt-record","usage":{"input_tokens":10,"output_tokens":1}}}`,
		`{"type":"event_msg","timestamp":"2026-12-03T03:00:05Z","payload":{"type":"task_started","turn_attribution":{"turn_trigger":"queue"}}}`,
		`{"type":"event_msg","timestamp":"2026-12-03T03:00:05Z","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"peer"}]}}}`,
	}, "\n"))
	writeViewFixture(t, filepath.Join(roots.CodexSessions, "rollout-child.jsonl"), `{"type":"session_meta","timestamp":"2026-12-04T03:00:00Z","payload":{"id":"child","parent_thread_id":"codex-id"}}`)
	writeViewFixture(t, filepath.Join(roots.ClaudeProjects, "project", "no-time.jsonl"), `{"type":"ai-title"}`)
	got := scanViewSessions(roots)
	if len(got) != 2 {
		t.Fatalf("sessions = %+v", got)
	}
	codex, claude := got[0], got[1]
	if claude.Harness != "claude" || claude.DirName != "repo" || claude.Model != "claude-test" || claude.PromptCount != 2 || !claude.Clickable || claude.StartedAt.Format(time.RFC3339) != "2026-12-03T03:00:00Z" || claude.LastAt.Format(time.RFC3339) != "2026-12-03T03:00:04Z" {
		t.Fatalf("Claude = %+v", claude)
	}
	if codex.SessionID != "codex-id" || codex.DirName != "repo" || codex.Model != "gpt-record" || codex.PromptCount != 2 || !codex.Clickable || codex.LastAt.Format(time.RFC3339) != "2026-12-03T03:00:05Z" {
		t.Fatalf("Codex = %+v", codex)
	}
}

func TestViewAgySessionsWAL(t *testing.T) {
	root := t.TempDir()
	agyDir := filepath.Join(root, "agy")
	brainDir := filepath.Join(agyDir, "brain")
	dbPath := filepath.Join(agyDir, "conversation_summaries.db")
	roots := viewSessionRoots{AgyDirs: []string{agyDir}}
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`PRAGMA journal_mode=WAL`,
		`CREATE TABLE conversation_summaries (conversation_id TEXT, workspace_uris TEXT, parent_conversation_id TEXT, last_modified_time INTEGER)`,
		`INSERT INTO conversation_summaries VALUES ('main','["file:///c%3A/Git/mem4j"]',NULL,1), ('child','[]','main',2)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"main", "child", "missing"} {
		writeViewFixture(t, filepath.Join(brainDir, id, ".system_generated", "logs", "transcript.jsonl"), strings.Join([]string{
			`{"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-12-03T03:00:00Z"}`,
			`{"type":"USER_INPUT","source":"OTHER","created_at":"2026-12-03T03:00:01Z"}`,
			`{"type":"PLANNER_RESPONSE","model":"gemini-test","created_at":"2026-12-03T03:00:02Z"}`,
		}, "\n"))
	}
	if _, err := os.Stat(dbPath + "-wal"); err != nil {
		t.Fatalf("WAL: %v", err)
	}
	sessions := scanViewSessions(roots)
	if len(sessions) != 2 || sessions[0].SessionID != "main" || sessions[0].CWD != "c:/Git/mem4j" || sessions[0].DirName != "mem4j" || sessions[0].Model != "gemini-test" || sessions[0].PromptCount != 1 || sessions[1].SessionID != "missing" || sessions[1].CWD != "" {
		t.Fatalf("agy sessions: %+v", sessions)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(dbPath + suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if got := scanViewSessions(roots); len(got) != 3 {
		t.Fatalf("missing db: %+v", got)
	}
}

func TestViewAgyMultipleRootsAndDefaults(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := defaultViewSessionRoots()
	if err != nil {
		t.Fatal(err)
	}
	wantDefaults := []string{
		filepath.Join(home, ".gemini", "antigravity"),
		filepath.Join(home, ".gemini", "antigravity-cli"),
		filepath.Join(home, ".gemini", "antigravity-ide"),
	}
	if len(defaults.AgyDirs) != len(wantDefaults) {
		t.Fatalf("default AgyDirs = %v, want %v", defaults.AgyDirs, wantDefaults)
	}
	for i, want := range wantDefaults {
		if defaults.AgyDirs[i] != want {
			t.Fatalf("default AgyDirs = %v, want %v", defaults.AgyDirs, wantDefaults)
		}
	}

	root := t.TempDir()
	dir1 := filepath.Join(root, "first")
	dir2 := filepath.Join(root, "second")
	dir3 := filepath.Join(root, "third-no-db")
	roots := viewSessionRoots{AgyDirs: []string{dir1, dir2, dir3, filepath.Join(root, "missing")}}
	writeDB := func(dir string, rows ...string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", filepath.Join(dir, "conversation_summaries.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`CREATE TABLE conversation_summaries (conversation_id TEXT, workspace_uris TEXT, parent_conversation_id TEXT, last_modified_time INTEGER)`); err != nil {
			t.Fatal(err)
		}
		for _, stmt := range rows {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeTranscript := func(dir, id, model, ts string) {
		t.Helper()
		writeViewFixture(t, filepath.Join(dir, "brain", id, ".system_generated", "logs", "transcript.jsonl"), strings.Join([]string{
			fmt.Sprintf(`{"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":%q}`, ts),
			fmt.Sprintf(`{"type":"PLANNER_RESPONSE","model":%q,"created_at":%q}`, model, ts),
		}, "\n"))
	}

	writeDB(
		dir1,
		`INSERT INTO conversation_summaries VALUES ('cli-main','["file:///c%3A/work/repo-one"]',NULL,1)`,
		`INSERT INTO conversation_summaries VALUES ('ide-main','[]','',2)`,
		`INSERT INTO conversation_summaries VALUES ('ide-child','["file:///c%3A/work/other"]','',3)`,
	)
	writeDB(
		dir2,
		`INSERT INTO conversation_summaries VALUES ('cli-main','[]',NULL,10)`,
		`INSERT INTO conversation_summaries VALUES ('ide-main','["file:///c%3A/work/repo-two"]',NULL,20)`,
		`INSERT INTO conversation_summaries VALUES ('ide-child','[]','ide-main',30)`,
	)
	writeTranscript(dir1, "dup", "gemini-first", "2026-12-03T03:00:03Z")
	writeTranscript(dir2, "dup", "gemini-second", "2026-12-03T03:00:04Z")
	writeTranscript(dir2, "cli-main", "gemini-cli", "2026-12-03T03:00:02Z")
	writeTranscript(dir3, "ide-main", "gemini-ide", "2026-12-03T03:00:01Z")
	writeTranscript(dir3, "ide-child", "gemini-child", "2026-12-03T03:00:05Z")

	sessions := scanViewSessions(roots)
	if len(sessions) != 3 {
		t.Fatalf("sessions = %+v", sessions)
	}
	byID := make(map[string]viewSessionEntry, len(sessions))
	for _, s := range sessions {
		byID[s.SessionID] = s
	}
	if byID["dup"].Model != "gemini-first" {
		t.Fatalf("dup = %+v, want gemini-first", byID["dup"])
	}
	if byID["cli-main"].CWD != "c:/work/repo-one" || byID["cli-main"].DirName != "repo-one" {
		t.Fatalf("cli-main = %+v", byID["cli-main"])
	}
	if byID["ide-main"].CWD != "c:/work/repo-two" || byID["ide-main"].DirName != "repo-two" {
		t.Fatalf("ide-main = %+v", byID["ide-main"])
	}

	dupResolved, err := findViewSessionByID(roots, "dup")
	wantDupPath := filepath.Join(dir1, "brain", "dup", ".system_generated", "logs", "transcript.jsonl")
	if err != nil || dupResolved.TranscriptPath != wantDupPath {
		t.Fatalf("find dup = %+v, %v; want %s", dupResolved, err, wantDupPath)
	}
	cliResolved, err := findViewSessionByID(roots, "cli-main")
	wantCLIPath := filepath.Join(dir2, "brain", "cli-main", ".system_generated", "logs", "transcript.jsonl")
	if err != nil || cliResolved.TranscriptPath != wantCLIPath || cliResolved.CWD != "c:/work/repo-one" {
		t.Fatalf("find cli-main = %+v, %v; want %s", cliResolved, err, wantCLIPath)
	}
	ideResolved, err := findViewSessionByID(roots, "ide-main")
	wantIDEPath := filepath.Join(dir3, "brain", "ide-main", ".system_generated", "logs", "transcript.jsonl")
	if err != nil || ideResolved.TranscriptPath != wantIDEPath || ideResolved.CWD != "c:/work/repo-two" {
		t.Fatalf("find ide-main = %+v, %v; want %s", ideResolved, err, wantIDEPath)
	}
	if childResolved, err := findViewSessionByID(roots, "ide-child"); err == nil {
		t.Fatalf("find ide-child resolved to %+v", childResolved)
	}
}

func TestViewSessionLimitAndWatcherEviction(t *testing.T) {
	root := t.TempDir()
	baseTime := time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
	for i := 0; i < 22; i++ {
		ts := baseTime.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		writeViewFixture(t, filepath.Join(root, "project", fmt.Sprintf("sess-%02d.jsonl", i)), fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":"hi"}}`, ts)+"\n")
	}
	vs := newViewServer(viewSessionRoots{ClaudeProjects: root})
	vs.resolveHookLog = func(_, _ string) (string, bool, error) { return "", false, nil }
	handler := vs.handler()
	request := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	var list struct {
		Sessions []viewSessionEntry `json:"sessions"`
	}
	rec := request("/api/sessions")
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Sessions) != 20 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	if icon := request("/agy-icon.png"); icon.Code != http.StatusOK || !strings.HasPrefix(icon.Header().Get("Content-Type"), "image/png") || icon.Body.Len() == 0 {
		t.Fatalf("agy icon: %d %q %d bytes", icon.Code, icon.Header().Get("Content-Type"), icon.Body.Len())
	}
	for i, entry := range list.Sessions {
		wantID := fmt.Sprintf("sess-%02d", 21-i)
		wantTime := baseTime.Add(time.Duration(21-i) * time.Minute)
		if entry.SessionID != wantID || !entry.LastAt.Equal(wantTime) {
			t.Fatalf("session %d = %+v, want %s at %s", i, entry, wantID, wantTime)
		}
	}

	for _, path := range []string{"/api/state", "/events", "/api/inject/id", "/api/state?session=..", "/api/state?session=a%2Fb"} {
		if got := request(path).Code; got != 400 {
			t.Errorf("%s = %d", path, got)
		}
	}
	for _, path := range []string{"/api/state?session=missing", "/events?session=missing", "/api/inject/id?session=missing", "/api/inject/id?session=sess-00"} {
		if got := request(path).Code; got != 404 {
			t.Errorf("%s = %d", path, got)
		}
	}
	for _, id := range []string{"sess-00", "sess-01"} {
		var snap viewSnapshot
		rec := request("/api/state?session=" + id)
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &snap) != nil || snap.SessionID != id {
			t.Fatalf("state %s: %s", id, rec.Body.String())
		}
	}
	active := vs.watchers["sess-00"]
	ch, _ := active.subscribe()
	vs.pollWatchers(time.Now().Add(viewWatcherIdleTimeout + time.Second))
	if len(vs.watchers) != 1 || vs.watchers["sess-00"] != active {
		t.Fatalf("watchers: %v", vs.watchers)
	}
	active.unsubscribe(ch)
}

func TestViewSessionSpecificInjectAndSSE(t *testing.T) {
	root := t.TempDir()
	projects := filepath.Join(root, "projects")
	for _, id := range []string{"a", "b"} {
		writeViewFixture(t, filepath.Join(projects, "project", id+".jsonl"),
			`{"type":"user","timestamp":"2026-12-03T03:00:00Z","message":{"content":"hello"}}`+"\n"+
				fmt.Sprintf(`{"type":"attachment","uuid":"shared-inject","timestamp":"2026-12-03T03:00:01Z","attachment":{"type":"hook_additional_context","hookEvent":"UserPromptSubmit","content":[%q]}}`, id)+"\n")
		writeViewFixture(t, filepath.Join(root, id+".jsonl"), `{"ts":"2026-12-03T03:00:01Z","event":"claude-user-prompt","turn":1,"status":"ok"}`+"\n")
	}
	vs := newViewServer(viewSessionRoots{ClaudeProjects: projects})
	vs.resolveHookLog = func(_, id string) (string, bool, error) { return filepath.Join(root, id+".jsonl"), false, nil }
	h := vs.handler()
	for _, id := range []string{"a", "b"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/inject/shared-inject?session="+id, nil))
		if rec.Code != 200 || rec.Body.String() != id {
			t.Fatalf("inject %s: %d %s", id, rec.Code, rec.Body.String())
		}
	}
	a, b := vs.watchers["a"], vs.watchers["b"]
	chA, initialA := a.subscribe()
	defer a.unsubscribe(chA)
	chB, initialB := b.subscribe()
	defer b.unsubscribe(chB)
	for id, payload := range map[string][]byte{"a": initialA, "b": initialB} {
		var snapshot viewSnapshot
		if err := json.Unmarshal(payload, &snapshot); err != nil || snapshot.SessionID != id {
			t.Fatalf("SSE %s: %s", id, payload)
		}
	}
	f, err := os.OpenFile(filepath.Join(projects, "project", "a.jsonl"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"user","timestamp":"2026-12-03T03:00:02Z","message":{"content":"second"}}` + "\n")
	if closeErr := f.Close(); err != nil || closeErr != nil {
		t.Fatalf("append: %v %v", err, closeErr)
	}
	vs.pollWatchers(time.Now())
	select {
	case payload := <-chA:
		var snapshot viewSnapshot
		if err := json.Unmarshal(payload, &snapshot); err != nil || snapshot.SessionID != "a" || len(snapshot.Turns) != 2 {
			t.Fatalf("SSE update: %s", payload)
		}
	default:
		t.Fatal("missing update for a")
	}
	select {
	case payload := <-chB:
		t.Fatalf("unexpected update for b: %s", payload)
	default:
	}
}

func TestViewWatcherResolutionDoesNotBlockOtherSessions(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"slow", "fast"} {
		writeViewFixture(t, filepath.Join(root, "project", id+".jsonl"), `{"type":"user","timestamp":"2026-12-03T03:00:00Z","message":{"content":"hi"}}`+"\n")
	}
	vs := newViewServer(viewSessionRoots{ClaudeProjects: root})
	entered := make(chan struct{})
	release := make(chan struct{})
	vs.resolveHookLog = func(_, id string) (string, bool, error) {
		if id == "slow" {
			close(entered)
			<-release
		}
		return "", false, nil
	}
	handler := vs.handler()
	request := func(id string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/state?session="+id, nil))
		return rec
	}
	slow := make(chan *httptest.ResponseRecorder, 1)
	go func() { slow <- request("slow") }()
	defer func() {
		close(release)
		<-slow
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("slow resolver did not start")
	}
	fast := make(chan *httptest.ResponseRecorder, 1)
	go func() { fast <- request("fast") }()
	select {
	case rec := <-fast:
		if rec.Code != http.StatusOK {
			t.Fatalf("fast request: %d %s", rec.Code, rec.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fast request blocked by slow resolver")
	}
}
