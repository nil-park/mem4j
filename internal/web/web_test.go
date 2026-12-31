package web

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/distill"
	"github.com/nil-park/mem4j/internal/gcs"
	"github.com/nil-park/mem4j/internal/recalllog"
)

var start = time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)

func minute(n int) time.Time { return start.Add(time.Duration(n) * time.Minute) }

func recallID(letter string) string { return strings.Repeat(letter, 26) }

func testServer(t *testing.T) *Server {
	t.Helper()
	cipher, err := recalllog.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Cipher: cipher, Logger: slog.New(slog.DiscardHandler)}
}

func (s *Server) testEntry(t *testing.T, message, id string, at time.Time, fields string, body recalllog.Body) logEntry {
	t.Helper()
	sealed, err := s.Cipher.Seal(message, id, body)
	if err != nil {
		t.Fatal(err)
	}
	payload := fmt.Sprintf(`{"message":%q,"recallId":%q,"harness":"claude","body":%q%s}`, message, id, sealed, fields)
	return logEntry{Timestamp: at, JSONPayload: json.RawMessage(payload)}
}

func prompt(id string, at time.Time) conversation.Item {
	return conversation.Item{Kind: conversation.KindPrompt, ID: id, Time: at.Format(time.RFC3339Nano), Text: "prompt " + id}
}

func TestGroupRecalls(t *testing.T) {
	s := testServer(t)
	a, b, c := recallID("A"), recallID("B"), recallID("C")
	unreadable := s.testEntry(t, recalllog.Decision, a, minute(1), `,"failed":true,"threshold":0.4`, recalllog.Body{})
	unreadable.JSONPayload = json.RawMessage(strings.Replace(string(unreadable.JSONPayload), `"body":"`, `"body":"AAAA`, 1))
	entries := []logEntry{
		s.testEntry(t, recalllog.Query, a, minute(1), `,"ms":1500,"tokens":{"input":7}`, recalllog.Body{Terms: []string{"검색어"}}),
		unreadable,
		s.testEntry(t, recalllog.Inject, a, minute(1), `,"promptId":"p1","cutFile":"cut.txt"`, recalllog.Body{Text: "주입문"}),
		s.testEntry(t, recalllog.Inject, a, minute(1), `,"promptId":""`, recalllog.Body{Text: "sent twice"}),
		{Timestamp: minute(2), JSONPayload: json.RawMessage(`{"message":"query"}`)},
		s.testEntry(t, recalllog.Query, b, minute(2), "", recalllog.Body{}),
		s.testEntry(t, recalllog.Query, c, minute(4), "", recalllog.Body{}),
	}
	items := []conversation.Item{prompt("p1", minute(0)), {Kind: conversation.KindToolCall, Text: `{"file":"C:\\tmp\\cut.txt"}`}}
	recalls := s.groupRecalls(entries, items, minute(3))
	if len(recalls) != 3 {
		t.Fatalf("got %d recalls", len(recalls))
	}
	first := recalls[0]
	if first.Query.Body.Terms[0] != "검색어" || first.Query.Ms != 1500 || first.Query.Tokens.Input != 7 {
		t.Errorf("query = %+v", first.Query)
	}
	if first.Decision == nil || first.Decision.Body != nil || !first.Decision.Failed || first.Decision.Threshold != 0.4 {
		t.Errorf("unreadable decision = %+v", first.Decision)
	}
	if first.Inject.Body.Text != "주입문" || !first.Inject.CutFileOpened || !first.InConversation || first.Pending {
		t.Errorf("inject = %+v", first.Inject)
	}
	if recalls[1].Pending || !recalls[2].Pending {
		t.Error("only a recall after the last save is pending")
	}
}

func TestRecallsSinceStaysWithinTheRetention(t *testing.T) {
	const day = 24 * time.Hour
	for age, want := range map[time.Duration]time.Duration{day: 8 * day, 23 * day: 30 * day, 24 * day: 30 * day, 400 * day: 30 * day} {
		if got := start.Sub(recallsSince(start.Add(-age), start)); got != want {
			t.Errorf("a session from %v ago searches %v back, want %v", age, got, want)
		}
	}
}

func TestTimelineOrder(t *testing.T) {
	var conv conversation.Conversation
	conv.Add(conversation.Item{Kind: conversation.KindMessage, Time: minute(5).Format(time.RFC3339), Text: "from another session"})
	conv.Add(prompt("p1", minute(10)))
	conv.Add(conversation.Item{Kind: conversation.KindAssistant, Text: "answer"})
	conv.Add(prompt("joined", minute(20)))
	conv.Add(prompt("joined", minute(20)))
	conv.Add(prompt("p4", minute(30)))
	in := func(id string) *recallRecord { return &recallRecord{PromptID: id} }
	recalls := []*recall{
		{ID: "start", Time: minute(9), Inject: in("")},
		{ID: "a", Time: minute(10), Inject: in("p1"), InConversation: true},
		{ID: "cancelled", Time: minute(15), Inject: in("")},
		{ID: "b", Time: minute(20), Inject: in("joined"), InConversation: true},
		{ID: "c", Time: minute(20), Inject: in("joined"), InConversation: true},
		{ID: "running", Time: minute(40)},
	}
	runs := []runView{{Name: "early", StartedAt: minute(35), Section: distillSection{1, 1}}, {Name: "late", StartedAt: minute(50), Section: distillSection{2, 4}}}
	var got []string
	for _, entry := range buildTimeline(conv.Items, recalls, runs) {
		switch {
		case entry.Recall != nil:
			got = append(got, entry.Recall.ID)
		case entry.Run != nil:
			got = append(got, entry.Run.Name)
		default:
			text := fmt.Sprint(entry.Prompt.Number)
			for _, r := range entry.Prompt.Recalls {
				text += r.ID
			}
			got = append(got, text)
		}
	}
	if want := "late running 4 3c 2b early cancelled 1a start 0"; strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
}

func TestViewItemsPairsToolResults(t *testing.T) {
	call := func(id string) conversation.Item {
		return conversation.Item{Kind: conversation.KindToolCall, Tool: "Bash", CallID: id, Text: strings.Repeat("가", 200)}
	}
	result := func(id, text string) conversation.Item {
		return conversation.Item{Kind: conversation.KindToolResult, CallID: id, Text: text}
	}
	views := viewItems([]conversation.Item{
		call("1"), call("2"), result("2", "둘"), result("1", ""), // answered out of order
		call(""), result("", "agy"), result("", "without a call"),
	}, 10)
	if len(views) != 4 {
		t.Fatalf("got %+v", views)
	}
	if views[0].ResultIndex != 13 || views[1].ResultIndex != 12 || views[1].ResultChars != 1 || views[2].ResultIndex != 15 {
		t.Errorf("got %+v", views)
	}
	if views[3].Kind != conversation.KindToolResult || views[3].Index != 16 {
		t.Errorf("result without a call = %+v", views[3])
	}
	if got := []rune(views[0].Text); len(got) != maxExcerptRunes+1 || views[0].Chars != 200 {
		t.Errorf("excerpt has %d characters of %d", len(got), views[0].Chars)
	}
}

func TestRunViewHidesTheDiffOfAnUnknownResult(t *testing.T) {
	before := &distill.Snapshot{Title: "old", Key: "k"}
	run := distill.Run{Status: distill.StatusOK, ToolCalls: []distill.ToolCall{
		{Change: &distill.Change{Status: distill.ChangeOK, Before: before, After: &distill.Snapshot{Title: "new", Key: "k"}}},
		{Change: &distill.Change{Status: distill.ChangeUnconfirmed, Before: before}},
		{Change: &distill.Change{Status: distill.ChangeOK, Before: before, AfterError: "down"}},
		{Change: &distill.Change{Status: distill.ChangeOK, Before: before}}, // deleted
	}}
	changes := newRunView(run, gcs.Object{Name: "distill/claude/s/1/run.json"}, start).Changes
	if len(changes) != 4 || len(changes[1].Fields) != 0 || len(changes[2].Fields) != 0 {
		t.Fatalf("got %+v", changes)
	}
	if got := strings.Join(changes[0].Fields[0].Lines, "|"); got != "-old|+new" {
		t.Errorf("edited title = %s", got)
	}
	if got := strings.Join(changes[3].Fields[0].Lines, "|"); got != "-old" {
		t.Errorf("deleted title = %s", got)
	}
}
