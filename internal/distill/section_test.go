package distill

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nil-park/mem4j/internal/conversation"
)

func testItems() []conversation.Item {
	return []conversation.Item{
		{Prompt: 0, Kind: conversation.KindMessage, Text: "before"},
		{Prompt: 1, Kind: conversation.KindPrompt, Text: "첫 요청"},
		{Prompt: 1, Kind: conversation.KindToolResult, Tool: "Bash", Text: strings.Repeat("가", 40_000)},
		{Prompt: 2, Kind: conversation.KindPrompt, Text: "second"},
		{Prompt: 2, Kind: conversation.KindAssistant, Text: "answer"},
		{Prompt: 3, Kind: conversation.KindPrompt, Text: "third"},
	}
}

func TestPromptSections(t *testing.T) {
	small := len(renderItem(4, testItems()[3], maxToolRunes)) + len(renderItem(5, testItems()[4], maxToolRunes))
	for name, c := range map[string]struct {
		first, last, maxBytes int
		want                  []Section
	}{
		"everything fits":        {1, 3, 1 << 20, []Section{{1, 6, 1, 3}}},
		"a large prompt alone":   {1, 3, small, []Section{{1, 3, 1, 1}, {4, 5, 2, 2}, {6, 6, 3, 3}}},
		"only the asked prompts": {2, 2, 1 << 20, []Section{{4, 5, 2, 2}}},
	} {
		firstItem, lastItem, err := promptItems(testItems(), c.first, c.last)
		got := splitItems(testItems(), firstItem, lastItem, c.maxBytes)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, %v, want %v", name, got, err, c.want)
		}
	}
	for _, r := range [][2]int{{0, 1}, {2, 1}, {1, 4}} {
		if _, _, err := promptItems(testItems(), r[0], r[1]); err == nil {
			t.Errorf("prompts %v were accepted", r)
		}
	}
	if _, _, err := promptItems(nil, 1, 1); err == nil {
		t.Error("an empty conversation was accepted")
	}
	// The section can start with the answer to an earlier prompt.
	if got := splitItems(testItems(), 5, 6, 1); !reflect.DeepEqual(got, []Section{{5, 5, 2, 2}, {6, 6, 3, 3}}) {
		t.Errorf("sections from item 5 = %v", got)
	}
	if got := (Section{FirstItem: 5, LastItem: 6}).evidencePrompts(testItems()); !reflect.DeepEqual(got, []int{2, 3}) {
		t.Errorf("evidence prompts = %v", got)
	}
	if got := (Section{FirstItem: 1, LastItem: 2}).evidencePrompts(testItems()); !reflect.DeepEqual(got, []int{1}) {
		t.Errorf("evidence prompts = %v", got)
	}
}

func TestBuildInputMarksWhatWasAlreadyDistilled(t *testing.T) {
	conv := Conversation{Harness: conversation.Claude, WorkDirs: []string{`C:\path\<x>`}, Items: testItems()}
	input, err := buildInput(conv, Section{FirstItem: 4, LastItem: 5}, []Change{{Tool: "statement_create", After: &Snapshot{Key: "trial-1"}}}, "a note")
	if err != nil {
		t.Fatal(err)
	}
	previous, section, ok := strings.Cut(input, "</previous_turn>")
	if !ok || !strings.Contains(previous, "첫 요청") || strings.Contains(previous, "가가") || strings.Contains(previous, ">\nbefore") {
		t.Errorf("the previous turn is wrong:\n%.500s", previous)
	}
	if !strings.Contains(previous, `note="a note"`) || !strings.Contains(previous, `trial-1`) || !strings.Contains(previous, `C:\\path\\<x>`) {
		t.Errorf("earlier changes or work directories are missing:\n%.500s", previous)
	}
	if !strings.Contains(section, "answer") || strings.Contains(section, "third") {
		t.Errorf("the section is wrong:\n%s", section)
	}
}

func TestReadContinuesWhereItStopped(t *testing.T) {
	items := testItems()[:5]
	first, err := callConversationTool(items, "read", []byte(`{"prompt":1}`))
	if err != nil {
		t.Fatal(err)
	}
	// "첫 요청" takes 4 of the 30,000 characters.
	if n := strings.Count(first, "가"); n != maxReadRunes-4 || !strings.Contains(first, "[continue with firstItem 3, lastItem 3, offset 29996]") {
		t.Errorf("read %d characters, end %q", n, first[len(first)-80:])
	}
	rest, err := callConversationTool(items, "read", []byte(`{"firstItem":3,"offset":29996}`))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(rest, "가"); n != 40_000-29_996 || strings.Contains(rest, "[continue") {
		t.Errorf("read %d characters of the rest", n)
	}
	for _, arguments := range []string{`{}`, `{"firstItem":6}`, `{"firstItem":2,"lastItem":1}`, `{"prompt":3}`, `{"prompt":1,"firstItem":1}`, `{"item":1}`, `{"firstItem":1} {}`, `{`} {
		if out, err := callConversationTool(items, "read", []byte(arguments)); err == nil {
			t.Errorf("%s returned %.80q", arguments, out)
		}
	}
}

func TestSearchFindsKoreanAndIgnoresCase(t *testing.T) {
	items := []conversation.Item{
		{Prompt: 1, Kind: conversation.KindPrompt, Text: strings.Repeat("앞", 300) + "Cloud RUN 배포" + strings.Repeat("뒤", 300)},
		{Prompt: 1, Kind: conversation.KindAssistant, Text: "nothing"},
	}
	out, err := callConversationTool(items, "search", []byte(`{"text":"cloud run 배포"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Cloud RUN 배포") || strings.Count(out, "앞") != searchContextRunes || strings.Count(out, "뒤") != searchContextRunes || strings.Contains(out, "nothing") {
		t.Errorf("got %s", out)
	}
	if out, err := callConversationTool(items, "search", []byte(`{"text":" "}`)); err == nil {
		t.Errorf("an empty text returned %q", out)
	}
}
