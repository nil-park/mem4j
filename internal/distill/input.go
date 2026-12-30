package distill

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/nil-park/mem4j/internal/conversation"
)

// maxToolRunes limits tool text in the model input. The model can read the
// rest with the conversation tools.
const maxToolRunes = 2000

//go:embed prompts/distill.md
var instructions string

//go:embed prompts/trial.md
var trialInstructions string

func renderItem(number int, item conversation.Item, maxRunes int) string {
	text, omitted := item.Text, 0
	switch item.Kind {
	case conversation.KindPrompt, conversation.KindAssistant, conversation.KindMessage:
	default:
		text, omitted = cutRunes(text, maxRunes)
	}
	var b strings.Builder
	b.WriteString(itemHeader(number, item))
	b.WriteString(text)
	if omitted > 0 {
		fmt.Fprintf(&b, "\n[%d more characters; read item %d with offset %d]", omitted, number, maxRunes)
	}
	b.WriteString("\n</item>\n")
	return b.String()
}

func itemHeader(number int, item conversation.Item) string {
	tool := ""
	if item.Tool != "" {
		tool = fmt.Sprintf(" tool=%q", item.Tool)
	}
	return fmt.Sprintf("<item n=\"%d\" prompt=\"%d\" kind=\"%s\"%s>\n", number, item.Prompt, item.Kind, tool)
}

// cutRunes keeps the first limit characters and counts the others.
func cutRunes(text string, limit int) (kept string, omitted int) {
	total := utf8.RuneCountInString(text)
	if total <= limit {
		return text, 0
	}
	end := 0
	for range limit {
		_, size := utf8.DecodeRuneInString(text[end:])
		end += size
	}
	return text[:end], total - limit
}

// buildInput describes the section to the model. earlier holds the changes of
// the sections before it, which lookups do not show in trial mode.
func buildInput(conv Conversation, section Section, earlier []Change) (string, error) {
	var b strings.Builder
	workDirs, err := encodeJSON(conv.WorkDirs)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "<session harness=%q workDirs=%s items=\"%d\"/>\n\n", conv.Harness, workDirs, section.LastItem)
	if len(earlier) > 0 {
		b.WriteString("<earlier_changes>\n")
		for _, change := range earlier {
			line, err := encodeJSON(change)
			if err != nil {
				return "", err
			}
			b.Write(line)
			b.WriteByte('\n')
		}
		b.WriteString("</earlier_changes>\n\n")
	}
	if start := section.FirstItem - 1; start > 0 {
		b.WriteString("<previous_turn note=\"already distilled, for reference only; tool items are left out\">\n")
		prompt := conv.Items[start-1].Prompt
		first := start
		for first > 0 && conv.Items[first-1].Prompt == prompt {
			first--
		}
		for i := first; i < start; i++ {
			switch conv.Items[i].Kind {
			case conversation.KindPrompt, conversation.KindAssistant, conversation.KindMessage:
				b.WriteString(renderItem(i+1, conv.Items[i], maxToolRunes))
			}
		}
		b.WriteString("</previous_turn>\n\n")
	}
	fmt.Fprintf(&b, "<section firstItem=\"%d\" lastItem=\"%d\">\n", section.FirstItem, section.LastItem)
	for i := section.FirstItem; i <= section.LastItem; i++ {
		b.WriteString(renderItem(i, conv.Items[i-1], maxToolRunes))
	}
	b.WriteString("</section>\n\nDistill the section.")
	return b.String(), nil
}

// encodeJSON keeps characters such as < readable.
func encodeJSON(v any) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("encode JSON: %w", err)
	}
	return []byte(strings.TrimSuffix(b.String(), "\n")), nil
}
