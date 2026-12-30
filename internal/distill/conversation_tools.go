package distill

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nil-park/mem4j/internal/conversation"
	"github.com/nil-park/mem4j/internal/siwc"
)

const (
	conversationNamespace = "conversation"
	maxReadRunes          = 30_000
	maxSearchHits         = 30
	searchContextRunes    = 100
)

var conversationTools = siwc.ToolNamespace{
	Name:        conversationNamespace,
	Description: "Read the conversation up to the end of the section.",
	Functions: []siwc.FunctionTool{
		{
			Name:        "read",
			Description: "Read whole items, either from firstItem to lastItem or all items of a prompt. Long results end with the arguments to continue.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"firstItem":{"type":"integer"},"lastItem":{"type":"integer","description":"default firstItem"},"prompt":{"type":"integer","description":"use instead of firstItem and lastItem"},"offset":{"type":"integer","description":"characters to skip in the first item"}},"additionalProperties":false}`),
		},
		{
			Name:        "search",
			Description: "Find items that contain a text, ignoring case.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}`),
		},
	},
}

// callConversationTool only sees the given items, so callers leave out what
// comes after the section.
func callConversationTool(items []conversation.Item, name string, arguments json.RawMessage) (string, error) {
	switch name {
	case "read":
		var in struct{ FirstItem, LastItem, Prompt, Offset int }
		if err := decodeStrict(arguments, &in); err != nil {
			return "", err
		}
		if in.Prompt != 0 {
			if in.FirstItem != 0 || in.LastItem != 0 {
				return "", errors.New("give either prompt or firstItem, not both")
			}
			for i, item := range items {
				if item.Prompt != in.Prompt {
					continue
				}
				if in.FirstItem == 0 {
					in.FirstItem = i + 1
				}
				in.LastItem = i + 1
			}
			if in.FirstItem == 0 {
				return "", fmt.Errorf("prompt %d not found", in.Prompt)
			}
		}
		if in.LastItem == 0 {
			in.LastItem = in.FirstItem
		}
		if in.FirstItem < 1 || in.LastItem < in.FirstItem || in.LastItem > len(items) || in.Offset < 0 {
			return "", fmt.Errorf("items must be between 1 and %d, and offset must not be negative", len(items))
		}
		return readItems(items, in.FirstItem, in.LastItem, in.Offset), nil
	case "search":
		var in struct{ Text string }
		if err := decodeStrict(arguments, &in); err != nil {
			return "", err
		}
		if strings.TrimSpace(in.Text) == "" {
			return "", errors.New("text cannot be empty")
		}
		return searchItems(items, in.Text), nil
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

func readItems(items []conversation.Item, first, last, offset int) string {
	var b strings.Builder
	left := maxReadRunes
	for n := first; n <= last; n++ {
		if left == 0 {
			fmt.Fprintf(&b, "[continue with firstItem %d, lastItem %d]\n", n, last)
			break
		}
		item := items[n-1]
		text := item.Text
		skipped, _ := cutRunes(text, offset)
		text = text[len(skipped):]
		kept, omitted := cutRunes(text, left)
		b.WriteString(itemHeader(n, item))
		b.WriteString(kept)
		b.WriteString("\n</item>\n")
		if omitted > 0 {
			fmt.Fprintf(&b, "[continue with firstItem %d, lastItem %d, offset %d]\n", n, last, offset+left)
			break
		}
		left -= utf8.RuneCountInString(kept)
		offset = 0
	}
	return b.String()
}

func searchItems(items []conversation.Item, text string) string {
	query := strings.Map(unicode.ToLower, text)
	var b strings.Builder
	hits := 0
	for i, item := range items {
		// Mapping single characters keeps their number, so positions still fit.
		lower := strings.Map(unicode.ToLower, item.Text)
		at := strings.Index(lower, query)
		if at < 0 {
			continue
		}
		if hits++; hits > maxSearchHits {
			continue
		}
		start := max(utf8.RuneCountInString(lower[:at])-searchContextRunes, 0)
		skipped, _ := cutRunes(item.Text, start)
		excerpt, _ := cutRunes(item.Text[len(skipped):], utf8.RuneCountInString(query)+2*searchContextRunes)
		b.WriteString(itemHeader(i+1, item))
		b.WriteString(excerpt)
		b.WriteString("\n</item>\n")
	}
	if hits == 0 {
		return "no items contain the text"
	}
	if hits > maxSearchHits {
		fmt.Fprintf(&b, "[%d more items; search for a longer text]\n", hits-maxSearchHits)
	}
	return b.String()
}

func decodeStrict(data json.RawMessage, out any) error {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	if dec.More() {
		return errors.New("invalid arguments: more than one JSON value")
	}
	return nil
}
