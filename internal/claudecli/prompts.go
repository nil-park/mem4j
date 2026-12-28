package claudecli

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/nil-park/mem4j/internal/query"
)

var querySystemPrompt = query.SystemPrompt

//go:embed prompts/gather.md
var gatherRolePrompt string

func BuildGatherInput(turns []GatherTurnInput) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(gatherRolePrompt))
	b.WriteString("\n\n<turns_to_process>\n")
	if len(turns) == 0 {
		b.WriteString("(none)\n")
	} else {
		for _, t := range turns {
			fmt.Fprintf(&b, "## Turn %d\n", t.Turn)
			fmt.Fprintf(&b, "Prompt: %s\n", t.Prompt)
			if len(t.InjectedKeys) > 0 {
				fmt.Fprintf(&b, "InjectedKeys: %s\n", strings.Join(t.InjectedKeys, ", "))
			} else {
				b.WriteString("InjectedKeys: (none)\n")
			}
		}
	}
	b.WriteString("</turns_to_process>\n")
	return b.String()
}
