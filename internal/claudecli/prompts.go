package claudecli

import (
	_ "embed"
	"fmt"
	"strings"
)

//go:embed prompts/query.md
var querySystemPrompt string

//go:embed prompts/gather.md
var gatherRolePrompt string

func BuildQueryInput(in QueryInput) string {
	var b strings.Builder
	b.WriteString("<entities>\n")
	if len(in.Entities) > 0 {
		b.WriteString(strings.Join(in.Entities, "\n"))
	} else {
		b.WriteString("(none)")
	}
	b.WriteString("\n</entities>\n<default_entities>\n")
	if len(in.DefaultEntities) > 0 {
		b.WriteString(strings.Join(in.DefaultEntities, "\n"))
	} else {
		b.WriteString("(none)")
	}
	b.WriteString("\n</default_entities>\n<active_scopes>\n")
	if len(in.ActiveScopes) > 0 {
		b.WriteString(strings.Join(in.ActiveScopes, ", "))
	} else {
		b.WriteString("(none)")
	}
	b.WriteString("\n</active_scopes>\n<working_directory>")
	b.WriteString(in.WorkingDir)
	b.WriteString("</working_directory>\n<recent_turns>\n")
	for _, t := range in.Turns {
		b.WriteString("<user>")
		b.WriteString(t.User)
		b.WriteString("</user>\n")
		if strings.TrimSpace(t.Assistant) != "" {
			b.WriteString("<assistant>")
			b.WriteString(t.Assistant)
			b.WriteString("</assistant>\n")
		}
	}
	b.WriteString("</recent_turns>\n<current_user_prompt>")
	b.WriteString(in.Prompt)
	b.WriteString("</current_user_prompt>\n")
	return b.String()
}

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
