package conversation

import (
	"bytes"
	"compress/gzip"
	"io"
	"slices"
	"testing"
)

func TestEncodeNumbersPromptsAndWritesJSONLines(t *testing.T) {
	var conv Conversation
	conv.Add(Item{Kind: KindMessage, Text: "before"})
	conv.Add(Item{Kind: KindPrompt, ID: "u1", Text: "a <b>\n한글"})
	conv.Add(Item{Kind: KindAssistant, Text: "c"})
	conv.Add(Item{Kind: KindPrompt, ID: "u2", Text: "d"})
	data, err := conv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"prompt":0,"kind":"message","text":"before"}
{"prompt":1,"kind":"prompt","id":"u1","text":"a <b>\n한글"}
{"prompt":1,"kind":"assistant","text":"c"}
{"prompt":2,"kind":"prompt","id":"u2","text":"d"}
`
	if string(got) != want || conv.Prompts != 2 {
		t.Errorf("prompts = %d, lines:\n%s", conv.Prompts, got)
	}
	items, err := Decode(bytes.NewReader(data))
	if err != nil || !slices.Equal(items, conv.Items) {
		t.Errorf("decoded %+v, %v", items, err)
	}
	if _, err := Decode(bytes.NewReader(data[:len(data)-12])); err == nil {
		t.Error("a truncated file was accepted")
	}
}
